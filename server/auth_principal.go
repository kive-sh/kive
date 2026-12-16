// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"crypto/subtle"
	"net/http"
)

func bootstrapPrincipal() Principal {
	return Principal{Bootstrap: true, Scopes: []Scope{ScopeAdmin}}
}

func (s *Server) principalFromBearer(secret string) (Principal, bool) {
	secret = secretTrim(secret)
	if secret == "" {
		return Principal{}, false
	}
	want := s.opts.Token
	if want != "" && secretLenEq(secret, want) && secretEq(secret, want) {
		return bootstrapPrincipal(), true
	}
	if s.accessTokens == nil {
		return Principal{}, false
	}
	rec, ok := s.accessTokens.lookupBySecret(secret)
	if !ok {
		return Principal{}, false
	}
	return principalFromAccessRecord(rec), true
}

func secretTrim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t') {
		s = s[:len(s)-1]
	}
	return s
}

func secretLenEq(a, b string) bool {
	return len(a) == len(b)
}

func secretEq(got, want string) bool {
	if len(got) != len(want) {
		subtle.ConstantTimeCompare([]byte(want), []byte(want))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *Server) principalFromSession(r *http.Request) (Principal, bool) {
	if s.session == nil {
		return Principal{}, false
	}
	tokenID, ok := s.session.parseSessionCookie(r)
	if !ok {
		return Principal{}, false
	}
	if tokenID == "" {
		return bootstrapPrincipal(), true
	}
	if s.accessTokens == nil {
		return Principal{}, false
	}
	rec, ok := s.accessTokens.lookupByID(tokenID)
	if !ok {
		return Principal{}, false
	}
	return principalFromAccessRecord(rec), true
}

func (s *Server) resolveBearerPrincipal(r *http.Request) (Principal, bool) {
	return s.principalFromBearer(requestBearerToken(r))
}

func (s *Server) authenticateRequest(r *http.Request) (authKind, Principal) {
	if p, ok := s.resolveBearerPrincipal(r); ok {
		return authBearer, p
	}
	if p, ok := s.principalFromSession(r); ok {
		return authSession, p
	}
	return authNone, Principal{}
}