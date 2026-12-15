// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package healthcheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/hooks"
	"kive/kv"
	"kive/rollout"
	"kive/store"
	"kive/utils"
	"kive/worker"
	"kive/workspace"
)

const tcpProbeMaxResponseBytes = 64 << 10

const defaultProbeTimeout = 5 * time.Second

// probeSystemCertPool is replaceable in tests (SystemCertPool failure branch).
var probeSystemCertPool = x509.SystemCertPool

var probeHTTPDefaultTransport = func() (*http.Transport, bool) {
	tr, ok := http.DefaultTransport.(*http.Transport)
	return tr, ok
}

var probeHTTPReadAll = func(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}

var probeTCPReadAll = func(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}

var probeTCPWriteString = io.WriteString

var runPreparedProbeFn = runPreparedProbe

var (
	probeRemoteShellLogged         = worker.RemoteShellCommandLoggedContext
	probeRemoteShell               = worker.RemoteShellCommandContext
	rolloutOrderForProbes          = rollout.ResolveOrder
	maxConcurrentRestartsForProbes = data.GetMaxConcurrentRestarts
	workerCATrustForProbes         = data.GetWorkerCATrust
	isAllocationActiveForProbes    = data.IsAllocationActive
	getBucketIDForPrepare          = data.GetBucketID
	getPortNumberForPrepare        = data.GetPortNumber
	resolveProbeWorkersForManifest = resolveProbeWorkers
	clientTLSConfigForProbe        = tcpClientTLSConfig
	resolveProbeSourceIPsForHint   = bucket.ResolveProbeSourceIPs
)

func runManifestProbes(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	checks []workspace.HealthCheckProbe,
	timeout time.Duration,
	opts CheckOptions,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(checks) == 0 {
		return nil
	}
	workers, err := resolveProbeWorkersForManifest(tx, job, opts)
	if err != nil {
		return err
	}
	if len(workers) == 0 {
		return nil
	}

	resolved, err := rolloutOrderForProbes(tx, job, workers)
	if err != nil {
		return err
	}
	batchSize, err := maxConcurrentRestartsForProbes(tx, job)
	if err != nil {
		return err
	}

	tlsCfg, err := probeTLSConfig(tx, checks)
	if err != nil {
		return err
	}

	var errs []error
	for _, batchIPs := range hooks.SplitWorkerBatches(resolved.Ordered, batchSize) {
		if err := ctx.Err(); err != nil {
			return utils.CancelResult(err, joinProbeErrors(utils.NonContextErrors(errs)))
		}
		if err := runManifestProbesOnWorkers(ctx, tx, rt, job, checks, timeout, batchIPs, tlsCfg); err != nil {
			errs = append(errs, err)
		}
	}
	return joinProbeErrors(errs)
}

func workerProbeContextErr(ctx context.Context) error {
	return ctx.Err()
}

func workerProbeRecordFailure(errCh chan<- error, job, workerIP string, err error) {
	errCh <- &AllocationHealthError{Job: job, WorkerIP: workerIP, Err: err}
}

func workerProbeAbortOnContext(errCh chan<- error, ctx context.Context) bool {
	if err := workerProbeContextErr(ctx); err != nil {
		errCh <- err
		return true
	}
	return false
}

func runManifestProbesOnWorkers(
	ctx context.Context,
	tx store.Tx,
	rt *bucket.Runtime,
	job string,
	checks []workspace.HealthCheckProbe,
	timeout time.Duration,
	workerIPs []string,
	tlsCfg *tls.Config,
) error {
	if len(workerIPs) == 0 || len(checks) == 0 {
		return nil
	}

	activeIPs := make([]string, 0, len(workerIPs))
	for _, workerIP := range workerIPs {
		active, err := isAllocationActiveForProbes(tx, workerIP, job)
		if err != nil {
			return err
		}
		if active {
			activeIPs = append(activeIPs, workerIP)
		}
	}
	if len(activeIPs) == 0 {
		return nil
	}

	prepared, err := prepareProbes(tx, job, checks)
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	errCh := make(chan error, len(activeIPs)*len(prepared))

	var cancelled error
	for _, workerIP := range activeIPs {
		if err := ctx.Err(); err != nil {
			cancelled = err
			break
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
		probeLoop:
			for _, probe := range prepared {
				if workerProbeAbortOnContext(errCh, ctx) {
					break probeLoop
				}
				if err := runPreparedProbeFn(ctx, rt, job, ip, probe, timeout, tlsCfg); err != nil {
					err = maybeACLTimeoutHint(err, job, ip, probe)
					workerProbeRecordFailure(errCh, job, ip, err)
					break probeLoop
				}
			}
		}(workerIP)
	}

	wg.Wait()
	close(errCh)

	var errs []error
	for err := range errCh {
		if err != nil {
			errs = append(errs, err)
		}
	}
	if cancelled != nil {
		return utils.CancelResult(cancelled, joinProbeErrors(utils.NonContextErrors(errs)))
	}
	return joinProbeErrors(errs)
}

func joinProbeErrors(errs []error) error {
	filtered := make([]error, 0, len(errs))
	for _, err := range errs {
		if err == nil {
			continue
		}
		if u, ok := err.(interface{ Unwrap() []error }); ok {
			filtered = append(filtered, u.Unwrap()...)
			continue
		}
		filtered = append(filtered, err)
	}
	if len(filtered) == 0 {
		return nil
	}
	if len(filtered) == 1 {
		return filtered[0]
	}
	return errors.Join(filtered...)
}

func probeTimeout(spec *workspace.ManifestHealthCheck) time.Duration {
	if spec == nil || spec.TimeoutSeconds <= 0 {
		return defaultProbeTimeout
	}
	return time.Duration(spec.TimeoutSeconds) * time.Second
}

func waitConfig(spec *workspace.ManifestHealthCheck, kind string) (attempts int, interval time.Duration, err error) {
	seconds, err := bucket.HealthWaitSecondsFromConfig()
	if err != nil {
		return 0, 0, err
	}
	attempts = seconds
	if attempts < 1 {
		attempts = 1
	}
	interval = waitRetryInterval
	wait := (*workspace.HealthCheckWait)(nil)
	if spec != nil {
		wait = spec.WaitFor(kind)
	}
	if wait != nil {
		if wait.Attempts > 0 {
			attempts = wait.Attempts
		}
		if wait.IntervalSeconds > 0 {
			interval = time.Duration(wait.IntervalSeconds) * time.Second
		}
	}
	return attempts, interval, nil
}

type preparedProbe struct {
	idx           int
	probe         workspace.HealthCheckProbe
	port          int
	authorization string
	aclGuarded    bool
}

// prepareProbes resolves catalog ports on the caller goroutine. The worker
// fan-out must not share store.Tx.
func prepareProbes(tx store.Tx, job string, checks []workspace.HealthCheckProbe) ([]preparedProbe, error) {
	manifest, _ := data.JobManifest(job)
	vars, _ := data.NewJobTemplateVars(tx, job)
	out := make([]preparedProbe, 0, len(checks))
	for idx, probe := range checks {
		applies, err := probeApplies(job, probe)
		if err != nil {
			return nil, err
		}
		if !applies {
			continue
		}
		prepared := preparedProbe{idx: idx, probe: probe}
		switch strings.ToLower(strings.TrimSpace(probe.Type)) {
		case "ssh":
		case "unit":
			bucketID, err := getBucketIDForPrepare(tx)
			if err != nil {
				return nil, err
			}
			cmd, err := QuadletUnitActiveCommand(bucketID, job, deployRootless())
			if err != nil {
				return nil, err
			}
			prepared.probe.Command = cmd
		case "http":
			auth, err := basicAuthorization(job, probe)
			if err != nil {
				return nil, err
			}
			prepared.authorization = auth
			port, err := getPortNumberForPrepare(tx, job, strings.TrimSpace(probe.Port))
			if err != nil {
				return nil, err
			}
			prepared.port = port
			prepared.aclGuarded = portGuardedByMetricsACL(manifest, probe.Port, vars)
		case "tcp":
			port, err := getPortNumberForPrepare(tx, job, strings.TrimSpace(probe.Port))
			if err != nil {
				return nil, err
			}
			prepared.port = port
			prepared.aclGuarded = portGuardedByMetricsACL(manifest, probe.Port, vars)
		default:
			return nil, fmt.Errorf("health_check.checks[%d]: unsupported type %q", idx, probe.Type)
		}
		out = append(out, prepared)
	}
	return out, nil
}

// kvEntry reads one KV row. Tests replace it to cover a store error that is not ErrNotFound.
var kvEntry = func(store *kv.Store, namespace, key string) (kv.Entry, error) {
	return store.Get(namespace, key, 0)
}

func probeApplies(job string, probe workspace.HealthCheckProbe) (bool, error) {
	if probe.When == nil || strings.TrimSpace(probe.When.Setting) == "" {
		return true, nil
	}
	store, err := kv.RequireStore()
	if err != nil {
		return false, fmt.Errorf("health_check when: %w", err)
	}
	entry, err := kvEntry(store, fmt.Sprintf("vars/bucket/job/%s", job), probe.When.Setting)
	if err != nil && !errors.Is(err, kv.ErrNotFound) {
		return false, fmt.Errorf("health_check when %s: %w", probe.When.Setting, err)
	}
	value := ""
	if err == nil {
		value = entry.Value
	}
	return probeWhenMatches(probe.When, value), nil
}

func probeWhenMatches(when *workspace.HealthCheckWhen, value string) bool {
	return when.Matches(value)
}

func portGuardedByMetricsACL(manifest workspace.Manifest, probePort string, vars workspace.JobTemplateVars) bool {
	probePort = strings.TrimSpace(workspace.Transpile(probePort, vars))
	if probePort == "" {
		return false
	}
	if manifest.MetricsACL != nil {
		for _, p := range manifest.MetricsACL.Ports {
			if strings.TrimSpace(workspace.Transpile(p.Name, vars)) == probePort {
				return true
			}
		}
	}
	for _, acl := range manifest.HostACLs {
		metricsExtra := false
		for _, tok := range acl.Allow {
			if tok == "metrics_extra" {
				metricsExtra = true
				break
			}
		}
		if !metricsExtra {
			continue
		}
		for _, p := range acl.Ports {
			if strings.TrimSpace(workspace.Transpile(p.Name, vars)) == probePort {
				return true
			}
		}
	}
	return false
}

func maybeACLTimeoutHint(err error, job, workerIP string, probe preparedProbe) error {
	if err == nil || !probe.aclGuarded || !isProbeTimeout(err) {
		return err
	}
	ips, resolveErr := resolveProbeSourceIPsForHint([]string{workerIP})
	if resolveErr != nil {
		return err
	}
	src := strings.Join(ips, ",")
	if src == "" {
		src = "(unknown; set KIVE_PROBE_SOURCE_IPS)"
	}
	return fmt.Errorf("%w; source %s may be blocked by metrics_acl on job %s; run kive build then kive deploy (set KIVE_PROBE_SOURCE_IPS behind NAT)", err, src, job)
}

func isProbeTimeout(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return false
}

func runPreparedProbe(ctx context.Context, rt *bucket.Runtime, job, workerIP string, prepared preparedProbe, timeout time.Duration, tlsCfg *tls.Config) error {
	switch strings.ToLower(strings.TrimSpace(prepared.probe.Type)) {
	case "ssh", "unit":
		return probeSSH(ctx, rt, job, workerIP, prepared.probe.Command, timeout)
	case "tcp":
		return probeTCP(ctx, job, workerIP, prepared.port, prepared.probe, timeout, tlsCfg)
	case "http":
		return probeHTTP(ctx, job, workerIP, prepared.port, prepared.probe, timeout, tlsCfg, prepared.authorization)
	default:
		return fmt.Errorf("health_check.checks[%d]: unsupported type %q", prepared.idx, prepared.probe.Type)
	}
}

// QuadletUnitActiveCommand is the liveness check for a job's Quadlet unit.
// rootless uses the user bus, which is where rootless Podman Quadlets run.
func QuadletUnitActiveCommand(bucketID, job string, rootless bool) (string, error) {
	if !safeUnitToken(bucketID) || !safeUnitToken(job) {
		return "", fmt.Errorf("unit probe: invalid bucket or job name")
	}
	if rootless {
		return fmt.Sprintf("systemctl --user is-active --quiet %s-%s.service", bucketID, job), nil
	}
	return fmt.Sprintf("systemctl is-active --quiet %s-%s.service", bucketID, job), nil
}

func deployRootless() bool {
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return false
	}
	return !conf.UseSUDO
}

func safeUnitToken(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

func probeSSH(ctx context.Context, rt *bucket.Runtime, job, workerIP, command string, timeout time.Duration) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return fmt.Errorf("ssh %s: empty command", workerIP)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmdCtx := bucket.CommandContext{
		Job:    job,
		Phase:  "health_check",
		Action: "ssh",
		Cmd:    command,
	}
	if rt != nil {
		if err := probeRemoteShellLogged(ctx, rt, workerIP, command, cmdCtx, timeout); err != nil {
			return fmt.Errorf("ssh %s: %w", workerIP, err)
		}
		return nil
	}
	if err := probeRemoteShell(ctx, workerIP, command, timeout); err != nil {
		return fmt.Errorf("ssh %s: %w", workerIP, err)
	}
	return nil
}

func probeTCP(ctx context.Context, job, host string, port int, probe workspace.HealthCheckProbe, timeout time.Duration, baseTLS *tls.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: timeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("tcp %s: %w", addr, err)
	}

	scheme := strings.ToLower(strings.TrimSpace(probe.Scheme))
	useTLS := scheme == "tls" || scheme == "https"
	conn := raw
	if useTLS {
		cfg, cfgErr := clientTLSConfigForProbe(job, host, probe.ClientCert, baseTLS)
		if cfgErr != nil {
			_ = raw.Close()
			return fmt.Errorf("tcp %s: %w", addr, cfgErr)
		}
		tlsConn := tls.Client(raw, cfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = tlsConn.Close()
			return fmt.Errorf("tcp %s: tls handshake: %w", addr, err)
		}
		conn = tlsConn
	}
	defer func() { _ = conn.Close() }()

	send := probe.Send
	if send == "" && probe.Expect == "" && probe.ExpectRe == "" {
		return nil
	}
	if send == "" {
		return fmt.Errorf("tcp %s: send is required with expect", addr)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	if _, err := probeTCPWriteString(conn, send); err != nil {
		return fmt.Errorf("tcp %s: send: %w", addr, err)
	}
	body, err := probeTCPReadAll(io.LimitReader(conn, tcpProbeMaxResponseBytes+1))
	if err != nil && len(body) == 0 {
		return fmt.Errorf("tcp %s: read: %w", addr, err)
	}
	if len(body) > tcpProbeMaxResponseBytes {
		body = body[:tcpProbeMaxResponseBytes]
	}
	text := string(body)
	if want := probe.Expect; want != "" && !strings.Contains(text, want) {
		return fmt.Errorf("tcp %s: response missing %q", addr, want)
	}
	if pattern := strings.TrimSpace(probe.ExpectRe); pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("tcp %s: expect_re: %w", addr, err)
		}
		if !re.MatchString(text) {
			return fmt.Errorf("tcp %s: response did not match %q", addr, pattern)
		}
	}
	return nil
}

func tcpClientTLSConfig(job, host, certName string, base *tls.Config) (*tls.Config, error) {
	var cfg *tls.Config
	if base != nil {
		cfg = base.Clone()
	} else {
		roots, err := probeSystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		cfg = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	}
	// Match hook TLSExchange: verify the chain against bucket CA, skip hostname
	// (worker leaves use IP SANs; 4lw probes dial the allocation IP).
	roots := cfg.RootCAs
	cfg.InsecureSkipVerify = true
	cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		return verifyProbeTLSChain(rawCerts, roots)
	}
	certName = strings.TrimSpace(certName)
	if certName == "" {
		return cfg, nil
	}
	store, err := kv.RequireStore()
	if err != nil {
		return nil, err
	}
	ns := fmt.Sprintf("kive/job/%s/worker/%s", job, host)
	crt, err := store.Get(ns, fmt.Sprintf("certs/%s.crt", certName), 0)
	if err != nil {
		return nil, fmt.Errorf("client_cert %s: %w", certName, err)
	}
	key, err := store.Get(ns, fmt.Sprintf("certs/%s.key", certName), 0)
	if err != nil {
		return nil, fmt.Errorf("client_cert %s key: %w", certName, err)
	}
	pair, err := tls.X509KeyPair([]byte(crt.Value), []byte(key.Value))
	if err != nil {
		return nil, fmt.Errorf("client_cert %s: %w", certName, err)
	}
	cfg.Certificates = []tls.Certificate{pair}
	return cfg, nil
}

func verifyProbeTLSChain(rawCerts [][]byte, roots *x509.CertPool) error {
	if len(rawCerts) == 0 {
		return fmt.Errorf("no peer certificate")
	}
	certs := make([]*x509.Certificate, 0, len(rawCerts))
	for _, raw := range rawCerts {
		cert, err := x509.ParseCertificate(raw)
		if err != nil {
			return err
		}
		certs = append(certs, cert)
	}
	inter := x509.NewCertPool()
	for _, cert := range certs[1:] {
		inter.AddCert(cert)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter})
	return err
}

// probeTLSConfig trusts system roots plus the bucket CA when any probe uses
// TLS (http https, or tcp tls|https). A missing trust bundle keeps system roots
// so public CAs still verify.
func probeTLSConfig(tx store.Tx, checks []workspace.HealthCheckProbe) (*tls.Config, error) {
	needsTLS := false
	for _, probe := range checks {
		scheme := strings.ToLower(strings.TrimSpace(probe.Scheme))
		switch strings.ToLower(strings.TrimSpace(probe.Type)) {
		case "http":
			if scheme == "https" {
				needsTLS = true
			}
		case "tcp":
			if scheme == "tls" || scheme == "https" {
				needsTLS = true
			}
		}
		if needsTLS {
			break
		}
	}
	if !needsTLS {
		return nil, nil
	}
	caPEM, err := workerCATrustForProbes(tx)
	if err != nil {
		return nil, err
	}
	roots, err := probeSystemCertPool()
	if err != nil || roots == nil {
		roots = x509.NewCertPool()
	}
	if strings.TrimSpace(caPEM) != "" && !roots.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, fmt.Errorf("health_check tls: bucket CA contains no valid certificates")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    roots,
	}, nil
}

// httpsProbeTLSConfig is kept for tests that still call the old name.
func httpsProbeTLSConfig(tx store.Tx, checks []workspace.HealthCheckProbe) (*tls.Config, error) {
	return probeTLSConfig(tx, checks)
}

func basicAuthorization(job string, probe workspace.HealthCheckProbe) (string, error) {
	if strings.TrimSpace(probe.BasicSecret) == "" {
		return "", nil
	}
	store, err := kv.RequireStore()
	if err != nil {
		return "", fmt.Errorf("health_check basic_auth: %w", err)
	}
	namespace := kv.SecretJobNamespace(job)
	password, err := store.GetSecret(namespace, probe.BasicSecret, 0)
	if err != nil {
		return "", fmt.Errorf("health_check basic_auth secret %s: %w", probe.BasicSecret, err)
	}
	if strings.TrimSpace(password) == "" {
		return "", fmt.Errorf("health_check basic_auth secret %s is empty", probe.BasicSecret)
	}
	user := strings.TrimSpace(probe.BasicUser)
	if key := strings.TrimSpace(probe.BasicUserSecret); key != "" {
		name, err := store.GetSecret(namespace, key, 0)
		if err != nil && !errors.Is(err, kv.ErrNotFound) {
			return "", fmt.Errorf("health_check basic_auth user_secret %s: %w", key, err)
		}
		if strings.TrimSpace(name) != "" {
			user = strings.TrimSpace(name)
		}
	}
	if user == "" {
		return "", fmt.Errorf("health_check basic_auth user is empty")
	}
	token := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
	return "Basic " + token, nil
}

func probeHTTP(ctx context.Context, job, host string, port int, probe workspace.HealthCheckProbe, timeout time.Duration, tlsCfg *tls.Config, authorization string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	scheme := strings.ToLower(strings.TrimSpace(probe.Scheme))
	if scheme == "" {
		scheme = "http"
	}
	path := probe.Path
	if path == "" {
		path = "/"
	}
	expectStatus := probe.ExpectStatus
	if expectStatus == 0 {
		expectStatus = http.StatusOK
	}

	url := fmt.Sprintf("%s://%s:%d%s", scheme, host, port, path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("http %s: %w", url, err)
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	client := &http.Client{Timeout: timeout}
	if scheme == "https" {
		cfg := tlsCfg
		if name := strings.TrimSpace(probe.ClientCert); name != "" {
			clientTLS, cfgErr := clientTLSConfigForProbe(job, host, name, tlsCfg)
			if cfgErr != nil {
				return fmt.Errorf("http %s: %w", url, cfgErr)
			}
			cfg = clientTLS
		}
		if cfg != nil {
			base, ok := probeHTTPDefaultTransport()
			if !ok {
				return fmt.Errorf("http %s: default transport is not *http.Transport", url)
			}
			transport := base.Clone()
			transport.TLSClientConfig = cfg.Clone()
			client.Transport = transport
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("http %s: %w", url, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != expectStatus {
		_, _ = io.Copy(io.Discard, resp.Body)
		return fmt.Errorf("http %s: status %d want %d", url, resp.StatusCode, expectStatus)
	}
	if probe.Expect == "" && strings.TrimSpace(probe.ExpectRe) == "" {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	body, err := probeHTTPReadAll(io.LimitReader(resp.Body, tcpProbeMaxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("http %s: read body: %w", url, err)
	}
	if len(body) > tcpProbeMaxResponseBytes {
		body = body[:tcpProbeMaxResponseBytes]
	}
	text := string(body)
	if want := probe.Expect; want != "" && !strings.Contains(text, want) {
		return fmt.Errorf("http %s: body missing %q", url, want)
	}
	if pattern := strings.TrimSpace(probe.ExpectRe); pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("http %s: expect_re: %w", url, err)
		}
		if !re.MatchString(text) {
			return fmt.Errorf("http %s: body did not match %q", url, pattern)
		}
	}
	return nil
}
