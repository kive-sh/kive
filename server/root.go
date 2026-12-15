// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package server implements kive server: multi-bucket HTTP control plane.
package server

import (
	"fmt"
	"os"
	"path/filepath"

	"kive/bucket"
)

// Options configures the HTTP server.
type Options struct {
	Root    string
	Addr    string
	Token   string // required bearer token (--token / KIVE_SERVE_TOKEN)
	TLSCert string // optional PEM certificate path (with TLSKey)
	TLSKey  string // optional TLS private key path (with TLSCert)

	// TrustedProxy indicates the server sits behind a trusted reverse proxy
	// that terminates TLS. When true, the request scheme is taken from
	// X-Forwarded-Proto (for Secure cookies, HSTS, and CSRF origin checks) and
	// the client IP is taken from the rightmost X-Forwarded-For entry. Leave
	// false for direct exposure so forwarded headers are never trusted.
	TrustedProxy bool

	// MaxConcurrentOps caps active async bucket runs server-wide (0 = unlimited).
	// CLI/conf default is DefaultMaxConcurrentOps (2). Programmatic New with
	// zero leaves unlimited so tests can run multi-bucket concurrency freely.
	MaxConcurrentOps int

	// Failure webhook (optional). WebhookURL is a direct URL (env); WebhookFile
	// is a path to a 0600 block-conf file (same format as webhook.conf). At New,
	// WebhookEntries is set to the resolved server-wide defaults (URL wins over
	// file). Never store the URL in kive.server.conf — only webhook_file (path)
	// is allowed there.
	WebhookURL     string
	WebhookFile    string
	WebhookEntries []bucket.WebhookEntry // resolved at New; do not set via conf

	// ClickHouse observe store (optional). ClickHouseDSN is a direct HTTP URL
	// (env/flag); ClickHouseDSNFile is a path to a 0600 file containing the URL.
	// At New, ClickHouseDSN is set to the resolved value (DSN wins over file).
	// Never store the DSN secret in kive.server.conf — only clickhouse_dsn_file.
	ClickHouseDSN     string
	ClickHouseDSNFile string

	// MCPActions registers MCP tools that start runs: run_command, hooks, and
	// worker facts, uptime, and sysstat. Read tools stay available either way.
	// Set via mcp_actions in kive.server.conf, KIVE_MCP_ACTIONS, or --mcp-actions.
	MCPActions bool
}

// absPath resolves a filesystem path. Tests replace it because filepath.Abs
// does not fail for a normal relative path.
var absPath = filepath.Abs

// ValidateRoot ensures root is usable as a server root (not a bucket).
func ValidateRoot(root string) (string, error) {
	abs, err := absPath(root)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(abs, 0o755); err != nil {
				return "", fmt.Errorf("create server root: %w", err)
			}
		} else {
			return "", err
		}
	} else if !info.IsDir() {
		return "", fmt.Errorf("server root is not a directory: %s", abs)
	}

	if LooksLikeBucketRoot(abs) {
		return "", fmt.Errorf("cannot start kive server inside a bucket directory (%s); use a parent directory for managed buckets", abs)
	}
	return abs, nil
}

// LooksLikeBucketRoot reports whether dir is a kive bucket or serve bucket (bucket.json).
func LooksLikeBucketRoot(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "bucket.json")); err == nil {
		return true
	}
	return bucket.LooksLikeBucket(dir)
}
