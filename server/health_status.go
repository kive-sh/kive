// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"math"
	"net/http"
	"strings"
	"time"

	"kive/data"
	"kive/store"
)

func (s *Server) handleHealthStatus(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")
	if !s.requireObserveFeature(w, bucketID) {
		return
	}
	loc := healthLocation(r)
	if ip := strings.TrimSpace(r.PathValue("ip")); ip != "" {
		s.handleWorkerHealthStatus(w, r, bucketID, ip)
		return
	}
	job := strings.TrimSpace(r.PathValue("job"))
	if job != "" {
		s.handleHealthStatusJob(w, r, bucketID, job)
		return
	}

	payload, err := s.buildHealthStatusSummary(bucketID, loc)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleHealthStatusJob(w http.ResponseWriter, r *http.Request, bucketID, job string) {
	payload, err := s.buildHealthStatusDetail(bucketID, job)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleWorkerHealthStatus(w http.ResponseWriter, r *http.Request, bucketID, workerIP string) {
	payload, err := buildWorkerHealthDetail(s, bucketID, workerIP)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleFleetWorkerHealthStatus(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")
	if !s.requireObserveFeature(w, bucketID) {
		return
	}
	payload, err := s.buildFleetWorkerHealthDetail(bucketID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) buildWorkerHealthStatusDetail(bucketID, workerIP string) (map[string]any, error) {
	out := map[string]any{
		"worker_ip": workerIP,
		"color":     data.HealthColorGray,
		"reason":    "never_checked",
		"status":    "unknown",
		"history":   []any{},
	}
	snaps := s.queryLatestWorkerHealth(bucketID)
	var snap data.WorkerHealthStatusRow
	ok := false
	for _, row := range snaps {
		if row.WorkerIP == workerIP {
			snap = row
			ok = true
			break
		}
	}
	if ok {
		out["status"] = snap.Status
		switch snap.Status {
		case data.HealthStatusHealthy:
			out["color"] = data.HealthColorGreen
		case data.HealthStatusUnhealthy:
			out["color"] = data.HealthColorRed
		}
		out["reason"] = "last_check"
		if snap.Detail != "" {
			out["detail"] = snap.Detail
		}
		if !snap.CheckedAt.IsZero() {
			out["checked_at"] = snap.CheckedAt.UTC().Format(time.RFC3339)
		}
		if snap.RunID != "" {
			out["run_id"] = snap.RunID
		}
	}
	history := s.queryWorkerHealthHistory(bucketID, workerIP, 20)
	items := make([]map[string]any, 0, len(history))
	for _, h := range history {
		color := data.HealthColorGray
		switch h.Status {
		case data.HealthStatusHealthy:
			color = data.HealthColorGreen
		case data.HealthStatusUnhealthy:
			color = data.HealthColorRed
		}
		item := map[string]any{
			"run_id":     h.RunID,
			"checked_at": h.CheckedAt.UTC().Format(time.RFC3339),
			"status":     h.Status,
			"color":      color,
		}
		if h.Detail != "" {
			item["detail"] = h.Detail
		}
		items = append(items, item)
	}
	out["history"] = items
	return out, nil
}

func (s *Server) buildFleetWorkerHealthDetail(bucketID string) (map[string]any, error) {
	out := map[string]any{
		"color":   data.HealthColorGray,
		"reason":  "never_checked",
		"hosts":   []any{},
		"history": []any{},
	}
	err := s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		catalogWorkers, err := catalogGetWorkers(tx, nil)
		if err != nil {
			return err
		}
		snaps := s.queryLatestWorkerHealth(bucketID)
		hosts, color, reason, unhealthy, err := workerHostSnapshotsFn(catalogWorkers, snaps)
		if err != nil {
			return err
		}
		out["hosts"] = hosts
		out["color"] = color
		out["reason"] = reason
		out["workers_total"] = len(catalogWorkers)
		out["workers_unhealthy"] = unhealthy

		history := s.queryWorkerHealthHistoryAll(bucketID, 40)
		out["history"] = workerHistoryItems(history)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func healthLocation(r *http.Request) *time.Location {
	name := strings.TrimSpace(r.URL.Query().Get("tz"))
	if name == "" || len(name) > 80 {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil || loc == nil {
		return time.UTC
	}
	return loc
}

// healthNow is the clock for status windows (overridden in tests).
var healthNow = func() time.Time { return time.Now().UTC() }

// These always return a nil error. Tests replace them to cover the callers.
var (
	healthUptimeSeriesFn    = buildHealthUptimeSeries
	fleetUptimeSeriesFn     = buildFleetWorkerUptimeSeries
	workerHostSnapshotsFn   = workerHostSnapshots
	listJobTargetsFn        = listJobTargets
	listHealthConfigJobs    = data.ListJobsWithHealthConfig
	catalogGetWorkers       = data.GetWorkers
	healthAllocID           = data.GetAllocationID
	healthActiveAllocs      = data.GetHealthCheckActiveAllocations
	buildWorkerHealthDetail = func(s *Server, bucketID, workerIP string) (map[string]any, error) {
		return s.buildWorkerHealthStatusDetail(bucketID, workerIP)
	}
	overallUptimeFn = func(s *Server, bucketID string, now time.Time, loc *time.Location) (map[string]any, error) {
		return s.buildOverallUptime(bucketID, now, loc)
	}
)

func workerHistoryItems(history []data.WorkerHealthHistoryRow) []map[string]any {
	items := make([]map[string]any, 0, len(history))
	for _, h := range history {
		color := data.HealthColorGray
		switch h.Status {
		case data.HealthStatusHealthy:
			color = data.HealthColorGreen
		case data.HealthStatusUnhealthy:
			color = data.HealthColorRed
		}
		item := map[string]any{
			"worker_ip":  h.WorkerIP,
			"run_id":     h.RunID,
			"checked_at": h.CheckedAt.UTC().Format(time.RFC3339),
			"status":     h.Status,
			"color":      color,
		}
		if h.Detail != "" {
			item["detail"] = h.Detail
		}
		items = append(items, item)
	}
	return items
}

func workerHostSnapshots(catalogWorkers []string, snaps []data.WorkerHealthStatusRow) (hosts []map[string]any, color, reason string, unhealthy int, err error) {
	color = data.HealthColorGray
	reason = "never_checked"
	if len(catalogWorkers) == 0 {
		return []map[string]any{}, color, reason, 0, nil
	}
	snapByIP := map[string]data.WorkerHealthStatusRow{}
	for _, snap := range snaps {
		snapByIP[snap.WorkerIP] = snap
	}
	hosts = make([]map[string]any, 0, len(catalogWorkers))
	checked := 0
	red := 0
	for _, ip := range catalogWorkers {
		hostColor := data.HealthColorGray
		host := map[string]any{
			"worker_ip": ip,
			"color":     hostColor,
			"status":    "unknown",
		}
		if snap, ok := snapByIP[ip]; ok {
			checked++
			host["status"] = snap.Status
			switch snap.Status {
			case data.HealthStatusHealthy:
				hostColor = data.HealthColorGreen
			case data.HealthStatusUnhealthy:
				hostColor = data.HealthColorRed
				red++
			}
			host["color"] = hostColor
			if snap.Detail != "" {
				host["detail"] = snap.Detail
			}
			if !snap.CheckedAt.IsZero() {
				host["last_checked_at"] = snap.CheckedAt.UTC().Format(time.RFC3339)
			}
			if snap.RunID != "" {
				host["run_id"] = snap.RunID
			}
		}
		hosts = append(hosts, host)
	}
	unhealthy = red
	if red > 0 {
		return hosts, data.HealthColorRed, "last_check", unhealthy, nil
	}
	if checked == 0 {
		return hosts, data.HealthColorGray, "never_checked", 0, nil
	}
	return hosts, data.HealthColorGreen, "last_check", 0, nil
}

func buildFleetWorkerSummary(now time.Time, loc *time.Location, catalogWorkers []string, snaps []data.WorkerHealthStatusRow, hourBuckets []data.WorkerHealthHourBucket) (map[string]any, []map[string]any, error) {
	if loc == nil {
		loc = time.UTC
	}
	hosts, color, reason, unhealthy, err := workerHostSnapshotsFn(catalogWorkers, snaps)
	if err != nil {
		return nil, nil, err
	}
	series, daysStart, hoursStart, err := fleetUptimeSeriesFn(hourBuckets, now, loc)
	if err != nil {
		return nil, nil, err
	}
	fleet := map[string]any{
		"color":             color,
		"reason":            reason,
		"workers_total":     len(catalogWorkers),
		"workers_unhealthy": unhealthy,
		"hosts":             hosts,
		"days":              series.days,
		"days_start":        daysStart.In(loc).Format(healthDayLayout),
		"hours":             series.hours,
		"hours_start":       hoursStart.UTC().Format(time.RFC3339),
		"uptime":            nullableUptime(series.uptime),
	}
	if len(series.dayDetails) > 0 {
		fleet["day_details"] = series.dayDetails
	}
	if len(series.hourDetails) > 0 {
		fleet["hour_details"] = series.hourDetails
	}
	return fleet, hosts, nil
}

func (s *Server) buildHealthStatusSummary(bucketID string, loc *time.Location) (map[string]any, error) {
	if loc == nil {
		loc = time.UTC
	}
	lastScheduled, nextPoll, interval := s.healthSchedulerState(bucketID)
	deployInfo := s.activeDeployInfo(bucketID)

	out := map[string]any{
		"poll_interval_seconds": interval,
		"poll_enabled":          interval > 0,
		"running":               false,
		"active_run_id":         "",
		"deploy_in_progress":    deployInfo.inProgress,
		"deploy_run_id":         deployInfo.runID,
		"deploy_jobs":           deployInfo.jobs,
		"summary": map[string]int{
			"green":  0,
			"yellow": 0,
			"red":    0,
			"gray":   0,
		},
		"jobs": []any{},
	}
	if !lastScheduled.IsZero() {
		out["last_scheduled_at"] = lastScheduled.UTC().Format(time.RFC3339)
	}
	if !nextPoll.IsZero() {
		out["next_poll_at"] = nextPoll.UTC().Format(time.RFC3339)
	}

	if run, ok := s.activeHealthRun(bucketID); ok {
		out["running"] = true
		out["active_run_id"] = run.ID
	}

	err := s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		jobs, err := listHealthConfigJobs(tx)
		if err != nil {
			return err
		}
		snapshots := s.queryLatestJobHealth(bucketID)
		byJob := map[string][]data.HealthStatusRow{}
		for _, snap := range snapshots {
			byJob[snap.Job] = append(byJob[snap.Job], snap)
		}

		now := healthNow()
		_, _, last30d := healthWindowStartsIn(now, loc)
		hourBuckets := s.queryJobHealthHourly(bucketID, last30d)
		series, err := healthUptimeSeriesFn(hourBuckets, now, loc, jobs)
		if err != nil {
			return err
		}
		overall, err := overallUptimeFn(s, bucketID, now, loc)
		if err != nil {
			return err
		}
		out["overall_uptime"] = overall
		out["days_start"] = series.daysStart.In(loc).Format(healthDayLayout)
		out["hours_start"] = series.hoursStart.UTC().Format(time.RFC3339)

		jobRows := make([]map[string]any, 0, len(jobs))
		summary := out["summary"].(map[string]int)
		for _, job := range jobs {
			targets, err := listJobTargetsFn(tx, job)
			if err != nil {
				return err
			}
			rollup := data.SummarizeJobHealth(targets, byJob[job])
			color := rollup.Color
			reason := rollup.Reason
			if deployInfo.inProgress && jobIsDeploying(job, deployInfo) {
				color = data.HealthColorGray
				reason = "deploying"
			}
			summary[color]++

			row := map[string]any{
				"job":                   job,
				"color":                 color,
				"reason":                reason,
				"allocations_total":     rollup.AllocationsTotal,
				"allocations_healthy":   rollup.AllocationsHealthy,
				"allocations_unhealthy": rollup.AllocationsUnhealthy,
			}
			if !rollup.LastCheckedAt.IsZero() {
				row["last_checked_at"] = rollup.LastCheckedAt.UTC().Format(time.RFC3339)
			}
			if rollup.RunID != "" {
				row["run_id"] = rollup.RunID
			}
			jobSeries := series.byJob[job]
			row["days"] = jobSeries.days
			row["days_start"] = series.daysStart.In(loc).Format(healthDayLayout)
			row["hours"] = jobSeries.hours
			row["hours_start"] = series.hoursStart.UTC().Format(time.RFC3339)
			if len(jobSeries.dayDetails) > 0 {
				row["day_details"] = jobSeries.dayDetails
			}
			if len(jobSeries.hourDetails) > 0 {
				row["hour_details"] = jobSeries.hourDetails
			}
			row["uptime"] = nullableUptime(jobSeries.uptime)
			jobRows = append(jobRows, row)
		}
		out["jobs"] = jobRows

		catalogWorkers, err := catalogGetWorkers(tx, nil)
		if err != nil {
			return err
		}
		if len(catalogWorkers) > 0 {
			workerSnaps := s.queryLatestWorkerHealth(bucketID)
			workerHours := s.queryWorkerHealthHourly(bucketID, last30d)
			fleet, hosts, err := buildFleetWorkerSummary(now, loc, catalogWorkers, workerSnaps, workerHours)
			if err != nil {
				return err
			}
			for _, host := range hosts {
				if color, _ := host["color"].(string); color != "" {
					summary[color]++
				}
			}
			out["workers"] = fleet
		}
		out["banner"] = healthBannerState(summary)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

const (
	healthStatusDays  = 30
	healthStatusHours = 24
	healthDayLayout   = "2006-01-02"
	healthHourLayout  = "2006-01-02T15"

	healthDayCodeGreen  = "g"
	healthDayCodeYellow = "y"
	healthDayCodeRed    = "r"
	healthDayCodeNone   = "."
)

// healthJobSeries is one job's fixed daily and hourly strips plus window totals.
type healthJobSeries struct {
	days        string
	dayDetails  map[string]map[string]int
	hours       string
	hourDetails map[string]map[string]int
	uptime      map[string]data.HealthUptimeCounts
}

// healthUptimeSeries is the shared 30-day and 24-hour window for every job strip.
type healthUptimeSeries struct {
	daysStart  time.Time
	hoursStart time.Time
	byJob      map[string]healthJobSeries
}

func healthWindowStarts(now time.Time) (today, last7d, last30d time.Time) {
	return healthWindowStartsIn(now, time.UTC)
}

func healthWindowStartsIn(now time.Time, loc *time.Location) (today, last7d, last30d time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	n := now.In(loc)
	today = time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	last7d = today.AddDate(0, 0, -(7 - 1))
	last30d = today.AddDate(0, 0, -(healthStatusDays - 1))
	return today, last7d, last30d
}

func hourKeyLocalDay(hour string, loc *time.Location) (string, bool) {
	if loc == nil {
		loc = time.UTC
	}
	t, err := time.ParseInLocation(healthHourLayout, hour, time.UTC)
	if err != nil {
		return "", false
	}
	return t.In(loc).Format(healthDayLayout), true
}

func addHourBucket(perHour map[string]data.HealthHourBucket, perDay map[string]data.HealthDayBucket, loc *time.Location, hour string, healthy, unhealthy int) {
	h := perHour[hour]
	h.Hour = hour
	h.Healthy += healthy
	h.Unhealthy += unhealthy
	perHour[hour] = h
	day, ok := hourKeyLocalDay(hour, loc)
	if !ok {
		return
	}
	d := perDay[day]
	d.Day = day
	d.Healthy += healthy
	d.Unhealthy += unhealthy
	perDay[day] = d
}

// buildHealthUptimeSeries encodes per-job daily (30) and hourly (24) uptime as
// fixed-width strings (oldest first). Failure slots keep sparse count maps.
// All jobs share one window so the strips line up, including jobs with no history.
func buildHealthUptimeSeries(hourBuckets []data.HealthHourBucket, now time.Time, loc *time.Location, jobs []string) (healthUptimeSeries, error) {
	today, _, last30d := healthWindowStartsIn(now, loc)

	byDay := map[string]map[string]data.HealthDayBucket{}
	byHour := map[string]map[string]data.HealthHourBucket{}
	for _, job := range jobs {
		byDay[job] = map[string]data.HealthDayBucket{}
		byHour[job] = map[string]data.HealthHourBucket{}
	}
	for _, b := range hourBuckets {
		if byHour[b.Job] == nil {
			byHour[b.Job] = map[string]data.HealthHourBucket{}
			byDay[b.Job] = map[string]data.HealthDayBucket{}
		}
		addHourBucket(byHour[b.Job], byDay[b.Job], loc, b.Hour, b.Healthy, b.Unhealthy)
	}

	set := healthUptimeSeries{
		daysStart:  last30d,
		hoursStart: today,
		byJob:      make(map[string]healthJobSeries, len(byDay)),
	}
	for job := range byDay {
		set.byJob[job] = encodeHealthSeries(last30d, today, loc, byDay[job], byHour[job])
	}
	return set, nil
}

func buildFleetWorkerUptimeSeries(hourBuckets []data.WorkerHealthHourBucket, now time.Time, loc *time.Location) (healthJobSeries, time.Time, time.Time, error) {
	today, _, last30d := healthWindowStartsIn(now, loc)

	perDay := map[string]data.HealthDayBucket{}
	perHour := map[string]data.HealthHourBucket{}
	for _, b := range hourBuckets {
		addHourBucket(perHour, perDay, loc, b.Hour, b.Healthy, b.Unhealthy)
	}
	return encodeHealthSeries(last30d, today, loc, perDay, perHour), last30d, today, nil
}

func encodeHealthSeries(
	last30d, today time.Time,
	loc *time.Location,
	perDay map[string]data.HealthDayBucket,
	perHour map[string]data.HealthHourBucket,
) healthJobSeries {
	if loc == nil {
		loc = time.UTC
	}
	today = today.In(loc)
	last30d = last30d.In(loc)
	if perDay == nil {
		perDay = map[string]data.HealthDayBucket{}
	}
	if perHour == nil {
		perHour = map[string]data.HealthHourBucket{}
	}
	series := healthJobSeries{
		dayDetails:  map[string]map[string]int{},
		hourDetails: map[string]map[string]int{},
		uptime: map[string]data.HealthUptimeCounts{
			"today":    {},
			"last_7d":  {},
			"last_30d": {},
		},
	}
	dayEncoded := make([]byte, 0, healthStatusDays)
	for i := 0; i < healthStatusDays; i++ {
		dayTime := last30d.AddDate(0, 0, i)
		day := dayTime.Format(healthDayLayout)
		b, ok := perDay[day]
		if !ok {
			dayEncoded = append(dayEncoded, healthDayCodeNone[0])
			continue
		}
		addUptime(series.uptime, "last_30d", b.Healthy, b.Unhealthy)
		if i >= healthStatusDays-7 {
			addUptime(series.uptime, "last_7d", b.Healthy, b.Unhealthy)
		}
		dayEncoded = append(dayEncoded, healthDayCode(b.Healthy, b.Unhealthy)[0])
		if b.Unhealthy > 0 {
			series.dayDetails[day] = map[string]int{"healthy": b.Healthy, "unhealthy": b.Unhealthy}
		}
	}
	series.days = string(dayEncoded)

	y, month, d := today.Date()
	hourEncoded := make([]byte, 0, healthStatusHours)
	for i := 0; i < healthStatusHours; i++ {
		hourTime := time.Date(y, month, d, i, 0, 0, 0, loc)
		hour := hourTime.UTC().Format(healthHourLayout)
		b, ok := perHour[hour]
		if !ok {
			hourEncoded = append(hourEncoded, healthDayCodeNone[0])
			continue
		}
		addUptime(series.uptime, "today", b.Healthy, b.Unhealthy)
		hourEncoded = append(hourEncoded, healthDayCode(b.Healthy, b.Unhealthy)[0])
		if b.Unhealthy > 0 {
			series.hourDetails[hour] = map[string]int{"healthy": b.Healthy, "unhealthy": b.Unhealthy}
		}
	}
	series.hours = string(hourEncoded)
	return series
}

func addUptime(windows map[string]data.HealthUptimeCounts, key string, healthy, unhealthy int) {
	counts := windows[key]
	counts.Healthy += healthy
	counts.Unhealthy += unhealthy
	windows[key] = counts
}

func healthDayCode(healthy, unhealthy int) string {
	switch data.RollupJobHealthColor(healthy+unhealthy, healthy, unhealthy) {
	case data.HealthColorGreen:
		return healthDayCodeGreen
	case data.HealthColorYellow:
		return healthDayCodeYellow
	case data.HealthColorRed:
		return healthDayCodeRed
	default:
		return healthDayCodeNone
	}
}

// buildOverallUptime totals uptime across all jobs and workers for the status
// page windows, matching the banner and Workers strip which both count workers.
func (s *Server) buildOverallUptime(bucketID string, now time.Time, loc *time.Location) (map[string]any, error) {
	today, last7d, last30d := healthWindowStartsIn(now, loc)
	windows := []struct {
		key  string
		from time.Time
	}{
		{"today", today},
		{"last_7d", last7d},
		{"last_30d", last30d},
	}
	out := make(map[string]any, len(windows))
	for _, w := range windows {
		jobCounts := s.queryJobHealthUptime(bucketID, w.from)
		workerCounts := s.queryWorkerHealthUptime(bucketID, w.from)
		out[w.key] = uptimeOrNil(jobCounts.Add(workerCounts))
	}
	return out, nil
}

func nullableUptime(windows map[string]data.HealthUptimeCounts) map[string]any {
	out := make(map[string]any, len(windows))
	for key, counts := range windows {
		out[key] = uptimeOrNil(counts)
	}
	return out
}

func uptimeOrNil(counts data.HealthUptimeCounts) any {
	if ratio, ok := counts.Ratio(); ok {
		return uptimePercent(ratio)
	}
	return nil
}

// uptimePercent converts a 0..1 ratio to a percentage rounded to three decimals,
// matching the precision shown on the status page.
func uptimePercent(ratio float64) float64 {
	return math.Round(ratio*100*1000) / 1000
}

// healthBannerState reduces per-job colors to one overall status page state.
func healthBannerState(summary map[string]int) string {
	switch {
	case summary[data.HealthColorRed] > 0:
		return "outage"
	case summary[data.HealthColorYellow] > 0:
		return "degraded"
	case summary[data.HealthColorGreen] > 0:
		return "operational"
	default:
		return "unknown"
	}
}

func (s *Server) buildHealthStatusDetail(bucketID, job string) (map[string]any, error) {
	deployInfo := s.activeDeployInfo(bucketID)
	out := map[string]any{
		"job":         job,
		"color":       data.HealthColorGray,
		"reason":      "never_checked",
		"allocations": []any{},
		"history":     []any{},
	}
	if deployInfo.inProgress && jobIsDeploying(job, deployInfo) {
		out["color"] = data.HealthColorGray
		out["reason"] = "deploying"
	}

	err := s.store.withLiveDB(bucketID, func(tx store.Tx) error {
		targets, err := listJobTargetsFn(tx, job)
		if err != nil {
			return err
		}
		snapshots := s.queryLatestJobHealthForJob(bucketID, job)
		if !deployInfo.inProgress || !jobIsDeploying(job, deployInfo) {
			rollup := data.SummarizeJobHealth(targets, snapshots)
			out["color"] = rollup.Color
			out["reason"] = rollup.Reason
		}

		byAlloc := map[string]data.HealthStatusRow{}
		for _, snap := range snapshots {
			if snap.AllocationID != "" {
				byAlloc[snap.AllocationID] = snap
			}
		}
		allocRows := make([]map[string]any, 0, len(targets))
		for _, target := range targets {
			row := map[string]any{
				"allocation_id": target.AllocationID,
				"worker_ip":     target.WorkerIP,
				"status":        "unknown",
				"color":         data.HealthColorGray,
			}
			if snap, ok := byAlloc[target.AllocationID]; ok {
				row["status"] = snap.Status
				row["liveness"] = snap.Liveness
				row["readiness"] = snap.Readiness
				if snap.Detail != "" {
					row["detail"] = snap.Detail
				}
				if !snap.CheckedAt.IsZero() {
					row["checked_at"] = snap.CheckedAt.UTC().Format(time.RFC3339)
				}
				switch snap.Status {
				case data.HealthStatusHealthy:
					row["color"] = data.HealthColorGreen
				case data.HealthStatusUnhealthy:
					row["color"] = data.HealthColorRed
				default:
					row["color"] = data.HealthColorGray
				}
			}
			allocRows = append(allocRows, row)
		}
		out["allocations"] = allocRows

		historyRows := s.queryJobHealthHistory(bucketID, job, 20)
		out["history"] = groupHealthHistoryRuns(historyRows, targets)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type deployStatusInfo struct {
	inProgress bool
	runID      string
	jobs       []string
	allJobs    bool
}

func (s *Server) activeDeployInfo(bucketID string) deployStatusInfo {
	run, ok := s.runs.activeRun(bucketID)
	if !ok || run.Op != WorkerOpDeploy {
		return deployStatusInfo{}
	}
	jobs := deployJobsFromRun(run)
	info := deployStatusInfo{
		inProgress: true,
		runID:      run.ID,
		jobs:       jobs,
		allJobs:    len(jobs) == 0,
	}
	return info
}

func (s *Server) activeHealthRun(bucketID string) (*runRecord, bool) {
	return s.runs.healthRun(bucketID)
}

func jobIsDeploying(job string, info deployStatusInfo) bool {
	if !info.inProgress {
		return false
	}
	if info.allJobs {
		return true
	}
	for _, j := range info.jobs {
		if j == job {
			return true
		}
	}
	return false
}

func listJobTargets(tx store.Tx, job string) ([]data.DeployedAllocationTarget, error) {
	workers, err := healthActiveAllocs(tx, job)
	if err != nil {
		return nil, err
	}
	out := make([]data.DeployedAllocationTarget, 0, len(workers))
	for _, workerIP := range workers {
		allocID, err := healthAllocID(tx, workerIP, job)
		if err != nil {
			return nil, err
		}
		out = append(out, data.DeployedAllocationTarget{
			Job:          job,
			AllocationID: allocID,
			WorkerIP:     workerIP,
		})
	}
	return out, nil
}

type healthHistoryRun struct {
	RunID     string
	CheckedAt time.Time
	Healthy   int
	Unhealthy int
	Scheduled bool
}

func groupHealthHistoryRuns(rows []data.HealthHistoryRow, targets []data.DeployedAllocationTarget) []map[string]any {
	byRun := map[string]*healthHistoryRun{}
	order := make([]string, 0)
	for _, row := range rows {
		entry, ok := byRun[row.RunID]
		if !ok {
			entry = &healthHistoryRun{RunID: row.RunID, CheckedAt: row.CheckedAt}
			byRun[row.RunID] = entry
			order = append(order, row.RunID)
		}
		if row.CheckedAt.After(entry.CheckedAt) {
			entry.CheckedAt = row.CheckedAt
		}
		switch row.Status {
		case data.HealthStatusHealthy:
			entry.Healthy++
		case data.HealthStatusUnhealthy:
			entry.Unhealthy++
		}
	}
	out := make([]map[string]any, 0, len(order))
	for _, runID := range order {
		entry := byRun[runID]
		total := len(targets)
		if total == 0 {
			total = entry.Healthy + entry.Unhealthy
		}
		color := data.RollupJobHealthColor(total, entry.Healthy, entry.Unhealthy)
		out = append(out, map[string]any{
			"run_id":                runID,
			"checked_at":            entry.CheckedAt.UTC().Format(time.RFC3339),
			"color":                 color,
			"allocations_healthy":   entry.Healthy,
			"allocations_unhealthy": entry.Unhealthy,
		})
	}
	return out
}

func (s *Server) healthHistoryQueryCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), observeQueryTimeout)
}

func (s *Server) queryLatestJobHealth(bucketID string) []data.HealthStatusRow {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.latestJobs(ctx, bucketID)
	if err != nil {
		logHealthHistoryErr(bucketID, "latest jobs", err)
		return nil
	}
	return rows
}

func (s *Server) queryLatestJobHealthForJob(bucketID, job string) []data.HealthStatusRow {
	rows := s.queryLatestJobHealth(bucketID)
	out := make([]data.HealthStatusRow, 0, len(rows))
	for _, row := range rows {
		if row.Job == job {
			out = append(out, row)
		}
	}
	return out
}

func (s *Server) queryLatestWorkerHealth(bucketID string) []data.WorkerHealthStatusRow {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.latestWorkers(ctx, bucketID)
	if err != nil {
		logHealthHistoryErr(bucketID, "latest workers", err)
		return nil
	}
	return rows
}

func (s *Server) queryJobHealthHourly(bucketID string, since time.Time) []data.HealthHourBucket {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.jobHourly(ctx, bucketID, since)
	if err != nil {
		logHealthHistoryErr(bucketID, "job hourly", err)
		return nil
	}
	return rows
}

func (s *Server) queryWorkerHealthHourly(bucketID string, since time.Time) []data.WorkerHealthHourBucket {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.workerHourly(ctx, bucketID, since)
	if err != nil {
		logHealthHistoryErr(bucketID, "worker hourly", err)
		return nil
	}
	return rows
}

func (s *Server) queryJobHealthHistory(bucketID, job string, limit int) []data.HealthHistoryRow {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.jobHistory(ctx, bucketID, job, limit)
	if err != nil {
		logHealthHistoryErr(bucketID, "job history", err)
		return nil
	}
	return rows
}

func (s *Server) queryWorkerHealthHistory(bucketID, workerIP string, limit int) []data.WorkerHealthHistoryRow {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.workerHistory(ctx, bucketID, workerIP, limit)
	if err != nil {
		logHealthHistoryErr(bucketID, "worker history", err)
		return nil
	}
	return rows
}

func (s *Server) queryWorkerHealthHistoryAll(bucketID string, limit int) []data.WorkerHealthHistoryRow {
	if s == nil || s.healthHistory == nil {
		return nil
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	rows, err := s.healthHistory.workerHistoryAll(ctx, bucketID, limit)
	if err != nil {
		logHealthHistoryErr(bucketID, "worker history all", err)
		return nil
	}
	return rows
}

func (s *Server) queryJobHealthUptime(bucketID string, since time.Time) data.HealthUptimeCounts {
	if s == nil || s.healthHistory == nil {
		return data.HealthUptimeCounts{}
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	counts, err := s.healthHistory.jobUptimeSince(ctx, bucketID, since)
	if err != nil {
		logHealthHistoryErr(bucketID, "job uptime", err)
		return data.HealthUptimeCounts{}
	}
	return counts
}

func (s *Server) queryWorkerHealthUptime(bucketID string, since time.Time) data.HealthUptimeCounts {
	if s == nil || s.healthHistory == nil {
		return data.HealthUptimeCounts{}
	}
	ctx, cancel := s.healthHistoryQueryCtx()
	defer cancel()
	counts, err := s.healthHistory.workerUptimeSince(ctx, bucketID, since)
	if err != nil {
		logHealthHistoryErr(bucketID, "worker uptime", err)
		return data.HealthUptimeCounts{}
	}
	return counts
}
