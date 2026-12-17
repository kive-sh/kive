// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	serverSessionCookie = "kive_server_session"
	csrfHeader          = "X-Kive-CSRF"
	serverSessionTTL    = 12 * time.Hour
)

// readSessionNonce fills a browser-session nonce. Tests replace it; crypto/rand does not fail.
var readSessionNonce = rand.Read

type browserSession struct {
	hmacKey []byte
}

func newBrowserSession(opts Options) *browserSession {
	key := sha256.Sum256([]byte("kive/browser-session/v1\x00" + opts.Token))
	return &browserSession{
		hmacKey: key[:],
	}
}

func (b *browserSession) cookieValueV2(issued time.Time, accessTokenID string) (string, error) {
	var nonce [24]byte
	if _, err := readSessionNonce(nonce[:]); err != nil {
		return "", fmt.Errorf("generate browser session: %w", err)
	}
	tokenPart := base64.RawURLEncoding.EncodeToString([]byte(accessTokenID))
	payload := "v2." + strconv.FormatInt(issued.Unix(), 10) + "." +
		base64.RawURLEncoding.EncodeToString(nonce[:]) + "." + tokenPart
	mac := hmac.New(sha256.New, b.hmacKey)
	_, _ = mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// parseSessionCookie verifies the session cookie and returns the bound access
// token id. An empty id means a bootstrap-admin session (legacy v1 or v2).
func (b *browserSession) parseSessionCookie(r *http.Request) (accessTokenID string, ok bool) {
	c, err := r.Cookie(serverSessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	parts := strings.Split(c.Value, ".")
	var (
		version     string
		issuedUnix  int64
		nonceB64    string
		tokenIDB64  string
		sigB64      string
		payloadPart string
	)
	switch len(parts) {
	case 4:
		if parts[0] != "v1" {
			return "", false
		}
		version = "v1"
		var err error
		issuedUnix, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return "", false
		}
		nonceB64 = parts[2]
		sigB64 = parts[3]
		payloadPart = strings.Join(parts[:3], ".")
	case 5:
		if parts[0] != "v2" {
			return "", false
		}
		version = "v2"
		var err error
		issuedUnix, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return "", false
		}
		nonceB64 = parts[2]
		tokenIDB64 = parts[3]
		sigB64 = parts[4]
		payloadPart = strings.Join(parts[:4], ".")
	default:
		return "", false
	}
	if nonce, err := base64.RawURLEncoding.DecodeString(nonceB64); err != nil || len(nonce) != 24 {
		return "", false
	}
	got, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, b.hmacKey)
	_, _ = mac.Write([]byte(payloadPart))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return "", false
	}
	issued := time.Unix(issuedUnix, 0)
	now := time.Now()
	if issued.After(now.Add(time.Minute)) || now.Sub(issued) > serverSessionTTL {
		return "", false
	}
	if version == "v1" {
		return "", true
	}
	raw, err := base64.RawURLEncoding.DecodeString(tokenIDB64)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

// validCookie reports whether the browser session cookie is signed and fresh.
func (b *browserSession) validCookie(r *http.Request) bool {
	_, ok := b.parseSessionCookie(r)
	return ok
}

// csrfToken derives a per-session CSRF token bound to the exact session cookie
// value via HMAC. The browser fetches it from GET /api/auth/csrf (or the login
// response) and echoes it in the csrf header; cross-site callers cannot read the
// authenticated response body, so they cannot forge a valid token.
func (b *browserSession) csrfToken(sessionValue string) string {
	mac := hmac.New(sha256.New, b.hmacKey)
	_, _ = mac.Write([]byte("kive/csrf/v1\x00" + sessionValue))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// issueSession sets the signed session cookie and returns the CSRF token bound
// to it so the login response can echo it.
func (b *browserSession) issueSession(w http.ResponseWriter, issued time.Time, secure bool, accessTokenID string) (string, error) {
	value, err := b.cookieValueV2(issued, accessTokenID)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     serverSessionCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
		MaxAge:   int(serverSessionTTL.Seconds()),
		Expires:  issued.Add(serverSessionTTL),
	})
	return b.csrfToken(value), nil
}

func clearCookie(w http.ResponseWriter, name string, secure bool, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Path:     "/",
		HttpOnly: httpOnly,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
}

func (s *Server) clearBrowserCookies(w http.ResponseWriter, r *http.Request) {
	secure := s.requestIsHTTPS(r)
	clearCookie(w, serverSessionCookie, secure, true)
}

var recordAuthFailure = func(l *failureRateLimiter, key string) bool {
	return l.recordFailure(key)
}

func (s *Server) handleSessionLogin(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if s.bearerLimiter.blocked(ip) {
		writeError(w, http.StatusTooManyRequests, "too many auth failures")
		return
	}
	p, ok := s.resolveBearerPrincipal(r)
	if !ok {
		if recordAuthFailure(s.bearerLimiter, ip) {
			writeError(w, http.StatusTooManyRequests, "too many auth failures")
			return
		}
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	s.bearerLimiter.clear(ip)
	now := time.Now()
	secure := s.requestIsHTTPS(r)
	csrfToken, err := s.session.issueSession(w, now, secure, p.sessionTokenID())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	scopes := principalScopesForJSON(p)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"expires_in": int(serverSessionTTL.Seconds()),
		"expires_at": now.Add(serverSessionTTL).UTC().Format(time.RFC3339),
		"csrf_token": csrfToken,
		"scopes":     scopes,
	})
}

func (s *Server) handleSessionLogout(w http.ResponseWriter, r *http.Request) {
	s.clearBrowserCookies(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSessionCSRF returns the CSRF token for the current browser session so
// the SPA can obtain it after a page reload without reading cookies. Bearer
// clients (no session cookie) receive an empty token and do not need one.
func (s *Server) handleSessionCSRF(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"csrf_token": ""}
	if c, err := r.Cookie(serverSessionCookie); err == nil && c.Value != "" {
		out["csrf_token"] = s.session.csrfToken(c.Value)
	}
	if p, ok := s.principalFromSession(r); ok {
		out["scopes"] = principalScopesForJSON(p)
	}
	writeJSON(w, http.StatusOK, out)
}

func isUnsafeMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	default:
		return true
	}
}

func (s *Server) validSessionCSRF(r *http.Request) bool {
	sessionCookie, err := r.Cookie(serverSessionCookie)
	if err != nil || sessionCookie.Value == "" {
		return false
	}
	got := strings.TrimSpace(r.Header.Get(csrfHeader))
	if got == "" {
		return false
	}
	want := s.session.csrfToken(sessionCookie.Value)
	if !hmac.Equal([]byte(got), []byte(want)) {
		return false
	}
	rawOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	if rawOrigin == "" {
		return false
	}
	origin, err := url.Parse(rawOrigin)
	if err != nil || origin.Host != r.Host {
		return false
	}
	wantScheme := "http"
	if s.requestIsHTTPS(r) {
		wantScheme = "https"
	}
	return origin.Scheme == wantScheme && origin.Path == "" && origin.RawQuery == "" && origin.Fragment == ""
}
