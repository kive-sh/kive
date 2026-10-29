// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package kivewasm is the client SDK for kive hooks compiled to wasip1
// (GOOS=wasip1 GOARCH=wasm). It exposes allocation env accessors
// plus the hook runtime API (KV store, secrets, demands, semaphores).
//
// WASI preview 1 has no TCP. The kive host imports kive.call and dispatches
// the request to the in-process runtime handler. Build with:
//
//	GOOS=wasip1 GOARCH=wasm go build -o hook.wasm .
package kivewasm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
)

const (
	wasmGuestInitialBuffer = 4096
	wasmGuestMaxResponse   = 8 << 20
)

const (
	routeStoreKeys        = "/kv"
	routeStoreKeysList    = "/kv/keys"
	routeStoreSecret      = "/kv/secret"
	routeDemands          = "/demands"
	routeSemaphoreAcquire = "/semaphore/acquire"
	routeSemaphoreRelease = "/semaphore/release"
	routeSemaphoreStatus  = "/semaphore/status"
	routeHTTP             = "/http"
	routeTLS              = "/tls"
	routeSSH              = "/ssh"
	routeTCP              = "/tcp"
	routeCurrentHook      = "/hook"
)

// AllocationID returns ALLOCATION_ID from the hook exec environment.
func AllocationID() string { return os.Getenv("ALLOCATION_ID") }

// AllocationIP returns ALLOCATION_IP from the hook exec environment.
func AllocationIP() string { return os.Getenv("ALLOCATION_IP") }

// AllocationIndex returns ALLOCATION_INDEX from the hook exec environment.
func AllocationIndex() string { return os.Getenv("ALLOCATION_INDEX") }

// IsAllocationDisabled reports whether DISABLED=1 is set for this allocation.
func IsAllocationDisabled() bool { return os.Getenv("DISABLED") == "1" }

// HookEvent returns the executed_on event that triggered this run (EVENT).
func HookEvent() string { return os.Getenv("EVENT") }

// HookName returns the current hook name (HOOK).
func HookName() string { return os.Getenv("HOOK") }

// JobName returns the current job name (JOB).
func JobName() string { return os.Getenv("JOB") }

// IsOneShot reports whether this run is the first allocation of the first
// batch. Prefer BATCH_ALLOCATIONS[0] over ALLOCATION_INDEX=0: rollout order
// can put catalog index 0 in a later batch, which would otherwise make no
// worker one-shot. Use for logic that must run exactly once per invocation.
func IsOneShot() bool {
	if v := os.Getenv("BATCH_INDEX"); v != "" && v != "0" {
		return false
	}
	if batch := strings.TrimSpace(os.Getenv("BATCH_ALLOCATIONS")); batch != "" {
		first := strings.TrimSpace(strings.SplitN(batch, ",", 2)[0])
		return AllocationIP() == first
	}
	index := os.Getenv("ALLOCATION_INDEX")
	return index == "" || index == "0"
}

// HookDemand is one dependent hook returned by ListHookDemands.
type HookDemand struct {
	Job          string         `json:"job"`
	Hook         string         `json:"hook"`
	DemandConfig map[string]any `json:"demand_config"`
}

// SemaphoreAcquireResult is returned by AcquireSemaphore.
type SemaphoreAcquireResult struct {
	Name         string `json:"name"`
	AllocationID string `json:"allocation_id"`
	Capacity     int    `json:"capacity"`
	Acquired     bool   `json:"acquired"`
}

// SemaphoreStatus describes current holders for a named semaphore.
type SemaphoreStatus struct {
	Name      string   `json:"name"`
	Capacity  int      `json:"capacity"`
	Holders   []string `json:"holders"`
	Waiting   int      `json:"waiting"`
	Available int      `json:"available"`
}

type storeKeyPayload struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	Value     string `json:"value,omitempty"`
	TTL       int    `json:"ttl,omitempty"`
	Version   *int   `json:"version,omitempty"`
}

type listKeysResponse struct {
	Namespaces map[string][]string `json:"namespaces"`
}

// Client talks to the kive hook runtime through the kive.call host import.
// Construct with NewClient. The host dispatches the call in-process.
type Client struct{}

// NewClient builds a Client.
func NewClient() *Client { return &Client{} }

// hostDo is the kive.call transport. Production uses doHost; tests may replace it.
var hostDo = doHost

func (c *Client) do(method, route string, query url.Values, body any) (int, []byte, error) {
	var encoded []byte
	if body != nil {
		var err error
		encoded, err = json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
	}
	path := route
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return hostDo(method, path, encoded)
}

func decodeJSON(status int, payload []byte, method, route string, out any) error {
	if status >= 300 {
		return fmt.Errorf("kivewasm: %s %s: %s", method, route, strings.TrimSpace(string(payload)))
	}
	if out == nil {
		return nil
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return io.EOF
	}
	return json.Unmarshal(payload, out)
}

// ErrNotFound is returned by GetStoreValue when the key is absent.
var ErrNotFound = errors.New("not found")

// GetStoreValue reads a key from an allowed namespace (GET /kv).
// version 0 is current; a negative offset reads an older value.
// A missing key returns ErrNotFound.
func (c *Client) GetStoreValue(namespace, key string, version int) (string, error) {
	status, payload, err := c.do("GET", routeStoreKeys, nil, storeKeyPayload{Namespace: namespace, Key: key, Version: &version})
	if err != nil {
		return "", err
	}
	if status == 404 {
		return "", ErrNotFound
	}
	var out storeKeyPayload
	if err := decodeJSON(status, payload, "GET", routeStoreKeys, &out); err != nil {
		return "", err
	}
	return out.Value, nil
}

// LookupStoreValue is GetStoreValue with a missing key reported as ("", nil).
func (c *Client) LookupStoreValue(namespace, key string, version int) (string, error) {
	value, err := c.GetStoreValue(namespace, key, version)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return value, err
}

// PutJobVariable writes a key under vars/job/<current job> (PUT /kv).
// ttlSeconds is optional; 0 or omitted means no expiry.
func (c *Client) PutJobVariable(key, value string, ttlSeconds ...int) error {
	payload := storeKeyPayload{Namespace: "vars/job/" + JobName(), Key: key, Value: value, TTL: firstOrZero(ttlSeconds)}
	status, body, err := c.do("PUT", routeStoreKeys, nil, payload)
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "PUT", routeStoreKeys, nil)
}

// PutJobSecret writes an encrypted key under secrets/job/<current job>
// (PUT /kv/secret). ttlSeconds is optional; 0 or omitted means no expiry.
func (c *Client) PutJobSecret(key, value string, ttlSeconds ...int) error {
	payload := storeKeyPayload{Namespace: "secrets/job/" + JobName(), Key: key, Value: value, TTL: firstOrZero(ttlSeconds)}
	status, body, err := c.do("PUT", routeStoreSecret, nil, payload)
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "PUT", routeStoreSecret, nil)
}

// DeleteJobVariable removes a key under vars/job/<current job> (DELETE /kv).
func (c *Client) DeleteJobVariable(key string) error {
	payload := storeKeyPayload{Namespace: "vars/job/" + JobName(), Key: key}
	status, body, err := c.do("DELETE", routeStoreKeys, nil, payload)
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "DELETE", routeStoreKeys, nil)
}

// DeleteJobSecret removes an encrypted key under secrets/job/<current job>
// (DELETE /kv/secret).
func (c *Client) DeleteJobSecret(key string) error {
	payload := storeKeyPayload{Namespace: "secrets/job/" + JobName(), Key: key}
	status, body, err := c.do("DELETE", routeStoreSecret, nil, payload)
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "DELETE", routeStoreSecret, nil)
}

// ListJobKeys lists keys under vars/job/<job> and secrets/job/<job>
// (GET /kv/keys). Pass "" to list both namespaces.
func (c *Client) ListJobKeys(namespace string) (map[string][]string, error) {
	payload := storeKeyPayload{Namespace: namespace}
	status, body, err := c.do("GET", routeStoreKeysList, nil, payload)
	if err != nil {
		return nil, err
	}
	var out listKeysResponse
	if err := decodeJSON(status, body, "GET", routeStoreKeysList, &out); err != nil {
		return nil, err
	}
	return out.Namespaces, nil
}

// PutRolloutOrder sets the rollout order for the current job
// (pre_deploy or cli events only). order is a list of worker IPs.
func (c *Client) PutRolloutOrder(order []string) error {
	payload := storeKeyPayload{
		Namespace: "kive/job/" + JobName(),
		Key:       "rollout_order",
		Value:     strings.Join(order, ","),
	}
	status, body, err := c.do("PUT", routeStoreKeys, nil, payload)
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "PUT", routeStoreKeys, nil)
}

// GetRolloutOrder returns the rollout order for the current job.
func (c *Client) GetRolloutOrder() (string, error) {
	return c.GetStoreValue("kive/job/"+JobName(), "rollout_order", 0)
}

// ListHookDemands lists hooks that depend on the current hook (GET /demands).
func (c *Client) ListHookDemands() ([]HookDemand, error) {
	status, body, err := c.do("GET", routeDemands, nil, nil)
	if err != nil {
		return nil, err
	}
	var out []HookDemand
	if err := decodeJSON(status, body, "GET", routeDemands, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// AcquireSemaphore blocks until this allocation holds a slot in the named
// semaphore (POST /semaphore/acquire). Use capacity=1 for a leader/mutex
// (e.g. deploy one allocation before the rest). Scoped per job and hook
// event. capacity defaults to 1 and timeoutSeconds defaults to 600 when 0.
func (c *Client) AcquireSemaphore(name string, capacity, timeoutSeconds int) (*SemaphoreAcquireResult, error) {
	if capacity <= 0 {
		capacity = 1
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 600
	}
	payload := map[string]any{"name": name, "capacity": capacity, "timeout_seconds": timeoutSeconds}
	status, body, err := c.do("POST", routeSemaphoreAcquire, nil, payload)
	if err != nil {
		return nil, err
	}
	var out SemaphoreAcquireResult
	if err := decodeJSON(status, body, "POST", routeSemaphoreAcquire, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReleaseSemaphore releases a slot held by this allocation
// (POST /semaphore/release).
func (c *Client) ReleaseSemaphore(name string) error {
	status, body, err := c.do("POST", routeSemaphoreRelease, nil, map[string]any{"name": name})
	if err != nil {
		return err
	}
	return decodeJSON(status, body, "POST", routeSemaphoreRelease, nil)
}

// SemaphoreStatus inspects holders and waiters for a named semaphore
// (GET /semaphore/status).
func (c *Client) SemaphoreStatus(name string) (*SemaphoreStatus, error) {
	status, body, err := c.do("GET", routeSemaphoreStatus, url.Values{"name": {name}}, nil)
	if err != nil {
		return nil, err
	}
	var out SemaphoreStatus
	if err := decodeJSON(status, body, "GET", routeSemaphoreStatus, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HTTPProxyTLS configures upstream TLS for HTTPRequest.
type HTTPProxyTLS struct {
	CA                 string `json:"ca,omitempty"`
	ServerName         string `json:"server_name,omitempty"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify,omitempty"`
}

// HTTPProxyResult is returned by HTTPRequest (POST /http).
type HTTPProxyResult struct {
	StatusCode int                 `json:"status_code"`
	Headers    map[string][]string `json:"headers,omitempty"`
	Body       string              `json:"body"`
	Truncated  bool                `json:"truncated"`
	Error      string              `json:"error,omitempty"`
}

// HTTPRequest performs an outbound HTTP(S) call via the runtime API proxy
// (POST /http). The destination host must be a worker IP of a job in this bucket.
func (c *Client) HTTPRequest(method, rawURL string, headers map[string]string, body string, timeoutSeconds int, tlsOpts *HTTPProxyTLS) (*HTTPProxyResult, error) {
	if timeoutSeconds <= 0 {
		timeoutSeconds = 30
	}
	if headers == nil {
		headers = map[string]string{}
	}
	tlsPayload := HTTPProxyTLS{}
	if tlsOpts != nil {
		tlsPayload = *tlsOpts
	}
	payload := map[string]any{
		"method":          method,
		"url":             rawURL,
		"headers":         headers,
		"body":            body,
		"timeout_seconds": timeoutSeconds,
		"tls":             tlsPayload,
	}
	status, respBody, err := c.do("POST", routeHTTP, nil, payload)
	if err != nil {
		return nil, err
	}
	var out HTTPProxyResult
	if err := decodeJSON(status, respBody, "POST", routeHTTP, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TLSExchangeResult is the body returned by TLSExchange (POST /tls).
type TLSExchangeResult struct {
	Body  string `json:"body"`
	Error string `json:"error,omitempty"`
}

// TLSExchange opens one TLS connection to a bucket worker, writes payload, and
// returns the bytes read before close. The port must belong to the job that
// owns that host. Dial failures come back as an error.
func (c *Client) TLSExchange(host string, port int, payload string, certPEM, keyPEM, caPEM []byte, timeoutSeconds int) (string, error) {
	if timeoutSeconds <= 0 {
		timeoutSeconds = 5
	}
	body := map[string]any{
		"host":            host,
		"port":            port,
		"payload":         payload,
		"timeout_seconds": timeoutSeconds,
		"cert_pem":        string(certPEM),
		"key_pem":         string(keyPEM),
		"ca_pem":          string(caPEM),
	}
	status, respBody, err := c.do("POST", routeTLS, nil, body)
	if err != nil {
		return "", err
	}
	var out TLSExchangeResult
	if err := decodeJSON(status, respBody, "POST", routeTLS, &out); err != nil {
		return "", err
	}
	if out.Error != "" {
		return "", errors.New(out.Error)
	}
	return out.Body, nil
}

// SSHResult is the tail returned by RunSSH. The full remote log is written to
// the hook command log as it arrives. Stdout and Stderr are the trailing bytes.
type SSHResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Error    string `json:"error,omitempty"`
}

// RunSSH runs command on a bucket worker over SSH (POST /ssh). timeoutSeconds
// 0 uses the host default (300). stdin is optional. A non-zero remote exit is
// returned in ExitCode and is not an error. Remote stdout and stderr are
// copied to the hook log as they arrive.
func (c *Client) RunSSH(host, command, stdin string, timeoutSeconds int) (*SSHResult, error) {
	return c.runSSH(host, command, stdin, timeoutSeconds, false)
}

// RunSSHQuiet is RunSSH without copying remote stdout and stderr to the hook
// log. The result still carries those tails.
func (c *Client) RunSSHQuiet(host, command, stdin string, timeoutSeconds int) (*SSHResult, error) {
	return c.runSSH(host, command, stdin, timeoutSeconds, true)
}

func (c *Client) runSSH(host, command, stdin string, timeoutSeconds int, quiet bool) (*SSHResult, error) {
	payload := map[string]any{
		"host":            host,
		"command":         command,
		"stdin":           stdin,
		"timeout_seconds": timeoutSeconds,
	}
	if quiet {
		payload["quiet"] = true
	}
	status, body, err := c.do("POST", routeSSH, nil, payload)
	if err != nil {
		return nil, err
	}
	var out SSHResult
	if err := decodeJSON(status, body, "POST", routeSSH, &out); err != nil {
		return nil, err
	}
	if out.Error != "" {
		return &out, errors.New(out.Error)
	}
	return &out, nil
}

const workerInstallRoot = "/opt/kive"

// RunMakeTarget runs make <target> in the job directory on a worker.
// Empty workerIP and job use the current allocation.
func (c *Client) RunMakeTarget(target, workerIP, job string, timeoutSeconds int) (*SSHResult, error) {
	if workerIP == "" {
		workerIP = AllocationIP()
	}
	if job == "" {
		job = JobName()
	}
	bucketID, err := c.GetStoreValue("kive/bucket", "bucket_id", 0)
	if err != nil {
		return nil, err
	}
	remote := fmt.Sprintf("make -C %s/%s/jobs/%s %s", workerInstallRoot, bucketID, job, target)
	return c.RunSSH(workerIP, remote, "", timeoutSeconds)
}

// RunRunnerTarget runs runner.py <target> --jobs <job> on a worker.
// Empty workerIP and job use the current allocation.
func (c *Client) RunRunnerTarget(target, workerIP, job string, timeoutSeconds int) (*SSHResult, error) {
	if workerIP == "" {
		workerIP = AllocationIP()
	}
	if job == "" {
		job = JobName()
	}
	bucketID, err := c.GetStoreValue("kive/bucket", "bucket_id", 0)
	if err != nil {
		return nil, err
	}
	remote := fmt.Sprintf("python3 %s/%s/bin/runner.py %s %s --jobs %s", workerInstallRoot, bucketID, bucketID, target, job)
	return c.RunSSH(workerIP, remote, "", timeoutSeconds)
}

// TCPResult is returned by TCPConnect.
type TCPResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// TCPConnect dials host:port and closes. The host must be a bucket worker and
// the port must be assigned to the job that owns that host.
func (c *Client) TCPConnect(host string, port, timeoutSeconds int) (*TCPResult, error) {
	if timeoutSeconds <= 0 {
		timeoutSeconds = 3
	}
	status, body, err := c.do("POST", routeTCP, nil, map[string]any{
		"host":            host,
		"port":            port,
		"timeout_seconds": timeoutSeconds,
	})
	if err != nil {
		return nil, err
	}
	var out TCPResult
	if err := decodeJSON(status, body, "POST", routeTCP, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HookOwnDemands is the demand declared on the running hook.
type HookOwnDemands struct {
	Job  string `json:"job"`
	Hook string `json:"hook"`
}

// CurrentHookDemands returns this hook's demands from the job manifest (GET /hook).
// Job and Hook are empty when the hook declares none.
func (c *Client) CurrentHookDemands() (HookOwnDemands, error) {
	status, body, err := c.do("GET", routeCurrentHook, nil, nil)
	if err != nil {
		return HookOwnDemands{}, err
	}
	var out HookOwnDemands
	if err := decodeJSON(status, body, "GET", routeCurrentHook, &out); err != nil {
		return HookOwnDemands{}, err
	}
	return out, nil
}

func firstOrZero(ttlSeconds []int) int {
	if len(ttlSeconds) == 0 {
		return 0
	}
	return ttlSeconds[0]
}
