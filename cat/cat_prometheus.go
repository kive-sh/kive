// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/promconfig"
	"kive/store"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

var (
	resolvePrometheusCatRoot      = bucket.ResolveRoot
	readWorkspacePrometheusFileFn = promconfig.ReadWorkspacePrometheusFile
	renderScrapeConfigsYAMLFn     = promconfig.RenderScrapeConfigsYAML
)

func initPrometheusCat() error {
	return resolvePrometheusCatRoot()
}

func Prometheus(jobsCSV string) error {
	if err := initPrometheusCat(); err != nil {
		return err
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)
	if err := validatePrometheusJobFilter(tx, jobsFilter); err != nil {
		return err
	}

	dbSummaries, err := catListPrometheusJobSummaries(tx, jobsFilter)
	if err != nil {
		return err
	}
	wsSummaries, err := catListWorkspacePromSummaries(jobsFilter)
	if err != nil {
		return err
	}
	summaries := promconfig.MergePrometheusSummaries(dbSummaries, wsSummaries)
	if len(summaries) == 0 {
		return bucket.NotFoundError("prometheus")
	}

	t := utils.GetTable(table.Row{"job", "scrape", "alerts", "runbooks", "dashboards"})
	for _, summary := range summaries {
		t.AppendRows([]table.Row{{
			summary.Job,
			boolMark(summary.Scrape),
			strconv.Itoa(summary.Alerts),
			strconv.Itoa(summary.Runbooks),
			strconv.Itoa(summary.Dashboards),
		}})
	}
	t.Render()

	return commitCatTx(tx)
}

func PrometheusGet(job, relPath string) error {
	if err := initPrometheusCat(); err != nil {
		return err
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	relPath = promconfig.NormalizePrometheusRelPath(relPath)

	content, wsErr := readWorkspacePrometheusFileFn(job, relPath)
	if wsErr == nil {
		return writePrometheusContent(content)
	}
	if !isNotFound(wsErr) {
		return wsErr
	}

	db, err := openCatDatabase(true)
	if err != nil {
		return wsErr
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := validatePrometheusJobFilter(tx, []string{job}); err != nil {
		return err
	}

	content, err = catGetPrometheusFileContent(tx, job, relPath)
	if err != nil {
		return wsErr
	}

	return writePrometheusContent(content)
}

func PrometheusScrape(jobsCSV string) error {
	if err := initPrometheusCat(); err != nil {
		return err
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}

	db, err := openCatDatabase(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)
	if err := validatePrometheusJobFilter(tx, jobsFilter); err != nil {
		return err
	}

	if err := catInitKV(tx); err != nil {
		return err
	}

	yamlFragment, err := renderScrapeConfigsYAMLFn(tx, jobsFilter)
	if err != nil {
		return err
	}
	if strings.TrimSpace(yamlFragment) == "" {
		return fmt.Errorf("%w: no expanded scrape configs (run kive build first)", bucket.ErrNotFound)
	}

	_, err = os.Stdout.WriteString(strings.TrimPrefix(yamlFragment, "\n"))
	return err
}

func writePrometheusContent(content string) error {
	_, err := os.Stdout.WriteString(content)
	if !strings.HasSuffix(content, "\n") {
		_, _ = os.Stdout.WriteString("\n")
	}
	return err
}

func validatePrometheusJobFilter(tx store.Tx, jobsFilter []string) error {
	if len(jobsFilter) == 0 {
		return nil
	}
	known, err := knownJobNames(tx)
	if err != nil {
		return err
	}
	matched := utils.Intersection(known, jobsFilter)
	for _, job := range jobsFilter {
		if promconfig.JobHasWorkspacePrometheus(job) {
			matched = utils.Unique(append(matched, job))
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("invalid input, jobs %v", jobsFilter)
	}
	return nil
}

func knownJobNames(tx store.Tx) ([]string, error) {
	dbJobs, err := catGetJobs(tx)
	if err != nil {
		return nil, err
	}
	wsJobs, err := catListWorkspaceJobNames()
	if err != nil {
		return nil, err
	}
	return utils.Unique(append(dbJobs, wsJobs...)), nil
}

func isNotFound(err error) bool {
	return errors.Is(err, bucket.ErrNotFound)
}

func boolMark(v bool) string {
	if v {
		return "yes"
	}
	return "-"
}
