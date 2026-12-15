// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package push uploads a source tar (bundle.json plus workspace files) to kive server.
package push

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/snapshot"
	"kive/store/sqlite"
)

const contentType = "application/vnd.kive.bundle+tar"

var packPushBundleFn = snapshot.PackPushBundle

var (
	openPushDatabase = data.OpenDatabase
	cookieJarNew     = func(o *cookiejar.Options) (http.CookieJar, error) {
		return cookiejar.New(o)
	}
	openPushTarFile = os.Open
	statPushTarFile = func(f *os.File) (os.FileInfo, error) { return f.Stat() }
	createPushTemp  = func(dir, pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
	newPushRequest  = http.NewRequestWithContext
	parsePushURL    = url.Parse
)

// TLS configures HTTPS trust for push API calls.
type TLS struct {
	// CACert is a PEM file path merged into the system root certificate pool.
	CACert string
	// SkipVerify disables server certificate verification.
	SkipVerify bool
}

// Options configures a push.
type Options struct {
	ServerURL string
	BucketID  string
	Token     string
	Timeout   time.Duration
	Client    *http.Client
	TLS       TLS
	// Label is an optional overall version alias for the pushed revision.
	Label string
	// Build requests a server-side catalog build after source commit.
	Build bool
	// Deploy requests server-side build then deploy after source commit.
	Deploy bool
	// LogWriter receives streamed Activity log lines when Build or Deploy is set.
	// Defaults to os.Stderr when nil.
	LogWriter io.Writer
}

type runResponse struct {
	RunID  string `json:"run_id"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

type runLogsResponse struct {
	Cursor int      `json:"cursor"`
	Lines  []string `json:"lines"`
	EOF    bool     `json:"eof"`
}

// Execute packs source files plus bundle.json and uploads that tar.
func Execute(ctx context.Context, opts Options) error {
	base, err := normalizeServerURL(opts.ServerURL)
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.BucketID) == "" {
		return fmt.Errorf("push: bucket id is required (set push.conf bucket_id)")
	}
	if strings.TrimSpace(opts.Token) == "" {
		return fmt.Errorf("push: server token is required")
	}
	if opts.Deploy {
		opts.Build = true
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	db, err := openPushDatabase(true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	meta, err := validateLocalBundle(db)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(bucket.TempLocation, 0o755); err != nil {
		return err
	}
	defer bucket.PruneTempDir()
	tarFile, err := createPushTemp(bucket.TempLocation, "push-*.tar")
	if err != nil {
		return err
	}
	tarPath := tarFile.Name()
	if err := tarFile.Close(); err != nil {
		return err
	}
	defer func() { _ = os.Remove(tarPath) }()
	if err := packPushBundleFn(bucket.Location, tarPath, meta); err != nil {
		return err
	}

	client, err := configuredClient(opts.Client, opts.Timeout, opts.TLS)
	if err != nil {
		return err
	}
	runID, err := upload(ctx, client, base, opts, tarPath)
	if err != nil {
		return err
	}
	if opts.Build || opts.Deploy {
		return followRun(ctx, client, base, opts, runID)
	}
	return waitForRun(ctx, client, base, opts, runID)
}

func validateLocalBundle(db *sqlite.DB) (data.BundleMeta, error) {
	tx, err := db.Begin()
	if err != nil {
		return data.BundleMeta{}, bucket.DatabaseError(err)
	}
	defer func() { _ = tx.Rollback() }()
	meta, err := data.GetBundleMeta(tx)
	if err != nil {
		return data.BundleMeta{}, err
	}
	if meta.BundleVersion != data.CurrentBundleVersion {
		return data.BundleMeta{}, fmt.Errorf(
			"push: local database is not a current build bundle (got version %d, expected %d); run kive build",
			meta.BundleVersion, data.CurrentBundleVersion,
		)
	}
	if meta.BuildGitHash == "" {
		return data.BundleMeta{}, fmt.Errorf("push: local database has no build identity; run kive build")
	}
	return meta, nil
}

func normalizeServerURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("push: server URL must be an absolute http(s) URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("push: server URL scheme must be http or https")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("push: server URL must not contain credentials, query, or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func configuredClient(provided *http.Client, timeout time.Duration, tlsOpts TLS) (*http.Client, error) {
	if provided != nil {
		if provided.Jar == nil {
			jar, err := cookieJarNew(nil)
			if err != nil {
				return nil, err
			}
			provided.Jar = jar
		}
		return provided, nil
	}
	jar, err := cookieJarNew(nil)
	if err != nil {
		return nil, err
	}
	transport, err := pushHTTPTransport(tlsOpts)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Jar: jar, Timeout: timeout}
	if transport != nil {
		client.Transport = transport
	}
	return client, nil
}

func pushHTTPTransport(tlsOpts TLS) (http.RoundTripper, error) {
	caPath := strings.TrimSpace(tlsOpts.CACert)
	if caPath == "" && !tlsOpts.SkipVerify {
		return nil, nil
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("push: default HTTP transport is not an *http.Transport")
	}
	transport := base.Clone()
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if tlsOpts.SkipVerify {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // explicit escape hatch
	}
	if caPath != "" {
		caPEM, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("push: --ca-cert %s: %w", caPath, err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			roots = x509.NewCertPool()
		}
		if ok := roots.AppendCertsFromPEM(caPEM); !ok {
			return nil, fmt.Errorf("push: --ca-cert %s: no valid certificates in PEM file", caPath)
		}
		tlsCfg.RootCAs = roots
	}
	transport.TLSClientConfig = tlsCfg
	return transport, nil
}

func upload(ctx context.Context, client *http.Client, base *url.URL, opts Options, filePath string) (string, error) {
	file, err := openPushTarFile(filePath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := statPushTarFile(file)
	if err != nil {
		return "", err
	}
	pushURL, err := parsePushURL(endpoint(base, "api/buckets/"+url.PathEscape(opts.BucketID)+"/push"))
	if err != nil {
		return "", err
	}
	q := pushURL.Query()
	if opts.Build {
		q.Set("build", "1")
	}
	if opts.Deploy {
		q.Set("deploy", "1")
	}
	if label := strings.TrimSpace(opts.Label); label != "" {
		q.Set("label", label)
	}
	pushURL.RawQuery = q.Encode()
	req, err := newPushRequest(ctx, http.MethodPost, pushURL.String(), file)
	if err != nil {
		return "", err
	}
	req.ContentLength = info.Size()
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	req.Header.Set("Content-Type", contentType)
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("push: upload: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return "", responseError("upload", resp)
	}
	var result runResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("push: decode upload response: %w", err)
	}
	if result.RunID == "" {
		return "", fmt.Errorf("push: server returned no run id")
	}
	return result.RunID, nil
}

func waitForRun(ctx context.Context, client *http.Client, base *url.URL, opts Options, runID string) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		result, err := getRun(ctx, client, base, opts, runID)
		if err != nil {
			return err
		}
		switch result.Status {
		case "succeeded":
			return nil
		case "failed", "cancelled":
			if result.Error == "" {
				result.Error = result.Status
			}
			return fmt.Errorf("push: server run %s: %s", result.Status, result.Error)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("push: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func followRun(ctx context.Context, client *http.Client, base *url.URL, opts Options, runID string) error {
	out := opts.LogWriter
	if out == nil {
		out = os.Stderr
	}
	cursor := 0
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("push: %w", err)
		}
		timeoutSec := 20
		if deadline, ok := ctx.Deadline(); ok {
			remaining := int(time.Until(deadline).Seconds())
			if remaining <= 0 {
				return fmt.Errorf("push: %w", context.DeadlineExceeded)
			}
			if remaining < timeoutSec {
				timeoutSec = remaining
			}
		}
		logsURL := endpoint(base, "api/buckets/"+url.PathEscape(opts.BucketID)+"/runs/"+url.PathEscape(runID)+"/logs")
		u, err := parsePushURL(logsURL)
		if err != nil {
			return err
		}
		q := u.Query()
		q.Set("after", fmt.Sprintf("%d", cursor))
		q.Set("timeout", fmt.Sprintf("%d", timeoutSec))
		u.RawQuery = q.Encode()
		req, err := newPushRequest(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+opts.Token)
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("push: poll logs: %w", err)
		}
		var payload runLogsResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&payload)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("push: poll logs: server returned %s", resp.Status)
		}
		if decodeErr != nil {
			return fmt.Errorf("push: decode logs: %w", decodeErr)
		}
		cursor = payload.Cursor
		for _, line := range payload.Lines {
			_, _ = fmt.Fprintln(out, line)
		}
		if payload.EOF {
			return waitForRun(ctx, client, base, opts, runID)
		}
	}
}

func getRun(ctx context.Context, client *http.Client, base *url.URL, opts Options, runID string) (runResponse, error) {
	req, err := newPushRequest(
		ctx, http.MethodGet,
		endpoint(base, "api/buckets/"+url.PathEscape(opts.BucketID)+"/runs/"+url.PathEscape(runID)),
		nil,
	)
	if err != nil {
		return runResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	resp, err := client.Do(req)
	if err != nil {
		return runResponse{}, fmt.Errorf("push: poll run: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return runResponse{}, fmt.Errorf("push: poll run: server returned %s", resp.Status)
	}
	var result runResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return runResponse{}, fmt.Errorf("push: decode run: %w", err)
	}
	return result, nil
}

func endpoint(base *url.URL, relative string) string {
	copy := *base
	copy.Path = path.Join(base.Path, relative)
	return copy.String()
}

func responseError(action string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var payload struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &payload)
	if payload.Error == "" {
		payload.Error = strings.TrimSpace(string(body))
	}
	if payload.Error == "" {
		payload.Error = resp.Status
	}
	return fmt.Errorf("push: %s: %s", action, payload.Error)
}
