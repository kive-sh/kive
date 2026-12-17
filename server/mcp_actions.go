// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"kive/data"
	"kive/sourcerevision"
)

type jobControlInput struct {
	BucketID    string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job         string `json:"job" jsonschema:"job name"`
	Allocation  string `json:"allocation,omitempty" jsonschema:"one allocation id or worker IP; omit to act on every allocation of the job"`
	Allocations string `json:"allocations,omitempty" jsonschema:"comma-separated worker IPs; omit when allocation is set"`
	Forget      bool   `json:"forget,omitempty" jsonschema:"stop only: forget the allocations"`
	Confirm     bool   `json:"confirm" jsonschema:"must be true to change the job"`
}

type gcInput struct {
	BucketID   string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	RetainDays *int   `json:"retain_days,omitempty" jsonschema:"optional KV retention in days; omit to use the bucket setting"`
	Force      bool   `json:"force,omitempty" jsonschema:"remove worker job trees for removed allocations still applied"`
	Confirm    bool   `json:"confirm" jsonschema:"must be true to start garbage collection"`
}

type sourceRollbackInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Revision string `json:"revision,omitempty" jsonschema:"retained push hash; omit to roll back to the last successful revision"`
	Confirm  bool   `json:"confirm" jsonschema:"must be true to roll back source"`
}

type deleteMarkerInput struct {
	BucketID   string `json:"bucket_id" jsonschema:"6-character [0-9a-z] source bucket id"`
	ConsumerID string `json:"consumer_id" jsonschema:"6-character [0-9a-z] consumer bucket id"`
	Confirm    bool   `json:"confirm" jsonschema:"must be true to delete the marker"`
}

type markerDeleted struct {
	Deleted    bool   `json:"deleted" jsonschema:"true when the marker delete finished"`
	ConsumerID string `json:"consumer_id" jsonschema:"consumer bucket id"`
}

func (s *Server) mcpJobStart(ctx context.Context, _ *mcp.CallToolRequest, in jobControlInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := requireJobConfirm(in.Confirm, "start"); err != nil {
		return nil, runAccepted{}, err
	}
	if in.Forget {
		return nil, runAccepted{}, fmt.Errorf("forget is only valid with stop")
	}
	return s.mcpStartJobAction(ctx, "job_start", in.BucketID, in.Job, in.Allocation, in.Allocations, "start", false)
}

func (s *Server) mcpJobStop(ctx context.Context, _ *mcp.CallToolRequest, in jobControlInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := requireJobConfirm(in.Confirm, "stop"); err != nil {
		return nil, runAccepted{}, err
	}
	return s.mcpStartJobAction(ctx, "job_stop", in.BucketID, in.Job, in.Allocation, in.Allocations, "stop", in.Forget)
}

func (s *Server) mcpJobRestart(ctx context.Context, _ *mcp.CallToolRequest, in jobControlInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := requireJobConfirm(in.Confirm, "restart"); err != nil {
		return nil, runAccepted{}, err
	}
	if in.Forget {
		return nil, runAccepted{}, fmt.Errorf("forget is only valid with stop")
	}
	return s.mcpStartJobAction(ctx, "job_restart", in.BucketID, in.Job, in.Allocation, in.Allocations, "restart", false)
}

func (s *Server) mcpGC(ctx context.Context, _ *mcp.CallToolRequest, in gcInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "gc", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to start garbage collection")
	}
	days, pins, err := s.prepareGC(in.BucketID, in.RetainDays)
	if err != nil {
		return nil, runAccepted{}, err
	}
	run, err := s.runs.runGC(ctx, in.BucketID, days, pins, in.Force)
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpSourceRollback(ctx context.Context, _ *mcp.CallToolRequest, in sourceRollbackInput) (*mcp.CallToolResult, runAccepted, error) {
	if err := s.mcpRequireTool(ctx, "source_rollback", in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, runAccepted{}, err
	}
	if !in.Confirm {
		return nil, runAccepted{}, fmt.Errorf("confirm must be true to roll back source")
	}
	run, err := s.startSourceRollback(ctx, in.BucketID, strings.TrimSpace(in.Revision))
	if err != nil {
		return nil, runAccepted{}, err
	}
	return nil, acceptedRun(run), nil
}

func (s *Server) mcpDeletePromotionMarker(ctx context.Context, _ *mcp.CallToolRequest, in deleteMarkerInput) (*mcp.CallToolResult, markerDeleted, error) {
	consumerID := strings.TrimSpace(in.ConsumerID)
	if !data.IsPublicID(consumerID) {
		return nil, markerDeleted{}, fmt.Errorf("consumer_id must be a 6-character [0-9a-z] bucket id")
	}
	if err := s.mcpRequireTool(ctx, "delete_promotion_marker", in.BucketID); err != nil {
		return nil, markerDeleted{}, err
	}
	if err := s.mcpRequirePromotionBucket(ctx, in.BucketID); err != nil {
		return nil, markerDeleted{}, err
	}
	if !in.Confirm {
		return nil, markerDeleted{}, fmt.Errorf("confirm must be true to delete a promotion marker")
	}
	if err := sourcerevision.DeleteMarker(s.store.path(in.BucketID), consumerID); err != nil {
		return nil, markerDeleted{}, err
	}
	return nil, markerDeleted{Deleted: true, ConsumerID: consumerID}, nil
}

func requireJobConfirm(confirm bool, action string) error {
	if confirm {
		return nil
	}
	return fmt.Errorf("confirm must be true to %s a job", action)
}
