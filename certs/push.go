// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package certs

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"

	"github.com/golang/snappy"
)

const (
	prometheusAdminUserKey = "admin_username"
	prometheusAdminPassKey = "admin_password"
	metricCertNotAfter     = "kive_cert_not_after_seconds"
	metricCertExpiring     = "kive_cert_expiring"
	metricCertExpired      = "kive_cert_expired"
	certMetricsPushTimeout = 15 * time.Second
)

var (
	certMetricsPushAttempts    = 5
	certMetricsRetryBackoff    = 2 * time.Second
	certMetricsRetryMaxBackoff = 15 * time.Second
	discoverRemoteWriteURL     = discoverPrometheusRemoteWriteURL
	pushListCertMetricsFn      = ListCertMetrics
	pushRemoteWriteAuthFn      = prometheusRemoteWriteAuth
	pushNewRemoteWriteClientFn = newRemoteWriteHTTPClient
	x509SystemCertPool         = x509.SystemCertPool
	defaultHTTPTransport       = func() (*http.Transport, bool) {
		t, ok := http.DefaultTransport.(*http.Transport)
		return t, ok
	}
	certDataGetJobs                = data.GetJobs
	certDataJobHasPrometheusConfig = data.JobHasPrometheusServerConfig
	certDataGetPrometheusAllocs    = data.GetNonRemovedAllocations
	certDataLookupJobID            = data.LookupPublicID
	findPrometheusServerJobFn      func(store.Tx) (string, error)
	kvLoadFromTransactionFn        = kv.LoadFromTransaction
	kvGetSecretFn                  = func(s *kv.Store, ns, key string, version int) (string, error) {
		return s.GetSecret(ns, key, version)
	}
	certListJobPortsFn = func(tx store.Tx, jobID string) ([]store.PortRow, error) {
		return tx.ListPortsForJob(jobID)
	}
	remoteWriteMarshalFn = func(req rwWriteRequest) ([]byte, error) { return marshalWriteRequest(req), nil }
)

func init() {
	findPrometheusServerJobFn = findPrometheusServerJob
}

type remoteWriteError struct {
	statusCode int
	body       string
}

func (e *remoteWriteError) Error() string {
	status := fmt.Sprintf("%d %s", e.statusCode, http.StatusText(e.statusCode))
	if e.body != "" {
		return fmt.Sprintf("remote write status %s: %s", status, e.body)
	}
	return fmt.Sprintf("remote write status %s", status)
}

// PushMetrics sends current certificate expiry gauges to Prometheus remote write.
// Called after deploy; failures are logged and do not fail deploy.
func PushMetrics(db store.DB) {
	PushMetricsContext(context.Background(), db)
}

// PushMetricsContext sends certificate metrics and stops retries on cancellation.
func PushMetricsContext(ctx context.Context, db store.DB) {
	backoff := 200 * time.Millisecond
	var err error
	for attempt := 1; attempt <= certMetricsPushAttempts; attempt++ {
		err = pushMetricsContext(ctx, db)
		if err == nil || ctx.Err() != nil || !isSQLiteBusy(err) {
			break
		}
		if attempt == certMetricsPushAttempts {
			break
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		if next := backoff * 2; next > certMetricsRetryMaxBackoff {
			backoff = certMetricsRetryMaxBackoff
		} else {
			backoff = next
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		log.Printf("cert metrics: %v", err)
	}
}

func isSQLiteBusy(err error) bool {
	for err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "database is locked") {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func pushMetrics(db store.DB) error {
	return pushMetricsContext(context.Background(), db)
}

func pushMetricsContext(ctx context.Context, db store.DB) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	writeURL, err := discoverRemoteWriteURL(tx)
	if err != nil {
		return err
	}
	if writeURL == "" {
		return nil
	}

	metrics, err := pushListCertMetricsFn(tx, nil, nil)
	if err != nil {
		return err
	}
	if len(metrics) == 0 {
		return nil
	}

	username, password, err := prometheusRemoteWriteAuthTx(tx)
	if err != nil {
		return err
	}

	client, err := pushNewRemoteWriteClientFn()
	if err != nil {
		return err
	}

	return remoteWriteMetricsWithRetryContext(ctx, client, writeURL, metrics, username, password)
}

func newRemoteWriteHTTPClient() (*http.Client, error) {
	caPEM, err := ReadDedupedCATrustBundle()
	if err != nil {
		return nil, fmt.Errorf("read ca-trust.crt for prometheus remote write: %w", err)
	}

	roots, err := x509SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if ok := roots.AppendCertsFromPEM(caPEM); !ok {
		return nil, errors.New("ca-trust.crt for prometheus remote write contains no valid certificates")
	}

	transport, ok := defaultHTTPTransport()
	if !ok {
		return nil, errors.New("default HTTP transport is not an *http.Transport")
	}
	transport = transport.Clone()
	configureRemoteWriteTLS(transport, roots)

	return &http.Client{Transport: transport}, nil
}

func configureRemoteWriteTLS(transport *http.Transport, roots *x509.CertPool) {
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	} else {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.RootCAs = roots
	}
}

func prometheusRemoteWriteAuth(db store.DB) (username, password string, err error) {
	tx, err := db.Begin(context.Background())
	if err != nil {
		return "", "", bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()
	return prometheusRemoteWriteAuthTx(tx)
}

func prometheusRemoteWriteAuthTx(tx store.Tx) (username, password string, err error) {
	jobName, err := findPrometheusServerJobFn(tx)
	if err != nil {
		return "", "", err
	}
	if jobName == "" {
		return "", "", nil
	}

	kvStore, err := kvLoadFromTransactionFn(tx)
	if err != nil {
		return "", "", err
	}

	ns := kv.SecretJobNamespace(jobName)
	username, err = kvGetSecretFn(kvStore, ns, prometheusAdminUserKey, 0)
	if errors.Is(err, kv.ErrNotFound) {
		username = ""
	} else if err != nil {
		return "", "", err
	}

	password, err = kvGetSecretFn(kvStore, ns, prometheusAdminPassKey, 0)
	if errors.Is(err, kv.ErrNotFound) {
		password = ""
	} else if err != nil {
		return "", "", err
	}

	if username == "" && password == "" {
		return "", "", nil
	}
	if username == "" || password == "" {
		return "", "", fmt.Errorf(
			"cert metrics: prometheus remote write requires both %s and %s in %s",
			prometheusAdminUserKey, prometheusAdminPassKey, ns,
		)
	}
	return username, password, nil
}

func remoteWriteMetricsWithRetry(writeURL string, metrics []Metric, username, password string) error {
	return remoteWriteMetricsWithRetryContext(context.Background(), http.DefaultClient, writeURL, metrics, username, password)
}

func remoteWriteMetricsWithRetryContext(ctx context.Context, client *http.Client, writeURL string, metrics []Metric, username, password string) error {
	backoff := certMetricsRetryBackoff
	var lastErr error
	for attempt := 1; attempt <= certMetricsPushAttempts; attempt++ {
		lastErr = remoteWriteMetricsContext(ctx, client, writeURL, metrics, username, password)
		if lastErr == nil {
			if attempt > 1 {
				log.Printf("cert metrics: push succeeded on attempt %d/%d", attempt, certMetricsPushAttempts)
			}
			return nil
		}
		if isRemoteWriteNotEnabled(lastErr) {
			return nil
		}
		if attempt == certMetricsPushAttempts || !isRetryableRemoteWriteError(lastErr) {
			return lastErr
		}
		log.Printf("cert metrics: attempt %d/%d failed: %v; retrying in %s", attempt, certMetricsPushAttempts, lastErr, backoff)
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
		if next := backoff * 2; next > certMetricsRetryMaxBackoff {
			backoff = certMetricsRetryMaxBackoff
		} else {
			backoff = next
		}
	}
	return lastErr
}

func isRemoteWriteNotEnabled(err error) bool {
	var rw *remoteWriteError
	if !errors.As(err, &rw) {
		return false
	}
	return rw.statusCode == http.StatusNotFound
}

func isRetryableRemoteWriteError(err error) bool {
	var rw *remoteWriteError
	if errors.As(err, &rw) {
		return rw.statusCode == http.StatusTooManyRequests || rw.statusCode >= http.StatusInternalServerError
	}
	return true
}

func discoverPrometheusRemoteWriteURL(tx store.Tx) (string, error) {
	jobName, err := findPrometheusServerJobFn(tx)
	if err != nil {
		return "", err
	}
	if jobName == "" {
		return "", nil
	}

	workers, err := certDataGetPrometheusAllocs(tx, jobName)
	if err != nil {
		return "", err
	}
	if len(workers) == 0 {
		return "", nil
	}

	scheme, port, ok, err := prometheusListen(tx, jobName)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: job %s has no http port", bucket.ErrInvalidManifest, jobName)
	}

	return fmt.Sprintf("%s://%s:%d/api/v1/write", scheme, workers[0], port), nil
}

// prometheusListen finds the Prometheus UI port. Job manifests use either
// <job>_port_http or <job>_http_port. An explicit https protocol selects TLS;
// otherwise the listener is plain HTTP.
func prometheusListen(tx store.Tx, jobName string) (scheme string, port int, ok bool, err error) {
	jobID, err := certDataLookupJobID(tx, data.PublicIDKindJob, jobName)
	if err != nil {
		return "", 0, false, err
	}
	if jobID == "" {
		return "", 0, false, nil
	}
	ports, err := certListJobPortsFn(tx, jobID)
	if err != nil {
		return "", 0, false, err
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Name < ports[j].Name })

	var chosen *store.PortRow
	for i := range ports {
		row := &ports[i]
		if row.Name == jobName+"_port_http" || row.Name == jobName+"_http_port" {
			chosen = row
			break
		}
	}
	if chosen == nil {
		for i := range ports {
			name := strings.ToLower(ports[i].Name)
			if strings.HasSuffix(name, "_http_port") || strings.HasSuffix(name, "_port_http") || strings.Contains(name, "http") {
				chosen = &ports[i]
				break
			}
		}
	}
	if chosen == nil {
		return "", 0, false, nil
	}
	if strings.EqualFold(strings.TrimSpace(chosen.Protocol), "https") {
		return "https", chosen.Port, true, nil
	}
	return "http", chosen.Port, true, nil
}

func findPrometheusServerJob(tx store.Tx) (string, error) {
	jobs, err := certDataGetJobs(tx)
	if err != nil {
		return "", err
	}
	for _, jobName := range jobs {
		hasConfig, err := certDataJobHasPrometheusConfig(tx, jobName)
		if err != nil {
			return "", err
		}
		if hasConfig {
			return jobName, nil
		}
	}
	return "", nil
}

func remoteWriteMetrics(writeURL string, metrics []Metric, username, password string) error {
	return remoteWriteMetricsContext(context.Background(), http.DefaultClient, writeURL, metrics, username, password)
}

func remoteWriteMetricsContext(ctx context.Context, client *http.Client, writeURL string, metrics []Metric, username, password string) error {
	now := time.Now()
	series := make([]rwTimeSeries, 0, len(metrics)*3)
	for _, metric := range metrics {
		labels := metricLabels(metric)
		if metric.Status != StatusInvalid && !metric.NotAfter.IsZero() {
			series = append(series, newGaugeSeries(labels, metricCertNotAfter, float64(metric.NotAfter.Unix()), now))
		}
		expiring := float64(0)
		if metric.Status == StatusExpiring {
			expiring = 1
		}
		series = append(series, newGaugeSeries(labels, metricCertExpiring, expiring, now))

		expired := float64(0)
		if metric.Status == StatusExpired {
			expired = 1
		}
		series = append(series, newGaugeSeries(labels, metricCertExpired, expired, now))
	}

	req := rwWriteRequest{Timeseries: series}
	payload, err := remoteWriteMarshalFn(req)
	if err != nil {
		return fmt.Errorf("marshal remote write: %w", err)
	}
	encoded := snappy.Encode(nil, payload)

	ctx, cancel := context.WithTimeout(ctx, certMetricsPushTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, writeURL, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/x-protobuf")
	httpReq.Header.Set("Content-Encoding", "snappy")
	httpReq.Header.Set("X-Prometheus-Remote-Write-Version", "0.1.0")
	if username != "" {
		httpReq.SetBasicAuth(username, password)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("remote write request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &remoteWriteError{
			statusCode: resp.StatusCode,
			body:       strings.TrimSpace(string(body)),
		}
	}
	return nil
}

func metricLabels(metric Metric) []rwLabel {
	labels := []rwLabel{
		{Name: "__name__", Value: metricCertNotAfter},
		{Name: "scope", Value: metric.Scope},
		{Name: "job", Value: metric.Job},
		{Name: "worker", Value: metric.WorkerIP},
		{Name: "cert", Value: metric.CertName},
		{Name: "common_name", Value: metric.CommonName},
		{Name: "status", Value: metric.Status},
	}
	sort.Slice(labels, func(i, j int) bool {
		return labels[i].Name < labels[j].Name
	})
	return labels
}

func newGaugeSeries(baseLabels []rwLabel, metricName string, value float64, ts time.Time) rwTimeSeries {
	labels := make([]rwLabel, len(baseLabels))
	copy(labels, baseLabels)
	for i := range labels {
		if labels[i].Name == "__name__" {
			labels[i].Value = metricName
			break
		}
	}
	sort.Slice(labels, func(i, j int) bool {
		return labels[i].Name < labels[j].Name
	})
	return rwTimeSeries{
		Labels: labels,
		Samples: []rwSample{{
			Value:     value,
			Timestamp: ts.UnixMilli(),
		}},
	}
}
