// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package push

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// RevisionOptions configures revision list / rollback against a server bucket.
type RevisionOptions struct {
	ServerURL string
	BucketID  string
	Token     string
	Timeout   time.Duration
	Revision  string
	Client    *http.Client
	TLS       TLS
}

// RevisionsResponse is the server source revision listing.
type RevisionsResponse struct {
	Current        string            `json:"current"`
	LastSuccessful string            `json:"last_successful"`
	Revisions      []RevisionSummary `json:"revisions"`
}

// RevisionSummary is one retained source revision.
type RevisionSummary struct {
	PushHash          string `json:"push_hash"`
	ProducerBuildHash string `json:"producer_build_hash"`
	BundleVersion     int    `json:"bundle_version"`
	Label             string `json:"label,omitempty"`
	CreatedAt         string `json:"created_at"`
	BuildResult       string `json:"build_result"`
	Kind              string `json:"kind"`
}

// ListRevisions returns current vs last-successful pointers and retained history.
func ListRevisions(ctx context.Context, opts RevisionOptions) (RevisionsResponse, error) {
	base, client, err := prepareRevisionClient(opts)
	if err != nil {
		return RevisionsResponse{}, err
	}
	req, err := newPushRequest(
		ctx, http.MethodGet,
		endpoint(base, "api/buckets/"+url.PathEscape(opts.BucketID)+"/source/revisions"),
		nil,
	)
	if err != nil {
		return RevisionsResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	resp, err := client.Do(req)
	if err != nil {
		return RevisionsResponse{}, fmt.Errorf("push revisions: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return RevisionsResponse{}, responseError("list revisions", resp)
	}
	var result RevisionsResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return RevisionsResponse{}, fmt.Errorf("push revisions: decode: %w", err)
	}
	return result, nil
}

// Rollback restores a retained revision (default last successful) and waits for rebuild.
func Rollback(ctx context.Context, opts RevisionOptions) error {
	base, client, err := prepareRevisionClient(opts)
	if err != nil {
		return err
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	body := map[string]string{}
	if rev := strings.TrimSpace(opts.Revision); rev != "" {
		body["revision"] = rev
	}
	encoded, _ := json.Marshal(body)
	req, err := newPushRequest(
		ctx, http.MethodPost,
		endpoint(base, "api/buckets/"+url.PathEscape(opts.BucketID)+"/source/rollback"),
		strings.NewReader(string(encoded)),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+opts.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("push rollback: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return responseError("rollback", resp)
	}
	var result runResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("push rollback: decode: %w", err)
	}
	if result.RunID == "" {
		return fmt.Errorf("push rollback: server returned no run id")
	}
	return waitForRun(ctx, client, base, Options{
		BucketID: opts.BucketID,
		Token:    opts.Token,
	}, result.RunID)
}

func prepareRevisionClient(opts RevisionOptions) (*url.URL, *http.Client, error) {
	base, err := normalizeServerURL(opts.ServerURL)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(opts.BucketID) == "" {
		return nil, nil, fmt.Errorf("push: bucket id is required (set push.conf bucket_id)")
	}
	if strings.TrimSpace(opts.Token) == "" {
		return nil, nil, fmt.Errorf("push: server token is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	client, err := configuredClient(opts.Client, timeout, opts.TLS)
	if err != nil {
		return nil, nil, err
	}
	return base, client, nil
}

// ResolveToken returns the CLI token from flag or environment.
func ResolveToken(flag string) string {
	if strings.TrimSpace(flag) != "" {
		return flag
	}
	return os.Getenv("KIVE_SERVE_TOKEN")
}
