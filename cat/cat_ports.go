// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store/sqlite"
	"kive/utils"
	"kive/workspace"

	"github.com/jedib0t/go-pretty/v6/table"
)

var (
	queryJobPortsByJob = func(tx *sqlite.Tx, sqlQuery string, args ...any) (*sql.Rows, error) {
		return tx.Query(sqlQuery, args...)
	}
	scanJobPortByJobRow = func(rows *sql.Rows, job, name *string, port *int, protocol, exposure *string) error {
		return rows.Scan(job, name, port, protocol, exposure)
	}
	queryListenerPorts = func(tx *sqlite.Tx, jobID string) (*sql.Rows, error) {
		return tx.Query(`SELECT name, port, protocol, exposure FROM job_ports WHERE job_id = ? ORDER BY name`, jobID)
	}
	scanListenerPortRow = func(rows *sql.Rows, name *string, port *int, protocol, exposure *string) error {
		return rows.Scan(name, port, protocol, exposure)
	}
	jobPortsRowsErr      = data.RowsErr
	listenerPortsRowsErr = data.RowsErr
)

func Ports(jobsCSV, workersCSV string, listeners bool) error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	if listeners {
		return portsListeners(jobsCSV, workersCSV)
	}
	return portsByJob(jobsCSV)
}

func sqlInPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimRight(strings.Repeat("?,", n), ",")
}

func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func portsByJob(jobsCSV string) error {
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)

	if len(jobsFilter) > 0 {
		allJobs, err := catGetJobs(tx)
		if err != nil {
			return err
		}
		if len(utils.Intersection(allJobs, jobsFilter)) == 0 {
			return fmt.Errorf("invalid input, jobs %v", jobsFilter)
		}
	}

	count := 0
	row := tx.QueryRow("SELECT count(*) FROM job_ports")
	err = row.Scan(&count)
	if errors.Is(err, sql.ErrNoRows) || count == 0 {
		return bucket.NotFoundError("ports")
	}

	sqlQuery := `SELECT p.natural_key as job, jp.name, jp.port, jp.protocol, jp.exposure
		FROM job_ports jp
		JOIN public_id p ON p.kind = ? AND p.public_id = jp.job_id`
	args := []any{data.PublicIDKindJob}
	if len(jobsFilter) > 0 {
		sqlQuery += " WHERE p.natural_key IN (" + sqlInPlaceholders(len(jobsFilter)) + ")"
		args = append(args, stringsToAny(jobsFilter)...)
	}

	rows, err := queryJobPortsByJob(tx, sqlQuery, args...)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = rows.Close()
	}()

	t := utils.GetTable(table.Row{"job", "name", "port", "protocol", "exposure"})

	for rows.Next() {
		var job string
		var name string
		var port int
		var protocol string
		var exposure string

		err = scanJobPortByJobRow(rows, &job, &name, &port, &protocol, &exposure)
		if err != nil {
			return bucket.DatabaseError(err)
		}
		if protocol == "" {
			protocol = workspace.DefaultPortProtocol
		}
		if exposure == "" {
			exposure = workspace.DefaultPortExposure
		}

		t.AppendRows([]table.Row{{job, name, port, protocol, exposure}})
	}
	if err := jobPortsRowsErr(rows); err != nil {
		return err
	}

	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	return nil
}

func portsListeners(jobsCSV, workersCSV string) error {
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)
	workersFilter := parseCSVFilter(workersCSV)
	if err := validateDeploymentFilters(tx, jobsFilter, workersFilter); err != nil {
		return err
	}

	allocs, err := catListAllocations(tx)
	if err != nil {
		return err
	}

	jobFilter := make(map[string]struct{}, len(jobsFilter))
	for _, job := range jobsFilter {
		jobFilter[job] = struct{}{}
	}
	workerFilter := make(map[string]struct{}, len(workersFilter))
	for _, host := range workersFilter {
		workerFilter[host] = struct{}{}
	}

	t := utils.GetTable(table.Row{"allocation_id", "worker_ip", "job", "name", "port", "protocol", "exposure", "ip:port"})
	rowCount := 0
	for _, a := range allocs {
		if len(jobFilter) > 0 {
			if _, ok := jobFilter[a.Job]; !ok {
				continue
			}
		}
		if len(workerFilter) > 0 {
			if _, ok := workerFilter[a.WorkerIP]; !ok {
				continue
			}
		}
		jobID, err := catLookupPublicID(tx, data.PublicIDKindJob, a.Job)
		if err != nil {
			return err
		}
		if jobID == "" {
			continue
		}
		rows, err := queryListenerPorts(tx, jobID)
		if err != nil {
			return bucket.DatabaseError(err)
		}
		for rows.Next() {
			var name string
			var port int
			var protocol string
			var exposure string
			if err := scanListenerPortRow(rows, &name, &port, &protocol, &exposure); err != nil {
				_ = rows.Close()
				return bucket.DatabaseError(err)
			}
			if protocol == "" {
				protocol = workspace.DefaultPortProtocol
			}
			if exposure == "" {
				exposure = workspace.DefaultPortExposure
			}
			rowCount++
			t.AppendRows([]table.Row{{
				a.AllocID,
				a.WorkerIP,
				a.Job,
				name,
				port,
				protocol,
				exposure,
				fmt.Sprintf("%s:%d", a.WorkerIP, port),
			}})
		}
		if err := listenerPortsRowsErr(rows); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
	}
	if rowCount == 0 {
		return bucket.NotFoundError("listeners")
	}

	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	return nil
}
