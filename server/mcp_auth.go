// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"fmt"
)

func (s *Server) mcpRequireScope(ctx context.Context, need Scope, bucketID string) error {
	p, ok := principalFromContext(ctx)
	if !ok {
		return fmt.Errorf("unauthorized")
	}
	if bucketID != "" {
		if err := validateBucketID(bucketID); err != nil {
			return err
		}
		if !p.AllowsBucket(bucketID) {
			return fmt.Errorf("forbidden")
		}
	}
	if !p.Satisfies(need) {
		return fmt.Errorf("forbidden")
	}
	return nil
}

func (s *Server) mcpRequireTool(ctx context.Context, tool, bucketID string) error {
	return s.mcpRequireScope(ctx, mcpToolScope(tool), bucketID)
}

func mcpToolScope(name string) Scope {
	switch name {
	case "promote", "source_rollback", "delete_promotion_marker",
		"list_source_revisions", "list_promotion_markers", "get_promotion_marker", "get_promotion":
		return ScopeSource
	case "build", "deploy", "health_check", "cancel_run", "run_command", "hooks",
		"worker_facts", "worker_uptime", "worker_sysstat",
		"job_status", "job_start", "job_stop", "job_restart", "gc":
		return ScopeOperate
	default:
		return ScopeRead
	}
}