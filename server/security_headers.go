// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"io/fs"
	"net/http"
	"sync"
)

const serveCSP = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' https://fonts.googleapis.com; " +
	"font-src 'self' https://fonts.gstatic.com; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'self'; " +
	"form-action 'self'"

const dashboardSandboxFrameCSP = "default-src 'none'; " +
	"script-src 'unsafe-inline' blob:; " +
	"style-src 'unsafe-inline'; " +
	"img-src data: blob:; " +
	"connect-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'none'"

func isDashboardSandboxFrame(path string) bool {
	return path == "/observe-dashboard-sandbox.html"
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if isDashboardSandboxFrame(r.URL.Path) {
			h.Set("Content-Security-Policy", dashboardSandboxFrameCSP)
		} else {
			h.Set("Content-Security-Policy", serveCSP)
			h.Set("X-Frame-Options", "DENY")
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if s.requestIsHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

var (
	publicUIAssetsOnce sync.Once
	publicUIAssets     map[string]struct{}
	// openUIAssets loads the embedded UI. Tests replace it; the embed itself does not fail.
	openUIAssets = UIAssets
)

// publicUIAssetSet returns the set of request paths ("/name") that correspond to
// real files in the embedded UI filesystem. Built once and reused.
func publicUIAssetSet() map[string]struct{} {
	publicUIAssetsOnce.Do(func() {
		publicUIAssets = map[string]struct{}{}
		sub, err := openUIAssets()
		if err != nil {
			return
		}
		_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return nil
			}
			publicUIAssets["/"+p] = struct{}{}
			return nil
		})
	})
	return publicUIAssets
}

// isPublicUIAsset allows the login shell and its static assets without a token.
// Only paths that map to a real embedded UI file are public, so no other route
// (present or future) can become unauthenticated merely by its extension.
func isPublicUIAsset(reqPath string) bool {
	if reqPath == "/" || reqPath == "/index.html" {
		return true
	}
	_, ok := publicUIAssetSet()[reqPath]
	return ok
}
