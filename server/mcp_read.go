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

type workerHostInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Host     string `json:"host" jsonschema:"worker IP"`
}

type jobSelectorInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Selector string `json:"selector" jsonschema:"job resource selector file name"`
}

type jobFileListInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job" jsonschema:"job name"`
	Prefix   string `json:"prefix,omitempty" jsonschema:"optional path prefix"`
}

type jobFileInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job" jsonschema:"job name"`
	Path     string `json:"path" jsonschema:"path relative to the job directory"`
}

type dashboardInput struct {
	BucketID string `json:"bucket_id" jsonschema:"6-character [0-9a-z] bucket id"`
	Job      string `json:"job" jsonschema:"job name"`
	Slug     string `json:"slug" jsonschema:"dashboard slug"`
}

type markerInput struct {
	BucketID   string `json:"bucket_id" jsonschema:"6-character [0-9a-z] source bucket id"`
	ConsumerID string `json:"consumer_id" jsonschema:"6-character [0-9a-z] consumer bucket id"`
}

type jobResourceListOutput struct {
	Files []string `json:"files" jsonschema:"job resource selector filenames"`
}

type dashboardListOutput struct {
	Dashboards []dashboardPluginEntry `json:"dashboards" jsonschema:"dashboard plugins"`
}

type dashboardOutput struct {
	Job       string `json:"job" jsonschema:"job name"`
	Slug      string `json:"slug" jsonschema:"dashboard slug"`
	Source    string `json:"source" jsonschema:"dashboard source, capped at 32KB"`
	Truncated bool   `json:"truncated" jsonschema:"true when source was truncated"`
}

type markerListOutput struct {
	Markers []sourcerevision.MarkerFile `json:"markers" jsonschema:"promotion markers on this source bucket"`
}

func (s *Server) mcpGetWorker(ctx context.Context, _ *mcp.CallToolRequest, in workerHostInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	host := strings.TrimSpace(in.Host)
	if host == "" {
		return nil, nil, fmt.Errorf("host is required")
	}
	worker, err := s.store.catWorkerByIP(in.BucketID, host)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(worker); err != nil {
		return nil, nil, err
	}
	return nil, worker, nil
}

func (s *Server) mcpBucketInfo(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	info, err := s.store.infoJSON(in.BucketID)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(info); err != nil {
		return nil, nil, err
	}
	return nil, info, nil
}

func (s *Server) mcpGetKiveSettings(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	conf, err := s.store.readKiveSettings(in.BucketID)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(conf); err != nil {
		return nil, nil, err
	}
	return nil, conf, nil
}

func (s *Server) mcpGetBucketSettings(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	settings, err := s.store.readBucketSettings(in.BucketID)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(settings); err != nil {
		return nil, nil, err
	}
	return nil, settings, nil
}

func (s *Server) mcpListJobResources(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, jobResourceListOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, jobResourceListOutput{}, err
	}
	names, err := s.store.listJobResourceFiles(in.BucketID)
	if err != nil {
		return nil, jobResourceListOutput{}, err
	}
	return nil, jobResourceListOutput{Files: append([]string{}, names...)}, nil
}

func (s *Server) mcpGetJobResources(ctx context.Context, _ *mcp.CallToolRequest, in jobSelectorInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	selector := strings.TrimSpace(in.Selector)
	if selector == "" {
		return nil, nil, fmt.Errorf("selector is required")
	}
	settings, err := s.store.readJobResources(in.BucketID, selector)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(settings); err != nil {
		return nil, nil, err
	}
	return nil, settings, nil
}

func (s *Server) mcpListDashboards(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, dashboardListOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, dashboardListOutput{}, err
	}
	entries, err := s.store.listDashboardPlugins(in.BucketID)
	if err != nil {
		return nil, dashboardListOutput{}, err
	}
	out := dashboardListOutput{Dashboards: append([]dashboardPluginEntry{}, entries...)}
	if err := mcpFits(out); err != nil {
		return nil, dashboardListOutput{}, err
	}
	return nil, out, nil
}

func (s *Server) mcpGetDashboard(ctx context.Context, _ *mcp.CallToolRequest, in dashboardInput) (*mcp.CallToolResult, dashboardOutput, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, dashboardOutput{}, err
	}
	src, err := s.store.getDashboardPluginSource(in.BucketID, in.Job, in.Slug)
	if err != nil {
		return nil, dashboardOutput{}, err
	}
	kept, truncated := mcpTruncate(src)
	return nil, dashboardOutput{Job: strings.TrimSpace(in.Job), Slug: strings.TrimSpace(in.Slug), Source: kept, Truncated: truncated}, nil
}

func (s *Server) mcpListJobFiles(ctx context.Context, _ *mcp.CallToolRequest, in jobFileListInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	files, err := s.store.listJobFiles(in.BucketID, strings.TrimSpace(in.Job), strings.TrimSpace(in.Prefix))
	if err != nil {
		return nil, nil, err
	}
	doc, err := mcpDocument("files", files)
	if err != nil {
		return nil, nil, err
	}
	return nil, doc, nil
}

func (s *Server) mcpGetJobFile(ctx context.Context, _ *mcp.CallToolRequest, in jobFileInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	file, err := s.store.readJobFile(in.BucketID, strings.TrimSpace(in.Job), strings.TrimSpace(in.Path))
	if err != nil {
		return nil, nil, err
	}
	if content, ok := file["content"].(string); ok {
		kept, truncated := mcpTruncate(content)
		file["content"] = kept
		if truncated {
			file["truncated"] = true
		}
	}
	return nil, file, nil
}

func (s *Server) mcpListSourceRevisions(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireScope(ctx, ScopeSource, in.BucketID); err != nil {
		return nil, nil, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	state, err := loadSourceRevisionState(s.store.path(in.BucketID))
	if err != nil {
		return nil, nil, err
	}
	view := sourceRevisionPublicView(state)
	if err := mcpFits(view); err != nil {
		return nil, nil, err
	}
	return nil, view, nil
}

func (s *Server) mcpListPromotionMarkers(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, markerListOutput, error) {
	if err := s.mcpRequirePromotionBucket(ctx, in.BucketID); err != nil {
		return nil, markerListOutput{}, err
	}
	consumerIDs, err := sourcerevision.ListMarkers(s.store.path(in.BucketID))
	if err != nil {
		return nil, markerListOutput{}, err
	}
	markers := make([]sourcerevision.MarkerFile, 0, len(consumerIDs))
	for _, id := range consumerIDs {
		file, err := sourcerevision.LoadMarker(s.store.path(in.BucketID), id)
		if err != nil {
			return nil, markerListOutput{}, err
		}
		markers = append(markers, file)
	}
	out := markerListOutput{Markers: markers}
	if err := mcpFits(out); err != nil {
		return nil, markerListOutput{}, err
	}
	return nil, out, nil
}

func (s *Server) mcpGetPromotionMarker(ctx context.Context, _ *mcp.CallToolRequest, in markerInput) (*mcp.CallToolResult, any, error) {
	consumerID := strings.TrimSpace(in.ConsumerID)
	if !data.IsPublicID(consumerID) {
		return nil, nil, fmt.Errorf("consumer_id must be a 6-character [0-9a-z] bucket id")
	}
	if err := s.mcpRequirePromotionBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	file, err := sourcerevision.LoadMarker(s.store.path(in.BucketID), consumerID)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(file); err != nil {
		return nil, nil, err
	}
	return nil, file, nil
}

func (s *Server) mcpGetPromotion(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireScope(ctx, ScopeSource, in.BucketID); err != nil {
		return nil, nil, err
	}
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	view, err := s.promotionView(in.BucketID)
	if err != nil {
		return nil, nil, err
	}
	if err := mcpFits(view); err != nil {
		return nil, nil, err
	}
	return nil, view, nil
}

func (s *Server) mcpGetDeploySchedule(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, deployScheduleStatus, error) {
	if err := s.mcpRequireBucket(ctx, in.BucketID); err != nil {
		return nil, deployScheduleStatus{}, err
	}
	status, err := s.deployScheduleStatus(in.BucketID, deployScheduleNow())
	if err != nil {
		return nil, deployScheduleStatus{}, err
	}
	if err := mcpFits(status); err != nil {
		return nil, deployScheduleStatus{}, err
	}
	return nil, status, nil
}

func (s *Server) mcpPrometheusStatus(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireObserveBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	return nil, s.prometheusStatus(ctx, in.BucketID), nil
}

func (s *Server) mcpClickHouseStatus(ctx context.Context, _ *mcp.CallToolRequest, in bucketIDInput) (*mcp.CallToolResult, any, error) {
	if err := s.mcpRequireObserveBucket(ctx, in.BucketID); err != nil {
		return nil, nil, err
	}
	return nil, s.clickhouseStatus(ctx, in.BucketID), nil
}

func (s *Server) mcpRequirePromotionBucket(ctx context.Context, bucketID string) error {
	if err := s.mcpRequireScope(ctx, ScopeSource, bucketID); err != nil {
		return err
	}
	if err := s.mcpRequireBucket(ctx, bucketID); err != nil {
		return err
	}
	if !s.store.promotionFeatureEnabled(bucketID) {
		return errPromotionFeatureDisabled
	}
	return nil
}

func (s *Server) mcpRequireObserveBucket(ctx context.Context, bucketID string) error {
	if err := s.mcpRequireBucket(ctx, bucketID); err != nil {
		return err
	}
	if !s.store.observeFeatureEnabled(bucketID) {
		return errObserveFeatureDisabled
	}
	return nil
}

func mcpTruncate(text string) (string, bool) {
	if len(text) <= mcpMaxLogBytes {
		return text, false
	}
	return text[:mcpMaxLogBytes], true
}
