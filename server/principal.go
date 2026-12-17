// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"net/http"
)

// API scopes (stored on access tokens). Higher scopes include lower ones.
type Scope string

const (
	ScopeRead    Scope = "read"
	ScopeOperate Scope = "operate"
	ScopeSource  Scope = "source"
	ScopeAdmin   Scope = "admin"
)

// Principal is the authenticated caller attached to each API request.
type Principal struct {
	Bootstrap bool     // bootstrap --token / KIVE_SERVE_TOKEN
	TokenID   string   // access-tokens.json id when not bootstrap
	TokenName string   // operator label from access-tokens.json when not bootstrap
	Scopes    []Scope  // effective scopes (bootstrap is treated as admin)
	Buckets   []string // allowlist; nil or empty means all buckets
}

type principalCtxKey struct{}

type runActorCtxKey struct{}

// withRunActor sets an explicit run initiator when request auth is absent (e.g. scheduler).
func withRunActor(ctx context.Context, actor string) context.Context {
	actor = trimTokenName(actor)
	if actor == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runActorCtxKey{}, actor)
}

// runActorFromContext returns the operator label for run initiated_by (omit when empty).
func runActorFromContext(ctx context.Context) string {
	if ctx != nil {
		if actor, ok := ctx.Value(runActorCtxKey{}).(string); ok {
			if actor = trimTokenName(actor); actor != "" {
				return actor
			}
		}
	}
	p, ok := principalFromContext(ctx)
	if !ok {
		return ""
	}
	if p.Bootstrap {
		return "bootstrap"
	}
	return trimTokenName(p.TokenName)
}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalCtxKey{}, p)
}

func principalFromContext(ctx context.Context) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalCtxKey{}).(Principal)
	return p, ok
}

func (p Principal) sessionTokenID() string {
	if p.Bootstrap {
		return ""
	}
	return p.TokenID
}

func scopeRank(s Scope) int {
	switch s {
	case ScopeRead:
		return 1
	case ScopeOperate:
		return 2
	case ScopeSource:
		return 3
	case ScopeAdmin:
		return 4
	default:
		return 0
	}
}

func (p Principal) maxScopeRank() int {
	if p.Bootstrap {
		return scopeRank(ScopeAdmin)
	}
	max := 0
	for _, s := range p.Scopes {
		if r := scopeRank(s); r > max {
			max = r
		}
	}
	return max
}

func (p Principal) Satisfies(need Scope) bool {
	return p.maxScopeRank() >= scopeRank(need)
}

func (p Principal) AllowsBucket(id string) bool {
	if p.Bootstrap || len(p.Buckets) == 0 {
		return true
	}
	for _, b := range p.Buckets {
		if b == id {
			return true
		}
	}
	return false
}

func minScopeForRoute(class routeClass) Scope {
	switch class {
	case routeReadOnly:
		return ScopeRead
	case routeRuntimeAction:
		return ScopeOperate
	case routeSource:
		return ScopeSource
	case routeServerState:
		return ScopeAdmin
	default:
		return ScopeAdmin
	}
}

func authorizePrincipal(p Principal, class routeClass, bucketID string) bool {
	if !p.Satisfies(minScopeForRoute(class)) {
		return false
	}
	if bucketID != "" && !p.AllowsBucket(bucketID) {
		return false
	}
	return true
}

func bucketIDFromRequest(r *http.Request) string {
	if id := r.PathValue("bucketId"); id != "" {
		return id
	}
	id, ok := bucketIDFromAPIPath(r.URL.Path)
	if !ok {
		return ""
	}
	return id
}

func testAdminContext(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return withPrincipal(ctx, bootstrapPrincipal())
}

func principalScopesForJSON(p Principal) []string {
	if p.Bootstrap {
		return []string{string(ScopeAdmin)}
	}
	out := make([]string, 0, len(p.Scopes))
	for _, s := range p.Scopes {
		out = append(out, string(s))
	}
	return out
}

func parseScopeList(raw []string) ([]Scope, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	out := make([]Scope, 0, len(raw))
	seen := map[Scope]struct{}{}
	for _, s := range raw {
		sc := Scope(s)
		switch sc {
		case ScopeRead, ScopeOperate, ScopeSource, ScopeAdmin:
			if _, ok := seen[sc]; !ok {
				seen[sc] = struct{}{}
				out = append(out, sc)
			}
		default:
			return nil, false
		}
	}
	return out, true
}