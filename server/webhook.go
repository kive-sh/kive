// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kive/bucket"
	"kive/conf"
)

const webhookJSONName = "webhook.conf"

const (
	webhookMaxErrorBytes = 2 << 10
	webhookMaxURLBytes   = 8 << 10
)

// webhookRetryDelay is the pause between webhook delivery attempts.
var webhookRetryDelay = 1 * time.Second

type runWebhookPayload struct {
	Event    string `json:"event"`
	BucketID string `json:"bucket_id"`
	Op       string `json:"op"`
	RunID    string `json:"run_id"`
	Error    string `json:"error,omitempty"`
}

type alertWebhookPayload struct {
	Event       string            `json:"event"`
	BucketID    string            `json:"bucket_id"`
	Name        string            `json:"name"`
	Fingerprint string            `json:"fingerprint"`
	Severity    string            `json:"severity,omitempty"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	Value       string            `json:"value,omitempty"`
	ActiveAt    string            `json:"active_at,omitempty"`
	ObservedAt  string            `json:"observed_at"`
}

const (
	webhookEventStarted       = bucket.WebhookEventNameStarted
	webhookEventSucceeded     = bucket.WebhookEventNameSucceeded
	webhookEventFailed        = bucket.WebhookEventNameFailed
	webhookEventAlertFiring   = bucket.WebhookEventNameAlertFiring
	webhookEventAlertResolved = bucket.WebhookEventNameAlertResolved
)

func webhookNotifyOp(op string) bool {
	switch op {
	case WorkerOpBuild, WorkerOpDeploy, WorkerOpScheduledDeploy, WorkerOpHealthCheck, WorkerOpPush, WorkerOpSourceRollback, WorkerOpPromote:
		return true
	default:
		return false
	}
}

func webhookJSONPath(bucketDir string) string {
	return filepath.Join(bucketDir, webhookJSONName)
}

// resolveServerWebhookEntries returns the server-wide default entries from Options.
// WebhookURL (plain URL env) wins over WebhookFile when both are set.
func resolveServerWebhookEntries(opts Options) ([]bucket.WebhookEntry, error) {
	if u := strings.TrimSpace(opts.WebhookURL); u != "" {
		if err := validateWebhookURL(u); err != nil {
			return nil, err
		}
		return []bucket.WebhookEntry{{URL: u}}, nil
	}
	path := strings.TrimSpace(opts.WebhookFile)
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read webhook file: %w", err)
	}
	cfg, err := bucket.ParseWebhookConf(path, data)
	if err != nil {
		return nil, fmt.Errorf("parse webhook file: %w", err)
	}
	if len(cfg.Entries) == 0 {
		return nil, fmt.Errorf("webhook file %q has no webhook URLs (empty url disables only for bucket overrides)", path)
	}
	for i := range cfg.Entries {
		if err := validateWebhookURL(cfg.Entries[i].URL); err != nil {
			return nil, err
		}
	}
	return append([]bucket.WebhookEntry(nil), cfg.Entries...), nil
}

func validateWebhookURL(raw string) error {
	if len(raw) > webhookMaxURLBytes {
		return fmt.Errorf("webhook url exceeds maximum size")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("webhook url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("webhook url must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("webhook url missing host")
	}
	return nil
}

// loadBucketWebhookConf reads <bucket>/webhook.conf.
// present is true when the file exists (even if entries are empty = explicit disable).
func loadBucketWebhookConf(bucketDir string) (cfg bucket.WebhookConf, present bool, err error) {
	path := webhookJSONPath(bucketDir)
	data, err := conf.ReadBytes(path)
	if err != nil {
		if os.IsNotExist(err) {
			return bucket.WebhookConf{}, false, nil
		}
		return bucket.WebhookConf{}, false, err
	}
	cfg, err = bucket.ParseWebhookConf(path, data)
	if err != nil {
		return bucket.WebhookConf{}, true, fmt.Errorf("parse webhook.conf: %w", err)
	}
	return cfg, true, nil
}

// resolveWebhookEntries picks the effective notify entries for a bucket.
// notify is false when the bucket disables webhooks or nothing is configured.
func resolveWebhookEntries(bucketDir string, serverDefaults []bucket.WebhookEntry) (entries []bucket.WebhookEntry, notify bool) {
	cfg, present, err := loadBucketWebhookConf(bucketDir)
	if err != nil {
		log.Printf("server webhook: %s: %v", bucketDir, err)
		return nil, false
	}
	if present {
		if len(cfg.Entries) == 0 {
			return nil, false
		}
		for _, e := range cfg.Entries {
			if err := validateWebhookURL(e.URL); err != nil {
				log.Printf("server webhook: %s: %v", bucketDir, err)
				return nil, false
			}
		}
		return append([]bucket.WebhookEntry(nil), cfg.Entries...), true
	}
	if len(serverDefaults) == 0 {
		return nil, false
	}
	return append([]bucket.WebhookEntry(nil), serverDefaults...), true
}

func writeBucketWebhook(bucketDir string, cfg bucket.WebhookConf) error {
	if err := os.MkdirAll(bucketDir, 0o755); err != nil {
		return err
	}
	for _, e := range cfg.Entries {
		if err := validateWebhookURL(e.URL); err != nil {
			return err
		}
	}
	body := []byte(bucket.EmitWebhookConf(cfg))
	path := webhookJSONPath(bucketDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func bucketWebhookMeta(bucketDir string, serverDefaultConfigured bool) (map[string]any, error) {
	cfg, present, err := loadBucketWebhookConf(bucketDir)
	if err != nil {
		return nil, err
	}
	entries := make([]map[string]any, 0, len(cfg.Entries))
	firstURL := ""
	for i, e := range cfg.Entries {
		if i == 0 {
			firstURL = e.URL
		}
		entries = append(entries, webhookEntryMeta(e))
	}
	return map[string]any{
		"configured":     present,
		"url":            firstURL,
		"entries":        entries,
		"server_default": serverDefaultConfigured,
	}, nil
}

func webhookEntryMeta(e bucket.WebhookEntry) map[string]any {
	timeout := e.EffectiveTimeout()
	return map[string]any{
		"url":        e.URL,
		"timeout_ms": int(timeout / time.Millisecond),
		"retry":      e.Retry,
		"events":     bucket.WebhookEventNames(e.EffectiveEvents()),
	}
}

func truncateWebhookError(msg string) string {
	if len(msg) <= webhookMaxErrorBytes {
		return msg
	}
	return msg[:webhookMaxErrorBytes] + "…"
}

// marshalWebhookPayload is json.Marshal. A plain payload cannot fail to encode.
var marshalWebhookPayload = func(v any) ([]byte, error) {
	return json.Marshal(v)
}

func postWebhook(ctx context.Context, client *http.Client, webhookURL string, payload any) error {
	body, err := marshalWebhookPayload(payload)
	if err != nil {
		return err
	}
	if client == nil {
		client = &http.Client{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func postRunWebhook(ctx context.Context, client *http.Client, webhookURL string, payload runWebhookPayload) error {
	if payload.Error != "" {
		payload.Error = truncateWebhookError(payload.Error)
	}
	return postWebhook(ctx, client, webhookURL, payload)
}

func postRunFailureWebhook(ctx context.Context, client *http.Client, webhookURL string, payload runWebhookPayload) error {
	return postRunWebhook(ctx, client, webhookURL, payload)
}

const webhookMaxInFlight = 32

var webhookSem = make(chan struct{}, webhookMaxInFlight)

func postWebhookWithRetry(ctx context.Context, entry bucket.WebhookEntry, event string, payload any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	timeout := entry.EffectiveTimeout()
	attempts := entry.Retry + 1
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			timer := time.NewTimer(webhookRetryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		client := &http.Client{Timeout: timeout}
		lastErr = postWebhook(reqCtx, client, entry.URL, payload)
		cancel()
		if lastErr == nil {
			return nil
		}
		log.Printf("server webhook: notify %s attempt %d/%d %s: %v", event, i+1, attempts, entry.URL, lastErr)
	}
	return lastErr
}

func postRunWebhookWithRetry(ctx context.Context, entry bucket.WebhookEntry, payload runWebhookPayload) error {
	return postWebhookWithRetry(ctx, entry, payload.Event, payload)
}

func notifyRunWebhookAsync(ctx context.Context, bucketDir string, serverDefaults []bucket.WebhookEntry, event, bucketID, op, runID, errMsg string) {
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		entries, ok := resolveWebhookEntries(bucketDir, serverDefaults)
		if !ok {
			return
		}
		payload := runWebhookPayload{
			Event:    event,
			BucketID: bucketID,
			Op:       op,
			RunID:    runID,
			Error:    errMsg,
		}
		for _, entry := range entries {
			if !entry.Subscribes(event) {
				continue
			}
			e := entry
			select {
			case webhookSem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				defer func() { <-webhookSem }()
				if err := postRunWebhookWithRetry(ctx, e, payload); err != nil {
					log.Printf("server webhook: notify %s %s %s: %v", event, bucketID, op, err)
				}
			}()
		}
	}()
}

func notifyRunFailureAsync(bucketDir string, serverDefaults []bucket.WebhookEntry, bucketID, op, runID, errMsg string) {
	notifyRunWebhookAsync(context.Background(), bucketDir, serverDefaults, webhookEventFailed, bucketID, op, runID, errMsg)
}

func notifyAlertWebhookAsync(ctx context.Context, bucketDir string, serverDefaults []bucket.WebhookEntry, payload alertWebhookPayload) {
	if ctx == nil {
		ctx = context.Background()
	}
	event := strings.TrimSpace(payload.Event)
	if event == "" {
		return
	}
	go func() {
		entries, ok := resolveWebhookEntries(bucketDir, serverDefaults)
		if !ok {
			return
		}
		for _, entry := range entries {
			if !entry.Subscribes(event) {
				continue
			}
			e := entry
			select {
			case webhookSem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				defer func() { <-webhookSem }()
				if err := postWebhookWithRetry(ctx, e, event, payload); err != nil {
					log.Printf("server webhook: notify %s %s %s: %v", event, payload.BucketID, payload.Name, err)
				}
			}()
		}
	}()
}
