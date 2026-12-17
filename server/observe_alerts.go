// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kive/store"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// observeAlertsTimeout bounds a live alerts poll. Tests shorten it.
var observeAlertsTimeout = 10 * time.Second

// resolveBucketPrometheusURL picks the Prometheus base URL for live alerts.
// prometheusConsoleURL resolves the allocated Prometheus UI. Tests replace it
// because a catalog without a live allocation returns an empty URL.
var prometheusConsoleURL = resolvePrometheusConsoleBaseURL

// source is "observe.conf", "allocation", or "".
func (s *Server) resolveBucketPrometheusURL(bucketID string) (baseURL, source string, err error) {
	cfg, err := loadBucketObserveConf(s.store.path(bucketID))
	if err != nil {
		return "", "", err
	}
	if cfg.HasPrometheusURL {
		if cfg.PrometheusURL == "" {
			return "", "observe.conf", nil
		}
		if err := validatePrometheusURL(cfg.PrometheusURL); err != nil {
			return "", "observe.conf", err
		}
		return strings.TrimRight(cfg.PrometheusURL, "/"), "observe.conf", nil
	}
	var allocURL string
	err = s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		u, err := allocationPrometheusURL(tx)
		if err != nil {
			return err
		}
		allocURL = u
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if allocURL == "" {
		return "", "", nil
	}
	return strings.TrimRight(allocURL, "/"), "allocation", nil
}

type prometheusAlertsAPIResponse struct {
	Status string `json:"status"`
	Data   struct {
		Alerts []prometheusAlertAPI `json:"alerts"`
	} `json:"data"`
	Error     string `json:"error"`
	ErrorType string `json:"errorType"`
}

type prometheusAlertAPI struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	State       string            `json:"state"`
	ActiveAt    *time.Time        `json:"activeAt"`
	Value       any               `json:"value"`
}

func (s *Server) handleObserveAlerts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if !s.requireObserveFeature(w, id) {
		return
	}
	s.maybeEnsureAutoObserveConf(id)
	baseURL, source, err := s.resolveBucketPrometheusURL(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if baseURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"configured":     false,
			"source":         source,
			"prometheus_url": "",
			"alerts":         []any{},
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), observeAlertsTimeout)
	defer cancel()
	alerts, err := s.fetchPrometheusAlerts(ctx, id, s.store.path(id), baseURL)
	if err != nil {
		if errors.Is(err, errPrometheusBusy) {
			writeError(w, http.StatusTooManyRequests, errPrometheusBusy.Error())
			return
		}
		if ctx.Err() != nil || isTimeoutErr(err) {
			writeError(w, http.StatusGatewayTimeout, "prometheus alerts timed out")
			return
		}
		writeError(w, http.StatusBadGateway, prometheusReachabilityError(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":     true,
		"source":         source,
		"prometheus_url": redactURLPassword(baseURL),
		"alerts":         alerts,
	})
}

func redactURLPassword(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return raw
	}
	name := u.User.Username()
	if name == "" {
		u.User = nil
	} else {
		u.User = url.User(name)
	}
	return u.String()
}

func loadBucketCAPEM(bucketDir string) ([]byte, error) {
	for _, name := range []string{"ca-trust.crt", "ca.crt"} {
		path := filepath.Join(bucketDir, "secrets", name)
		data, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		return data, nil
	}
	return nil, nil
}

// prometheusHTTPClient returns an HTTP client for a bucket's Prometheus. The
// underlying transport (and therefore its connection pool) is reused across
// queries and alerts polls so kive keeps a warm keep-alive/HTTP2 connection
// instead of opening a fresh TLS handshake per request. The returned client is
// a cheap per-call wrapper; callers may set their own Timeout on it.
func (s *Server) prometheusHTTPClient(bucketDir, rawURL string, ignoreValidation bool) (*http.Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("prometheus url: %w", err)
	}
	if u.Scheme != "https" {
		// Plain HTTP reuses the shared, pooled default transport.
		return &http.Client{Timeout: observeAlertsTimeout}, nil
	}

	var caPEM []byte
	if !ignoreValidation {
		caPEM, err = loadBucketCAPEM(bucketDir)
		if err != nil {
			return nil, fmt.Errorf("read bucket CA: %w", err)
		}
	}
	transport, err := s.prometheusTransport(u.Host, ignoreValidation, caPEM)
	if err != nil {
		return nil, err
	}
	return &http.Client{Timeout: observeAlertsTimeout, Transport: transport}, nil
}

// prometheusTransport builds (once) and caches an *http.Transport per bucket
// Prometheus, keyed by host plus TLS identity (skip-verify flag and CA
// fingerprint) so a config or CA change transparently yields a fresh pool.
func (s *Server) prometheusTransport(host string, ignoreValidation bool, caPEM []byte) (*http.Transport, error) {
	sum := sha256.Sum256(caPEM)
	key := fmt.Sprintf("%s|%t|%x", host, ignoreValidation, sum[:8])

	s.promTransportsMu.Lock()
	if s.promTransports == nil {
		s.promTransports = make(map[string]*http.Transport)
	}
	if t := s.promTransports[key]; t != nil {
		s.promTransportsMu.Unlock()
		return t, nil
	}
	s.promTransportsMu.Unlock()

	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("default HTTP transport is not an *http.Transport")
	}
	transport := base.Clone()
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if ignoreValidation {
		// Temporary escape hatch via observe.conf prometheus.tls_skip_verify(true).
		tlsCfg.InsecureSkipVerify = true //nolint:gosec
	} else {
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
	}
	transport.TLSClientConfig = tlsCfg
	// Reuse a warm HTTP/2 connection (Prometheus serves http2); pool sizing is
	// aligned with the per-bucket in-flight cap.
	transport.ForceAttemptHTTP2 = true
	transport.MaxIdleConnsPerHost = observePrometheusMaxInFlightPerBucket
	transport.MaxConnsPerHost = observePrometheusMaxInFlightPerBucket
	transport.IdleConnTimeout = 90 * time.Second

	s.promTransportsMu.Lock()
	defer s.promTransportsMu.Unlock()
	if s.promTransports == nil {
		s.promTransports = make(map[string]*http.Transport)
	}
	if t := s.promTransports[key]; t != nil {
		return t, nil
	}
	s.promTransports[key] = transport
	return transport, nil
}

func (s *Server) fetchPrometheusAlerts(ctx context.Context, bucketID, bucketDir, baseURL string) ([]map[string]any, error) {
	if err := s.prometheusLimiter.acquire(ctx, bucketID); err != nil {
		return nil, err
	}
	defer s.prometheusLimiter.release(bucketID)

	endpoint := strings.TrimRight(baseURL, "/") + "/api/v1/alerts"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	ignoreValidation := false
	if cfg, err := loadBucketObserveConf(bucketDir); err == nil {
		ignoreValidation = cfg.PrometheusTLSSkipVerify
	}
	client, err := s.prometheusHTTPClient(bucketDir, baseURL, ignoreValidation)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prometheus request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read prometheus response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("prometheus: %s", msg)
	}
	var parsed prometheusAlertsAPIResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode prometheus json: %w", err)
	}
	if parsed.Status != "" && parsed.Status != "success" {
		msg := strings.TrimSpace(parsed.Error)
		if msg == "" {
			msg = parsed.Status
		}
		return nil, fmt.Errorf("prometheus: %s", msg)
	}

	out := make([]map[string]any, 0, len(parsed.Data.Alerts))
	for _, a := range parsed.Data.Alerts {
		state := strings.ToLower(strings.TrimSpace(a.State))
		if state != "firing" && state != "pending" {
			continue
		}
		labels := a.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		annotations := a.Annotations
		if annotations == nil {
			annotations = map[string]string{}
		}
		name := labels["alertname"]
		value := ""
		if a.Value != nil {
			value = fmt.Sprint(a.Value)
		}
		row := map[string]any{
			"state":       state,
			"name":        name,
			"labels":      labels,
			"annotations": annotations,
			"value":       value,
		}
		if a.ActiveAt != nil {
			row["active_at"] = a.ActiveAt.UTC().Format(time.RFC3339Nano)
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, _ := out[i]["state"].(string)
		sj, _ := out[j]["state"].(string)
		if si != sj {
			return si == "firing" && sj != "firing"
		}
		ni, _ := out[i]["name"].(string)
		nj, _ := out[j]["name"].(string)
		return ni < nj
	})
	return out, nil
}
