// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"kive/store"
)

const (
	tlsExchangeDefaultTimeoutSeconds = 5
	tlsExchangeMaxTimeoutSeconds     = 30
	tlsExchangeMaxPayloadBytes       = 16
	tlsExchangeMaxPEMBytes           = 256 << 10
	tlsExchangeMaxResponseBytes      = 256 << 10
)

// tlsExchangeRequest is the JSON body for POST /tls.
type tlsExchangeRequest struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Payload        string `json:"payload"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	CertPEM        string `json:"cert_pem"`
	KeyPEM         string `json:"key_pem"`
	CAPEM          string `json:"ca_pem"`
}

// tlsExchangeResponse is returned by POST /tls.
var (
	hookTLSExchangeWrite   = func(w io.Writer, s string) (int, error) { return io.WriteString(w, s) }
	hookTLSExchangeReadAll = func(r io.Reader) ([]byte, error) { return io.ReadAll(r) }
)

type tlsExchangeResponse struct {
	Body  string `json:"body"`
	Error string `json:"error,omitempty"`
}

func serveTLSExchange(apiCtx *runtimeAPIContext) http.HandlerFunc {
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

		var payload tlsExchangeRequest
		if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&payload); err != nil {
			writeJSONDecodeError(w, err)
			return
		}
		timeout := payload.TimeoutSeconds
		if timeout == 0 {
			timeout = tlsExchangeDefaultTimeoutSeconds
		}
		if err := validateTLSExchange(&payload, timeout); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		var allowed bool
		err = apiCtx.gate.Do(func(tx store.Tx) error {
			var checkErr error
			allowed, checkErr = tlsExchangeDestinationAllowed(tx, jobName, workerIP, payload.Host, payload.Port)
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

		text, dialErr := dialTLSExchange(payload, time.Duration(timeout)*time.Second)
		resp := tlsExchangeResponse{Body: text}
		if dialErr != nil {
			resp.Error = dialErr.Error()
		}
		writeJSONResponse(w, http.StatusOK, resp)
	}
}

func validateTLSExchange(payload *tlsExchangeRequest, timeout int) error {
	payload.Host = strings.TrimSpace(payload.Host)
	if net.ParseIP(payload.Host) == nil {
		return fmt.Errorf("host must be a literal IP")
	}
	if payload.Port < 1 || payload.Port > 65535 {
		return fmt.Errorf("port is required")
	}
	if timeout < 1 || timeout > tlsExchangeMaxTimeoutSeconds {
		return fmt.Errorf("timeout_seconds must be 1..%d", tlsExchangeMaxTimeoutSeconds)
	}
	if payload.Payload == "" || len(payload.Payload) > tlsExchangeMaxPayloadBytes {
		return fmt.Errorf("payload must be 1..%d bytes", tlsExchangeMaxPayloadBytes)
	}
	if strings.ContainsAny(payload.Payload, "\r\n\x00") {
		return fmt.Errorf("payload must be a single line")
	}
	for _, pem := range []string{payload.CertPEM, payload.KeyPEM, payload.CAPEM} {
		if strings.TrimSpace(pem) == "" || len(pem) > tlsExchangeMaxPEMBytes {
			return fmt.Errorf("cert_pem, key_pem, and ca_pem are required")
		}
	}
	return nil
}

func tlsExchangeDestinationAllowed(tx store.Tx, jobName, workerIP, host string, port int) (bool, error) {
	return dialDestinationAllowed(tx, jobName, workerIP, host, port)
}

func dialTLSExchange(payload tlsExchangeRequest, timeout time.Duration) (string, error) {
	cert, err := tls.X509KeyPair([]byte(payload.CertPEM), []byte(payload.KeyPEM))
	if err != nil {
		return "", fmt.Errorf("client certificate: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(payload.CAPEM)) {
		return "", fmt.Errorf("ca_pem contains no certificates")
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		Certificates:       []tls.Certificate{cert},
		RootCAs:            roots,
		InsecureSkipVerify: true, // hostname check is disabled; chain is verified below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyTLSChain(rawCerts, roots)
		},
	}
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(payload.Host, strconv.Itoa(payload.Port)), cfg)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if _, err := hookTLSExchangeWrite(conn, payload.Payload); err != nil {
		return "", err
	}
	raw, err := hookTLSExchangeReadAll(io.LimitReader(conn, tlsExchangeMaxResponseBytes+1))
	if err != nil && len(raw) == 0 {
		return "", err
	}
	if len(raw) > tlsExchangeMaxResponseBytes {
		raw = raw[:tlsExchangeMaxResponseBytes]
	}
	return string(raw), nil
}

func verifyTLSChain(rawCerts [][]byte, roots *x509.CertPool) error {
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
