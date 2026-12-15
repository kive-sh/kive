// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kive/conf"
	"kive/kv"
	"kive/store"
)

const (
	observeDefaultMaxRows = 200
	observeHardMaxRows    = 2000
	// observeMaxSearchLen caps the guided-query keyword length; the value is
	// bound as a ClickHouse parameter, so this only guards against absurd input.
	observeMaxSearchLen = 256
	observePingTimeout  = 5 * time.Second
	observeConfName     = "observe.conf"
	// observeMaxConcurrentQueriesPerBucket bounds how many ClickHouse queries
	// this server will run at once for a given bucket. There is no other
	// rate limit on this endpoint (unlike auth, which has bearerLimiter), and
	// auto-load polls every few seconds per open browser tab, so an
	// unbounded number of expensive/slow queries could otherwise pile up
	// against one ClickHouse backend.
	observeMaxConcurrentQueriesPerBucket = 4
)

// observeQueryTimeout bounds a ClickHouse query. Tests shorten it.
var observeQueryTimeout = 30 * time.Second

// observeMaxResponseBytes caps how much of a ClickHouse HTTP response we
// buffer before giving up; see execClickHouseQuery. Tests lower it.
var observeMaxResponseBytes = 32 << 20

// bucketObserveConf is the parsed bucket-root observe.conf.
type bucketObserveConf struct {
	FilePresent                bool
	HasClickHouseDSN           bool
	ClickHouseDSN              string
	HasPrometheusURL           bool
	PrometheusURL              string
	PrometheusTLSSkipVerify    bool // prometheus.tls_skip_verify
	HasPrometheusTLSSkipVerify bool
	SourceFile                 string // observe.conf
}

var (
	observeLimitRE   = regexp.MustCompile(`(?is)\blimit\b`)
	observeCommentRE = regexp.MustCompile(`(?s)/\*.*?\*/`)
	observeLineRE    = regexp.MustCompile(`(?m)--[^\n]*`)

	// observeDangerousFuncRE denies ClickHouse table functions that reach
	// outside the ClickHouse server itself (SSRF, local file/disk read,
	// executing external binaries) or read arbitrary tables by pattern —
	// all callable from inside an otherwise-"read-only" SELECT, so the
	// SELECT/WITH/SHOW/DESCRIBE/EXPLAIN keyword allowlist alone does not
	// stop them.
	observeDangerousFuncRE = regexp.MustCompile(`(?i)\b(?:file|url|urlCluster|remote|remoteSecure|cluster|clusterAllReplicas|hdfs|hdfsCluster|s3|s3Cluster|hive|iceberg|icebergCluster|deltaLake|deltaLakeCluster|mysql|postgresql|sqlite|odbc|jdbc|executable|executablePool|mongodb|redis|merge|dictionary)\s*\(`)
	// observeDangerousSchemaRE denies references to server/introspection
	// schemas (e.g. system.users, system.query_log) that live outside the
	// intended kive.logs dataset.
	observeDangerousSchemaRE = regexp.MustCompile(`(?i)\b(?:system|information_schema)\s*\.`)
	// observeSettingsClauseRE denies an inline SETTINGS clause, which could
	// otherwise be used to weaken server-enforced guardrails (e.g.
	// max_execution_time, readonly) for the duration of the query, on
	// ClickHouse profiles that don't mark those settings as constant.
	observeSettingsClauseRE = regexp.MustCompile(`(?i)\bsettings\b`)
)

// resolveClickHouseDSN returns the server-wide ClickHouse HTTP DSN.
// ClickHouseDSN wins over ClickHouseDSNFile when both are set.
func resolveClickHouseDSN(opts Options) (string, error) {
	if dsn := strings.TrimSpace(opts.ClickHouseDSN); dsn != "" {
		if err := validateClickHouseDSN(dsn); err != nil {
			return "", err
		}
		return dsn, nil
	}
	path := strings.TrimSpace(opts.ClickHouseDSNFile)
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read clickhouse dsn file: %w", err)
	}
	dsn := strings.TrimSpace(string(data))
	if dsn == "" {
		return "", fmt.Errorf("clickhouse dsn file %q is empty", path)
	}
	if err := validateClickHouseDSN(dsn); err != nil {
		return "", err
	}
	return dsn, nil
}

func applyObserveInner(path string, inner conf.Stmt, applyClickHouse, applyPrometheus func([]conf.Stmt) error) error {
	switch stmt := inner.(type) {
	case *conf.Call:
		if stmt.Name == "dsn" {
			return conf.Err(path, stmt.NamePos.Line, stmt.NamePos.Column,
				`bare dsn(...) is not allowed`).
				WithHint(`use observe { clickhouse { dsn("http://…"); }; }`)
		}
		return conf.UnknownSetting(path, stmt.NamePos, stmt.Name, []string{"clickhouse", "prometheus"})
	case *conf.Block:
		switch stmt.Name {
		case "clickhouse":
			return applyClickHouse(stmt.Body)
		case "prometheus":
			return applyPrometheus(stmt.Body)
		default:
			return conf.Err(path, stmt.NamePos.Line, stmt.NamePos.Column,
				fmt.Sprintf("unexpected block %q in observe", stmt.Name)).
				WithHint(`use clickhouse { dsn("http://…"); }; or prometheus { url("http://…"); };`)
		}
	default:
		return conf.Err(path, inner.Pos().Line, inner.Pos().Column,
			"observe body only allows clickhouse { ... } and prometheus { ... } blocks")
	}
}

func validateClickHouseDSN(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("clickhouse dsn: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("clickhouse dsn must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("clickhouse dsn missing host")
	}
	return nil
}

func observeConfPath(bucketDir string) string {
	return filepath.Join(bucketDir, observeConfName)
}

func validatePrometheusURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("prometheus url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("prometheus url must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("prometheus url missing host")
	}
	return nil
}

// loadBucketObserveConf reads observe.conf.
func loadBucketObserveConf(bucketDir string) (bucketObserveConf, error) {
	path := observeConfPath(bucketDir)
	data, err := conf.ReadBytes(path)
	if err != nil {
		if os.IsNotExist(err) {
			return bucketObserveConf{}, nil
		}
		return bucketObserveConf{}, err
	}
	cfg, err := parseObserveConfBytes(path, data)
	if err != nil {
		return bucketObserveConf{FilePresent: true, SourceFile: observeConfName}, err
	}
	cfg.FilePresent = true
	cfg.SourceFile = observeConfName
	return cfg, nil
}

func parseObserveConfBytes(path string, data []byte) (bucketObserveConf, error) {
	f, err := conf.Parse(path, data)
	if err != nil {
		return bucketObserveConf{}, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	if len(f.Stmts) != 1 {
		pos := conf.Pos{Line: 1, Column: 1}
		if len(f.Stmts) > 0 {
			pos = f.Stmts[0].Pos()
		}
		return bucketObserveConf{}, conf.Err(path, pos.Line, pos.Column,
			"observe.conf: expected exactly one observe { ... } block").
			WithHint(`use observe { clickhouse { dsn("http://…"); }; };`)
	}
	observeBlock, ok := f.Stmts[0].(*conf.Block)
	if !ok || observeBlock.Name != "observe" {
		return bucketObserveConf{}, conf.Err(path, f.Stmts[0].Pos().Line, f.Stmts[0].Pos().Column,
			"observe.conf: expected exactly one observe { ... } block").
			WithHint(`use observe { clickhouse { dsn("http://…"); }; };`)
	}
	var cfg bucketObserveConf
	applyClickHouseBlock := func(body []conf.Stmt) error {
		for _, stmt := range body {
			c, ok := stmt.(*conf.Call)
			if !ok || c.Name != "dsn" {
				if ok {
					return conf.UnknownSetting(path, c.NamePos, c.Name, []string{"dsn"})
				}
				return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
					"clickhouse body only allows dsn(...)")
			}
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return err
			}
			cfg.HasClickHouseDSN = true
			cfg.ClickHouseDSN = strings.TrimSpace(s)
		}
		return nil
	}
	applyPrometheusBlock := func(body []conf.Stmt) error {
		for _, stmt := range body {
			c, ok := stmt.(*conf.Call)
			if !ok {
				return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
					"prometheus body only allows calls")
			}
			switch c.Name {
			case "url":
				s, err := conf.SingleStringArg(c, path)
				if err != nil {
					return err
				}
				cfg.HasPrometheusURL = true
				cfg.PrometheusURL = strings.TrimSpace(s)
			case "tls_skip_verify":
				v, err := conf.SingleBoolArg(c, path)
				if err != nil {
					return err
				}
				cfg.HasPrometheusTLSSkipVerify = true
				cfg.PrometheusTLSSkipVerify = v
			default:
				return conf.UnknownSetting(path, c.NamePos, c.Name, []string{"url", "tls_skip_verify"})
			}
		}
		return nil
	}
	for _, inner := range observeBlock.Body {
		if err := applyObserveInner(path, inner, applyClickHouseBlock, applyPrometheusBlock); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}

// loadBucketClickHouseDSN reads ClickHouse DSN from observe.conf.
// present is true when a dsn override exists (even if empty = explicit disable).
func loadBucketClickHouseDSN(bucketDir string) (dsn string, present bool, err error) {
	cfg, err := loadBucketObserveConf(bucketDir)
	if err != nil {
		return "", cfg.FilePresent, err
	}
	if !cfg.HasClickHouseDSN {
		return "", false, nil
	}
	return cfg.ClickHouseDSN, true, nil
}

var (
	observeWriteMu sync.Mutex
	observeWrites  = map[string]*sync.Mutex{}
)

func lockObserveWrite(bucketDir string) func() {
	observeWriteMu.Lock()
	mu := observeWrites[bucketDir]
	if mu == nil {
		mu = &sync.Mutex{}
		observeWrites[bucketDir] = mu
	}
	observeWriteMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

func writeBucketObserve(bucketDir string, cfg bucketObserveConf) error {
	unlock := lockObserveWrite(bucketDir)
	defer unlock()
	if err := os.MkdirAll(bucketDir, 0o755); err != nil {
		return err
	}
	if cfg.HasClickHouseDSN && cfg.ClickHouseDSN != "" {
		if err := validateClickHouseDSN(cfg.ClickHouseDSN); err != nil {
			return err
		}
	}
	if cfg.HasPrometheusURL && cfg.PrometheusURL != "" {
		if err := validatePrometheusURL(cfg.PrometheusURL); err != nil {
			return err
		}
	}
	observeBody := make([]conf.Stmt, 0, 2)
	if cfg.HasClickHouseDSN {
		observeBody = append(observeBody, &conf.Block{Name: "clickhouse", Body: []conf.Stmt{
			conf.CallStmt("dsn", cfg.ClickHouseDSN),
		}})
	}
	if cfg.HasPrometheusURL || cfg.HasPrometheusTLSSkipVerify {
		promBody := make([]conf.Stmt, 0, 2)
		if cfg.HasPrometheusURL {
			promBody = append(promBody, conf.CallStmt("url", cfg.PrometheusURL))
		}
		if cfg.HasPrometheusTLSSkipVerify {
			promBody = append(promBody, conf.CallStmtBool("tls_skip_verify", cfg.PrometheusTLSSkipVerify))
		}
		observeBody = append(observeBody, &conf.Block{Name: "prometheus", Body: promBody})
	}
	if len(observeBody) == 0 {
		// Always emit a clickhouse block so an empty install remains a present override file.
		observeBody = append(observeBody, &conf.Block{Name: "clickhouse", Body: []conf.Stmt{
			conf.CallStmt("dsn", ""),
		}})
	}
	body := []byte(conf.Emit(&conf.File{Stmts: []conf.Stmt{
		&conf.Block{Name: "observe", Body: observeBody},
	}}, conf.EmitOptions{}))
	path := observeConfPath(bucketDir)
	tmpFile, err := os.CreateTemp(bucketDir, ".observe-*.conf")
	if err != nil {
		return err
	}
	tmp := tmpFile.Name()
	if _, err := tmpFile.Write(body); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func writeBucketClickHouse(bucketDir, dsn string) error {
	return writeBucketObserve(bucketDir, bucketObserveConf{
		HasClickHouseDSN: true,
		ClickHouseDSN:    strings.TrimSpace(dsn),
	})
}

// resolveBucketClickHouseDSN picks the effective DSN for a bucket.
// Bucket observe.conf clickhouse.dsn (if set) wins; empty dsn disables. Otherwise server default.
// source is "bucket", "server", or "".
func resolveBucketClickHouseDSN(bucketDir, serverDefault string) (dsn, source string, err error) {
	bucketDSN, present, err := loadBucketClickHouseDSN(bucketDir)
	if err != nil {
		return "", "", err
	}
	if present {
		if bucketDSN == "" {
			return "", "bucket", nil
		}
		if err := validateClickHouseDSN(bucketDSN); err != nil {
			return "", "bucket", err
		}
		return bucketDSN, "bucket", nil
	}
	serverDefault = strings.TrimSpace(serverDefault)
	if serverDefault == "" {
		return "", "", nil
	}
	return serverDefault, "server", nil
}

// clickHouseHTTPClient returns an HTTP client for the ClickHouse DSN.
// HTTPS DSNs append the bucket CA (secrets/ca-trust.crt, then ca.crt) to the
// system roots — same trust path as Prometheus alerts. s.chHTTP, when set,
// always wins (tests override timeouts).
func (s *Server) clickHouseHTTPClient(bucketDir, dsn string) (*http.Client, error) {
	if s.chHTTP != nil {
		return s.chHTTP, nil
	}
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return nil, fmt.Errorf("clickhouse dsn: %w", err)
	}
	if u.Scheme != "https" {
		// Plain HTTP reuses the shared, pooled default transport.
		return &http.Client{Timeout: observeQueryTimeout}, nil
	}

	caPEM, err := loadBucketCAPEM(bucketDir)
	if err != nil {
		return nil, fmt.Errorf("read bucket CA: %w", err)
	}
	certPEM, keyPEM, err := s.clickHouseManagedClientCert(bucketDir, u.Host)
	if err != nil {
		return nil, err
	}
	transport, err := s.clickHouseTransport(u.Host, caPEM, certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: observeQueryTimeout, Transport: transport}, nil
}

// clickHouseManagedClientCert returns the bucket kive_clickhouse server leaf
// when the DSN targets a deployed worker HTTPS port (strict mTLS). Other HTTPS
// DSNs return nil PEM without error.
func (s *Server) clickHouseManagedClientCert(bucketDir, dsnHost string) (certPEM, keyPEM []byte, err error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(dsnHost))
	if err != nil {
		return nil, nil, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, nil, nil
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	bucketID := filepath.Base(bucketDir)
	err = s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		workers, err := deployedObserveWorkersFn(tx, autoObserveKiveClickHouseJob)
		if err != nil {
			return err
		}
		chPort, ok, err := resolveJobPortByName(tx, autoObserveKiveClickHouseJob, autoObserveKiveCHPortKey)
		if err != nil {
			return err
		}
		if !ok || chPort != port {
			return nil
		}
		matched := false
		for _, w := range workers {
			if strings.EqualFold(w, host) {
				host = w
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
		kvStore, err := kv.LoadFromTransaction(tx)
		if err != nil {
			return err
		}
		ns := fmt.Sprintf("kive/job/%s/worker/%s", autoObserveKiveClickHouseJob, host)
		crt, err := kvStore.Get(ns, "certs/server.crt", 0)
		if err != nil {
			return fmt.Errorf("clickhouse client certificate for %s: %w", dsnHost, err)
		}
		key, err := kvStore.Get(ns, "certs/server.key", 0)
		if err != nil {
			return fmt.Errorf("clickhouse client certificate for %s: %w", dsnHost, err)
		}
		certPEM = []byte(crt.Value)
		keyPEM = []byte(key.Value)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return certPEM, keyPEM, nil
}

// systemCertPool is the process trust store. Tests replace it when the host
// pool cannot be forced empty.
var systemCertPool = x509.SystemCertPool

// clickHouseTransport builds (once) and caches an *http.Transport per bucket
// ClickHouse, keyed by host plus CA and client-cert fingerprints, so queries
// reuse a warm keep-alive/HTTP2 connection instead of a fresh TLS handshake
// each time.
func (s *Server) clickHouseTransport(host string, caPEM, certPEM, keyPEM []byte) (*http.Transport, error) {
	sum := sha256.Sum256(caPEM)
	certTag := "none"
	if len(certPEM) > 0 {
		sumCert := sha256.Sum256(certPEM)
		certTag = fmt.Sprintf("%x", sumCert[:8])
	}
	key := fmt.Sprintf("%s|%x|%s", host, sum[:8], certTag)

	s.chTransportsMu.Lock()
	if s.chTransports == nil {
		s.chTransports = make(map[string]*http.Transport)
	}
	if t := s.chTransports[key]; t != nil {
		s.chTransportsMu.Unlock()
		return t, nil
	}
	s.chTransportsMu.Unlock()

	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default HTTP transport is not an *http.Transport")
	}
	transport := base.Clone()
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	roots, err := systemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if len(caPEM) > 0 {
		if ok := roots.AppendCertsFromPEM(caPEM); !ok {
			return nil, fmt.Errorf("bucket CA contains no valid certificates")
		}
	}
	// Job certs use IP SANs (CN is not used for name verify). Leave ServerName
	// unset so crypto/tls matches the dialed IP/host against the certificate SANs.
	tlsCfg.RootCAs = roots
	if len(certPEM) > 0 && len(keyPEM) > 0 {
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			return nil, fmt.Errorf("clickhouse client cert: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{pair}
	}
	transport.TLSClientConfig = tlsCfg
	transport.ForceAttemptHTTP2 = true
	transport.MaxIdleConnsPerHost = observeMaxConcurrentQueriesPerBucket
	transport.MaxConnsPerHost = observeMaxConcurrentQueriesPerBucket
	transport.IdleConnTimeout = 90 * time.Second

	s.chTransportsMu.Lock()
	defer s.chTransportsMu.Unlock()
	if s.chTransports == nil {
		s.chTransports = make(map[string]*http.Transport)
	}
	if t := s.chTransports[key]; t != nil {
		return t, nil
	}
	s.chTransports[key] = transport
	return transport, nil
}

// observeQueryLimiter bounds the number of concurrent ClickHouse queries per
// bucket (see observeMaxConcurrentQueriesPerBucket).
type observeQueryLimiter struct {
	mu       sync.Mutex
	inFlight map[string]int
	max      int
}

func newObserveQueryLimiter(max int) *observeQueryLimiter {
	return &observeQueryLimiter{inFlight: make(map[string]int), max: max}
}

func (l *observeQueryLimiter) tryAcquire(bucketID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight[bucketID] >= l.max {
		return false
	}
	l.inFlight[bucketID]++
	return true
}

func (l *observeQueryLimiter) release(bucketID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight[bucketID] <= 1 {
		delete(l.inFlight, bucketID)
		return
	}
	l.inFlight[bucketID]--
}

func (l *observeQueryLimiter) forget(bucketID string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.inFlight, bucketID)
	l.mu.Unlock()
}

func (s *Server) handleObserveClickHouseStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	writeJSON(w, http.StatusOK, s.clickhouseStatus(r.Context(), id))
}

func (s *Server) clickhouseStatus(ctx context.Context, id string) map[string]any {
	s.maybeEnsureAutoObserveConf(id)
	dsn, source, err := resolveBucketClickHouseDSN(s.store.path(id), s.opts.ClickHouseDSN)
	if err != nil {
		return map[string]any{
			"configured": false,
			"ok":         false,
			"source":     source,
			"error":      err.Error(),
		}
	}
	if dsn == "" {
		return map[string]any{
			"configured": false,
			"ok":         false,
			"source":     source,
		}
	}
	ctx, cancel := context.WithTimeout(ctx, observePingTimeout)
	defer cancel()
	if _, _, _, err = s.execClickHouseQuery(ctx, s.store.path(id), dsn, "SELECT 1", nil); err != nil {
		return map[string]any{
			"configured": true,
			"ok":         false,
			"source":     source,
			"error":      clickHouseReachabilityError(err),
		}
	}
	return map[string]any{
		"configured": true,
		"ok":         true,
		"source":     source,
	}
}

type observeQueryRequest struct {
	SQL            string `json:"sql"`
	Job            string `json:"job"`
	Allocation     string `json:"allocation"`
	From           string `json:"from"`
	To             string `json:"to"`
	MaxRows        int    `json:"max_rows"`
	Preset         string `json:"preset"`
	Search         string `json:"search"`
	AfterExclusive bool   `json:"after_exclusive"`
}

// observePresetErrors is the only guided-path preset today: SeverityText == error.
// Presets are resolved server-side (not by concatenating
// client-supplied SQL) so the same parameterization/validation always apply.
const observePresetErrors = "errors"

func validateObservePreset(preset string) error {
	switch preset {
	case "", observePresetErrors:
		return nil
	default:
		return fmt.Errorf("unknown preset %q", preset)
	}
}

func (s *Server) handleObserveClickHouseQuery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	dsn, _, err := resolveBucketClickHouseDSN(s.store.path(id), s.opts.ClickHouseDSN)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if dsn == "" {
		writeError(w, http.StatusServiceUnavailable, "clickhouse not configured (push observe.conf or set --clickhouse-dsn / KIVE_CLICKHOUSE_DSN)")
		return
	}

	var req observeQueryRequest
	if err := readJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}

	maxRows := req.MaxRows
	if maxRows <= 0 {
		maxRows = observeDefaultMaxRows
	}
	if maxRows > observeHardMaxRows {
		maxRows = observeHardMaxRows
	}

	sqlText := strings.TrimSpace(req.SQL)
	job := strings.TrimSpace(req.Job)
	allocation := strings.TrimSpace(req.Allocation)
	search := strings.TrimSpace(req.Search)
	if len(search) > observeMaxSearchLen {
		writeError(w, http.StatusBadRequest, "search too long")
		return
	}
	preset := strings.TrimSpace(req.Preset)
	if err := validateObservePreset(preset); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fromUTC, err := parseObserveUTC(req.From)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid from: "+err.Error())
		return
	}
	toUTC, err := parseObserveUTC(req.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid to: "+err.Error())
		return
	}
	if fromUTC != "" && toUTC != "" && fromUTC >= toUTC {
		writeError(w, http.StatusBadRequest, "from must be earlier than to")
		return
	}

	// execSQL is what actually runs (parameterized: job/allocation/timestamps
	// are never concatenated into the query text). displaySQL is a
	// human-readable, self-contained rendering returned to the UI so the SQL
	// panel can show/copy/re-run a real statement.
	var execSQL, displaySQL string
	var params map[string]string
	if sqlText == "" {
		execSQL, displaySQL, params = buildDefaultObserveSQL(job, allocation, search, fromUTC, toUTC, maxRows, preset, req.AfterExclusive)
		// Defense in depth: the generated template is always a plain SELECT
		// over kive.logs, so this should never fail; treat it as a bug
		// (not a client error) if it ever does.
		if err := validateGeneratedObserveSQL(execSQL); err != nil {
			writeError(w, http.StatusInternalServerError, "internal: generated query failed validation: "+err.Error())
			return
		}
	} else {
		execSQL, displaySQL, err = prepareObserveSQL(sqlText, maxRows)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if !s.observeQueryLimiter.tryAcquire(id) {
		writeError(w, http.StatusTooManyRequests, "too many concurrent ClickHouse queries for this bucket; wait for one to finish")
		return
	}
	defer s.observeQueryLimiter.release(id)

	ctx, cancel := context.WithTimeout(r.Context(), observeQueryTimeout)
	defer cancel()
	started := time.Now()
	columns, rows, _, err := s.execClickHouseQuery(ctx, s.store.path(id), dsn, execSQL, params)
	elapsedMs := time.Since(started).Milliseconds()
	if err != nil {
		if ctx.Err() != nil || isTimeoutErr(err) {
			writeError(w, http.StatusGatewayTimeout, "clickhouse query timed out")
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	// When execSQL != displaySQL, we control the row cap and asked for one
	// extra row (see buildDefaultObserveSQL / prepareObserveSQL), so
	// len(rows) > maxRows is an exact truncation signal, not a guess. When
	// the user's own raw SQL already had a LIMIT, execSQL == displaySQL and
	// we fall back to the previous best-effort heuristic.
	var truncated bool
	if execSQL != displaySQL {
		truncated = len(rows) > maxRows
		if truncated {
			rows = rows[:maxRows]
		}
	} else {
		truncated = len(rows) >= maxRows && maxRows > 0
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"columns":    columns,
		"rows":       rows,
		"row_count":  len(rows),
		"elapsed_ms": elapsedMs,
		"truncated":  truncated,
		"sql":        displaySQL,
	})
}

// buildDefaultObserveSQL builds the guided-mode query in two forms:
//
//   - execSQL uses ClickHouse's native query parameters ({name:Type}) for every
//     externally-controlled string value (job, allocation, timestamps), so
//     job/allocation/time-range values are never concatenated into SQL text.
//     ClickHouse itself parses and binds these safely — see
//     https://clickhouse.com/docs/en/interfaces/http#cli-queries-with-parameters.
//   - displaySQL is a self-contained, human-readable rendering (values
//     inlined via escapeClickHouseString) returned to the UI for the SQL
//     panel; it is never the string sent to ClickHouse for this request.
//
// params holds the "param_<name>" values the caller must attach to the
// ClickHouse HTTP request alongside execSQL.
func buildDefaultObserveSQL(job, allocation, search, fromUTC, toUTC string, maxRows int, preset string, afterExclusive bool) (execSQL, displaySQL string, params map[string]string) {
	params = map[string]string{}
	var exec, disp strings.Builder
	header := "SELECT\n" +
		"  Timestamp,\n" +
		"  Job AS job,\n" +
		"  SourceIP AS source_ip,\n" +
		"  Body\n" +
		"FROM kive.logs\n" +
		"WHERE 1"
	exec.WriteString(header)
	disp.WriteString(header)
	if preset == observePresetErrors {
		cond := "\n  AND lowerUTF8(SeverityText) = 'error'"
		exec.WriteString(cond)
		disp.WriteString(cond)
	}
	if job != "" {
		exec.WriteString("\n  AND Job = {job:String}")
		disp.WriteString("\n  AND Job = '" + escapeClickHouseString(job) + "'")
		params["job"] = job
	}
	if allocation != "" {
		exec.WriteString("\n  AND Allocation = {allocation:String}")
		disp.WriteString("\n  AND Allocation = '" + escapeClickHouseString(allocation) + "'")
		params["allocation"] = allocation
	}
	if search != "" {
		exec.WriteString("\n  AND positionCaseInsensitiveUTF8(Body, {search:String}) > 0")
		disp.WriteString("\n  AND positionCaseInsensitiveUTF8(Body, '" + escapeClickHouseString(search) + "') > 0")
		params["search"] = search
	}
	if fromUTC != "" {
		op := ">="
		if afterExclusive {
			op = ">"
		}
		exec.WriteString(fmt.Sprintf("\n  AND Timestamp %s {from_ts:String}", op))
		disp.WriteString(fmt.Sprintf("\n  AND Timestamp %s '%s'", op, escapeClickHouseString(fromUTC)))
		params["from_ts"] = fromUTC
	}
	if toUTC != "" {
		exec.WriteString("\n  AND Timestamp < {to_ts:String}")
		disp.WriteString("\n  AND Timestamp < '" + escapeClickHouseString(toUTC) + "'")
		params["to_ts"] = toUTC
	}
	// Fetch one extra row so the caller can tell "exactly maxRows rows
	// exist" apart from "more rows were available" instead of guessing from
	// len(rows) == maxRows (which false-positives when the result set just
	// happens to match exactly). displaySQL still shows the intended/requested
	// limit since that extra row is trimmed before the response is built.
	exec.WriteString(fmt.Sprintf("\nORDER BY Timestamp DESC\nLIMIT %d", maxRows+1))
	disp.WriteString(fmt.Sprintf("\nORDER BY Timestamp DESC\nLIMIT %d", maxRows))
	return exec.String(), disp.String(), params
}

// parseObserveUTC normalizes UI/API time filters to "YYYY-MM-DD HH:MM:SS" (UTC).
// Empty input is allowed. Rejects anything that is not a plain datetime.
func parseObserveUTC(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04",
		time.RFC3339,
	}
	var parsed time.Time
	var err error
	for _, layout := range layouts {
		parsed, err = time.Parse(layout, s)
		if err == nil {
			return parsed.UTC().Format("2006-01-02 15:04:05"), nil
		}
	}
	return "", fmt.Errorf("want YYYY-MM-DD HH:MM[:SS] (UTC)")
}

// escapeClickHouseString escapes a value for inlining into a ClickHouse
// string literal. Only used to build the human-readable displaySQL (see
// buildDefaultObserveSQL); real query execution uses native parameters
// instead. Backslash MUST be escaped before the quote: ClickHouse (like
// MySQL) treats '\' as a string-literal escape character, so a value ending
// in '\' can otherwise "consume" the closing quote and break out of the
// literal even though every "'" was doubled.
func escapeClickHouseString(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "'", "''")
	return s
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded")
}

func isUnreachableErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "no route to host") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "connection reset")
}

const prometheusUnreachableYet = "Prometheus is allocated but not reachable yet. It may still be starting after deploy."
const clickHouseUnreachableYet = "ClickHouse is allocated but not reachable yet. It may still be starting after deploy."

func prometheusReachabilityError(err error) string {
	if isUnreachableErr(err) {
		return prometheusUnreachableYet
	}
	return err.Error()
}

func clickHouseReachabilityError(err error) string {
	// A deployed worker that has not written certs/server.crt yet is still
	// starting. Surface the same message as a refused connection.
	if isUnreachableErr(err) || errors.Is(err, kv.ErrNotFound) {
		return clickHouseUnreachableYet
	}
	return err.Error()
}

// prepareObserveSQL validates a user-supplied advanced-mode query and
// returns the SQL to execute alongside the SQL to display back to the user.
// When the query has no LIMIT of its own, the two diverge the same way
// buildDefaultObserveSQL's do: execSQL asks for one extra row so the caller
// can detect exact truncation, displaySQL shows the requested limit as-is.
// If the user already wrote their own LIMIT, we don't rewrite it (it may be
// buried in a subquery), so execSQL == displaySQL and truncation detection
// for that case remains a best-effort heuristic.
func prepareObserveSQL(sql string, maxRows int) (execSQL, displaySQL string, err error) {
	trimmed := strings.TrimSpace(sql)
	trimmed = strings.TrimSuffix(trimmed, ";")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return "", "", fmt.Errorf("empty sql")
	}
	if strings.Contains(trimmed, ";") {
		return "", "", fmt.Errorf("multi-statement sql is not allowed")
	}
	if err := validateReadOnlyObserveSQL(trimmed); err != nil {
		return "", "", err
	}
	if observeLimitRE.MatchString(trimmed) {
		return trimmed, trimmed, nil
	}
	execSQL = trimmed + fmt.Sprintf("\nLIMIT %d", maxRows+1)
	displaySQL = trimmed + fmt.Sprintf("\nLIMIT %d", maxRows)
	return execSQL, displaySQL, nil
}

func validateReadOnlyObserveSQL(sql string) error {
	stripped := stripSQLComments(sql)
	stripped = strings.TrimSpace(stripped)
	if stripped == "" {
		return fmt.Errorf("empty sql")
	}
	first := firstSQLKeyword(stripped)
	switch first {
	case "SELECT", "WITH", "SHOW", "DESCRIBE", "DESC", "EXPLAIN":
	default:
		return fmt.Errorf("only read-only statements are allowed (got %q)", first)
	}
	if observeDangerousFuncRE.MatchString(stripped) {
		return fmt.Errorf("query uses a disallowed table function")
	}
	if observeDangerousSchemaRE.MatchString(stripped) {
		return fmt.Errorf("query references a disallowed system table")
	}
	if observeSettingsClauseRE.MatchString(stripped) {
		return fmt.Errorf("SETTINGS clause is not allowed")
	}
	return nil
}

func stripSQLComments(sql string) string {
	sql = observeCommentRE.ReplaceAllString(sql, " ")
	sql = observeLineRE.ReplaceAllString(sql, " ")
	return sql
}

func firstSQLKeyword(sql string) string {
	for _, tok := range strings.Fields(sql) {
		up := strings.ToUpper(tok)
		if up != "" {
			return up
		}
	}
	return ""
}

type clickHouseJSONResult struct {
	Meta []struct {
		Name string `json:"name"`
	} `json:"meta"`
	Data       [][]any `json:"data"`
	Rows       int     `json:"rows"`
	Statistics struct {
		Elapsed float64 `json:"elapsed"`
	} `json:"statistics"`
}

func (s *Server) execClickHouseQuery(ctx context.Context, bucketDir, dsn, sql string, params map[string]string) (columns []string, rows [][]any, elapsedMs int64, err error) {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("clickhouse dsn: %w", err)
	}

	// Credentials go in the Authorization header, not the query string:
	// URLs are far more likely to be captured verbatim by proxy/load-balancer
	// access logs, error traces, etc.
	var basicUser, basicPass string
	hasBasicAuth := false
	if u.User != nil {
		basicUser = u.User.Username()
		if pass, ok := u.User.Password(); ok {
			basicPass = pass
		}
		hasBasicAuth = true
	}

	q := u.Query()
	db := strings.Trim(u.Path, "/")
	if db != "" {
		q.Set("database", db)
	}
	q.Set("default_format", "JSONCompact")
	// Ask ClickHouse to cancel the query itself once it notices our HTTP
	// connection closed (e.g. on Go-side context timeout/cancel) and to cap
	// its own execution time to our remaining deadline. Without this, a
	// slow/expensive query keeps consuming ClickHouse resources after we've
	// already given up and returned a timeout to the caller.
	q.Set("cancel_http_readonly_queries_on_client_close", "1")
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			q.Set("max_execution_time", fmt.Sprintf("%.3f", remaining.Seconds()))
		}
	}
	// Native ClickHouse query parameters (bound server-side against the
	// {name:Type} placeholders in sql) — see buildDefaultObserveSQL.
	for name, value := range params {
		q.Set("param_"+name, value)
	}
	u.RawQuery = q.Encode()
	u.User = nil
	u.Path = "/"
	u.Fragment = ""

	req, err := newClickHouseRequest(ctx, http.MethodPost, u.String(), bytes.NewBufferString(sql))
	if err != nil {
		return nil, nil, 0, err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if hasBasicAuth {
		req.SetBasicAuth(basicUser, basicPass)
	}

	client, err := s.clickHouseHTTPClient(bucketDir, dsn)
	if err != nil {
		return nil, nil, 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("clickhouse request: %w", err)
	}
	defer resp.Body.Close()
	// Read one byte past the cap so we can tell "the response was exactly at
	// the limit" apart from "the response was truncated" and return a clear,
	// actionable error for the latter instead of a confusing JSON decode
	// failure on the cut-off bytes.
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(observeMaxResponseBytes)+1))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("read clickhouse response: %w", err)
	}
	if len(body) > observeMaxResponseBytes {
		return nil, nil, 0, fmt.Errorf("clickhouse response exceeded the %d MB limit; narrow the query (add filters and/or a smaller LIMIT) and try again", observeMaxResponseBytes>>20)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return nil, nil, 0, fmt.Errorf("clickhouse: %s", msg)
	}

	var parsed clickHouseJSONResult
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, nil, 0, fmt.Errorf("decode clickhouse json: %w", err)
	}
	columns = make([]string, 0, len(parsed.Meta))
	for _, m := range parsed.Meta {
		columns = append(columns, m.Name)
	}
	rows = parsed.Data
	if rows == nil {
		rows = [][]any{}
	}
	elapsedMs = int64(parsed.Statistics.Elapsed * 1000)
	return columns, rows, elapsedMs, nil
}
