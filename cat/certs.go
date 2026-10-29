// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"kive/bucket"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Certs(jobsCSV, workersCSV string) error {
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
	workersFilter := parseCSVFilter(workersCSV)
	if err := validateDeploymentFilters(tx, jobsFilter, workersFilter); err != nil {
		return err
	}

	entries, err := catListCertMetrics(tx, jobsFilter, workersFilter)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return bucket.NotFoundError("certificates")
	}

	t := utils.GetTable(table.Row{
		"scope", "job", "worker", "cert", "common_name", "not_after", "days_left", "days_to_renewal", "status",
	})
	for _, entry := range entries {
		t.AppendRows([]table.Row{{
			entry.Scope,
			entry.Job,
			entry.WorkerIP,
			entry.CertName,
			entry.CommonName,
			entry.NotAfter.UTC().Format("2006-01-02 15:04:05 UTC"),
			entry.DaysLeft,
			entry.DaysToRenewal,
			entry.Status,
		}})
	}
	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}
