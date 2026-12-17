// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

// HTTP routes and headers for the in-process hook runtime.
//
// wasip1 hooks reach this API through kive.call. The host dispatches the
// request to the active session handler. Guests do not dial a socket.
const (
	RouteStoreKeys        = "/kv"
	RouteStoreKeysList    = "/kv/keys"
	RouteStoreSecret      = "/kv/secret"
	RouteDemands          = "/demands"
	RouteSemaphoreAcquire = "/semaphore/acquire"
	RouteSemaphoreRelease = "/semaphore/release"
	RouteSemaphoreStatus  = "/semaphore/status"
	RouteHTTP             = "/http"
	RouteTLS              = "/tls"
	RouteSSH              = "/ssh"
	RouteTCP              = "/tcp"
	RouteCurrentHook      = "/hook"

	HeaderAllocationID = "X-ALLOCATION-ID"
	HeaderHookEvent    = "EVENT"
	HeaderHookName     = "HOOK"
)

// listKeysResponse is returned by GET /kv/keys.
type listKeysResponse struct {
	Namespaces map[string][]string `json:"namespaces"`
}

// storeKeyPayload is the JSON body for GET/PUT/DELETE /kv.
// Version is required on GET /kv and GET /kv/secret: 0 is current, negative is older.
type storeKeyPayload struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
	Value     string `json:"value,omitempty"`
	// TTL is optional key lifetime in seconds; 0 or omitted means no expiry.
	TTL int `json:"ttl,omitempty"`
	// Version is a required relative offset on GET. Nil means the field was omitted.
	Version *int `json:"version,omitempty"`
}

// hookDemandPayload is one dependent hook returned by GET /demands.
type hookDemandPayload struct {
	Job          string         `json:"job"`
	Hook         string         `json:"hook"`
	DemandConfig map[string]any `json:"demand_config"`
}

// semaphoreAcquirePayload is the JSON body for POST /semaphore/acquire.
type semaphoreAcquirePayload struct {
	Name           string `json:"name"`
	Capacity       int    `json:"capacity,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

// semaphoreReleasePayload is the JSON body for POST /semaphore/release.
type semaphoreReleasePayload struct {
	Name string `json:"name"`
}

// semaphoreStatusPayload describes current holders for a job/event semaphore.
type semaphoreStatusPayload struct {
	Name      string   `json:"name"`
	Capacity  int      `json:"capacity"`
	Holders   []string `json:"holders"`
	Waiting   int      `json:"waiting"`
	Available int      `json:"available"`
}

// semaphoreAcquireResponse is returned when an allocation acquires a slot.
type semaphoreAcquireResponse struct {
	Name         string `json:"name"`
	AllocationID string `json:"allocation_id"`
	Capacity     int    `json:"capacity"`
	Acquired     bool   `json:"acquired"`
}

// httpProxyTLSOptions configures upstream TLS for POST /http.
type httpProxyTLSOptions struct {
	// CA is "bucket" (default) to trust system roots plus kive/worker certs/ca-trust.crt.
	CA string `json:"ca,omitempty"`
	// ServerName overrides the TLS hostname check (job leaf CN when URL host is an IP).
	ServerName string `json:"server_name,omitempty"`
	// InsecureSkipVerify disables certificate verification (escape hatch).
	InsecureSkipVerify bool `json:"insecure_skip_verify,omitempty"`
}

// httpProxyRequest is the JSON body for POST /http.
type httpProxyRequest struct {
	Method         string              `json:"method"`
	URL            string              `json:"url"`
	Headers        map[string]string   `json:"headers,omitempty"`
	Body           string              `json:"body,omitempty"`
	TimeoutSeconds int                 `json:"timeout_seconds,omitempty"`
	TLS            httpProxyTLSOptions `json:"tls"`
}

// httpProxyResponse is returned by POST /http for completed upstream exchanges.
type httpProxyResponse struct {
	StatusCode int                 `json:"status_code"`
	Headers    map[string][]string `json:"headers,omitempty"`
	Body       string              `json:"body"`
	Truncated  bool                `json:"truncated"`
	Error      string              `json:"error,omitempty"`
}
