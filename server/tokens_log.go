// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"log"
	"strings"
)

func accessTokenLogBy(by string) string {
	by = strings.TrimSpace(by)
	if by == "" {
		return "unknown"
	}
	return by
}

func logAccessToken(event, by string, meta accessTokenLogMeta, scopes []string) {
	by = accessTokenLogBy(by)
	switch event {
	case "created":
		if meta.ExpiresAt != "" {
			log.Printf("access tokens: created id=%s name=%q scopes=%v expires_at=%s by=%q",
				meta.ID, meta.Name, scopes, meta.ExpiresAt, by)
			return
		}
		log.Printf("access tokens: created id=%s name=%q scopes=%v by=%q",
			meta.ID, meta.Name, scopes, by)
	case "revoked":
		log.Printf("access tokens: revoked id=%s name=%q by=%q", meta.ID, meta.Name, by)
	case "expired_purged":
		if meta.ExpiresAt != "" {
			log.Printf("access tokens: expired_purged id=%s name=%q expires_at=%s by=%q",
				meta.ID, meta.Name, meta.ExpiresAt, by)
			return
		}
		log.Printf("access tokens: expired_purged id=%s name=%q by=%q", meta.ID, meta.Name, by)
	default:
		log.Printf("access tokens: %s id=%s name=%q by=%q", event, meta.ID, meta.Name, by)
	}
}