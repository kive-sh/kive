// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	authFailLimit  = 20
	authFailWindow = time.Minute
)

type failureRateLimiter struct {
	mu          sync.Mutex
	hits        map[string][]time.Time
	globalHits  []time.Time
	perKeyLimit int
	globalLimit int
	window      time.Duration
	now         func() time.Time
}

func newFailureRateLimiter(perKeyLimit, globalLimit int, window time.Duration) *failureRateLimiter {
	return &failureRateLimiter{
		hits:        make(map[string][]time.Time),
		perKeyLimit: perKeyLimit,
		globalLimit: globalLimit,
		window:      window,
		now:         time.Now,
	}
}

func newBearerRateLimiter() *failureRateLimiter {
	return newFailureRateLimiter(authFailLimit, 0, authFailWindow)
}

func (l *failureRateLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(l.now())
	return l.blockedLocked(key)
}

// recordFailure records one admitted failure and reports whether the attempt
// must be throttled. The decision and record are atomic for concurrent callers.
func (l *failureRateLimiter) recordFailure(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.pruneLocked(now)
	if l.blockedLocked(key) {
		return true
	}
	l.hits[key] = append(l.hits[key], now)
	if l.globalLimit > 0 {
		l.globalHits = append(l.globalHits, now)
	}
	return false
}

func (l *failureRateLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, key)
}

func (l *failureRateLimiter) blockedLocked(key string) bool {
	if len(l.hits[key]) >= l.perKeyLimit {
		return true
	}
	return l.globalLimit > 0 && len(l.globalHits) >= l.globalLimit
}

func (l *failureRateLimiter) pruneLocked(now time.Time) {
	cutoff := now.Add(-l.window)
	for key, hits := range l.hits {
		kept := hits[:0]
		for _, hit := range hits {
			if hit.After(cutoff) {
				kept = append(kept, hit)
			}
		}
		if len(kept) == 0 {
			delete(l.hits, key)
		} else {
			l.hits[key] = kept
		}
	}
	if l.globalLimit > 0 {
		kept := l.globalHits[:0]
		for _, hit := range l.globalHits {
			if hit.After(cutoff) {
				kept = append(kept, hit)
			}
		}
		l.globalHits = kept
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// clientIP resolves the remote client address, honoring the rightmost
// X-Forwarded-For entry only when the server is explicitly configured behind a
// trusted proxy. Without TrustedProxy, forwarded headers are ignored so clients
// cannot spoof their address to evade rate limiting.
func (s *Server) clientIP(r *http.Request) string {
	if s.opts.TrustedProxy {
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			parts := strings.Split(xff, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
				return last
			}
		}
	}
	return clientIP(r)
}

// requestIsHTTPS reports whether the client-facing connection uses HTTPS. A
// direct TLS connection (or a TLS-configured server, which only serves HTTPS)
// always counts; X-Forwarded-Proto is consulted only when the server is
// configured behind a trusted proxy.
func (s *Server) requestIsHTTPS(r *http.Request) bool {
	if r.TLS != nil || s.opts.TLSCert != "" {
		return true
	}
	if s.opts.TrustedProxy {
		proto := r.Header.Get("X-Forwarded-Proto")
		if idx := strings.IndexByte(proto, ','); idx >= 0 {
			proto = proto[:idx]
		}
		return strings.EqualFold(strings.TrimSpace(proto), "https")
	}
	return false
}

// isLoopbackListenAddr reports whether addr only accepts loopback connections.
// Bare ":port", "0.0.0.0:port", and "[::]:port" are non-loopback.
func isLoopbackListenAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		// Try treating as host without port (unlikely for serve).
		host = addr
	}
	host = strings.TrimSpace(host)
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
