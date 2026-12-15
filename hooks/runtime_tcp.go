// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, and distribute this software.
// See the LICENSE file (The Unlicense).

package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"kive/data"
	"kive/store"
)

const (
	tcpDefaultTimeoutSeconds = 3
	tcpMaxTimeoutSeconds     = 30
)

type tcpRequest struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
}

var hookGetPortMapInt = data.GetPortMapInt

type tcpResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func serveTCP(apiCtx *runtimeAPIContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		jobName, workerIP, _, body, err := resolveAllocationFromRequestWithID(w, r, apiCtx.gate)
		if err != nil {
			return
		}
		defer func() { _ = body.Close() }()

		var payload tcpRequest
		if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&payload); err != nil {
			writeJSONDecodeError(w, err)
			return
		}
		timeout := payload.TimeoutSeconds
		if timeout == 0 {
			timeout = tcpDefaultTimeoutSeconds
		}
		if timeout < 1 || timeout > tcpMaxTimeoutSeconds {
			http.Error(w, fmt.Sprintf("timeout_seconds must be 1..%d", tcpMaxTimeoutSeconds), http.StatusBadRequest)
			return
		}

		var allowed bool
		err = apiCtx.gate.Do(func(tx store.Tx) error {
			var checkErr error
			allowed, checkErr = dialDestinationAllowed(tx, jobName, workerIP, payload.Host, payload.Port)
			return checkErr
		})
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		if !allowed {
			http.Error(w, "host and port must belong to a job in this bucket", http.StatusBadRequest)
			return
		}

		conn, dialErr := net.DialTimeout("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(payload.Port)), time.Duration(timeout)*time.Second)
		resp := tcpResponse{OK: dialErr == nil}
		if dialErr != nil {
			resp.Error = dialErr.Error()
		} else {
			_ = conn.Close()
		}
		writeJSONResponse(w, http.StatusOK, resp)
	}
}

// dialDestinationAllowed reports whether host is a bucket worker and port is
// assigned to the job that owns that host.
func dialDestinationAllowed(tx store.Tx, currentJob, allocationIP, host string, port int) (bool, error) {
	owner, ok, err := hookHostOwner(tx, host, allocationIP, currentJob)
	if err != nil || !ok {
		return false, err
	}
	if port < 1 || port > 65535 {
		return false, nil
	}
	ports, err := hookGetPortMapInt(tx, owner)
	if err != nil {
		return false, err
	}
	for _, assigned := range ports {
		if assigned == port {
			return true, nil
		}
	}
	return false, nil
}
