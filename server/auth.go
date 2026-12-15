// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
)

type authKind uint8

const (
	authNone authKind = iota
	authBearer
	authSession
)

func validateServerOptions(opts *Options) error {
	opts.Token = strings.TrimSpace(opts.Token)
	if opts.Token == "" {
		return fmt.Errorf("server token required (--token or KIVE_SERVE_TOKEN)")
	}
	opts.TLSCert = strings.TrimSpace(opts.TLSCert)
	opts.TLSKey = strings.TrimSpace(opts.TLSKey)
	if (opts.TLSCert == "") != (opts.TLSKey == "") {
		return fmt.Errorf("both --tls-cert and --tls-key are required together")
	}
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:9090"
	}
	if !isLoopbackListenAddr(opts.Addr) && opts.TLSCert == "" {
		return fmt.Errorf("non-loopback --addr %q requires --tls-cert and --tls-key", opts.Addr)
	}
	if opts.MaxConcurrentOps < 0 {
		return fmt.Errorf("max_concurrent_ops must be >= 0")
	}
	return nil
}

func requestRequiresAuth(r *http.Request) bool {
	if r.Method == http.MethodPost && r.URL.Path == "/api/auth/session" {
		return false
	}
	reqPath := r.URL.Path
	if strings.HasPrefix(reqPath, "/api/") || reqPath == "/api" {
		return true
	}
	if reqPath == "/openapi.yaml" {
		return true
	}
	if reqPath == "/docs" || strings.HasPrefix(reqPath, "/docs/") {
		return true
	}
	// Login shell + static assets are public; other paths require auth.
	if isPublicUIAsset(reqPath) {
		return false
	}
	return true
}

// authIPBlocked is the limiter check. Tests force it false so recordFailure
// can return true; a sequential caller hits blocked first.
var authIPBlocked = func(s *Server, ip string) bool {
	return s.bearerLimiter.blocked(ip)
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !requestRequiresAuth(r) {
			next.ServeHTTP(w, r)
			return
		}
		ip := s.clientIP(r)
		if authIPBlocked(s, ip) {
			writeError(w, http.StatusTooManyRequests, "too many auth failures")
			return
		}
		kind := s.authenticate(r)
		if kind == authNone {
			if s.bearerLimiter.recordFailure(ip) {
				writeError(w, http.StatusTooManyRequests, "too many auth failures")
				return
			}
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		s.bearerLimiter.clear(ip)
		if kind == authSession && isUnsafeMethod(r.Method) && !s.validSessionCSRF(r) {
			writeError(w, http.StatusForbidden, "csrf validation failed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) authenticate(r *http.Request) authKind {
	if s.validBearer(r) {
		return authBearer
	}
	if s.session != nil && s.session.validCookie(r) {
		return authSession
	}
	return authNone
}

func (s *Server) validBearer(r *http.Request) bool {
	got := requestBearerToken(r)
	want := s.opts.Token
	if got == "" || want == "" {
		return false
	}
	if len(got) != len(want) {
		// Constant-time compare requires equal length; still burn a compare.
		subtle.ConstantTimeCompare([]byte(want), []byte(want))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func requestBearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(auth) >= len(prefix) && strings.EqualFold(auth[:len(prefix)], prefix) {
		return strings.TrimSpace(auth[len(prefix):])
	}
	return ""
}
