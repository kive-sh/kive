// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Jobs() error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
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

	jobs, err := catProjectJobs(tx)
	if err != nil {
		return err
	}
	if len(jobs) == 0 {
		return bucket.NotFoundError("jobs")
	}

	t := utils.GetTable(table.Row{"job", "job_id", "version", "signature", "disabled", "deployment_order", "cpu", "memory", "selectors"})
	for _, j := range jobs {
		t.AppendRows([]table.Row{
			{
				j.Name,
				j.JobID,
				DisplayVersion(j.Version),
				j.SignatureStatus,
				j.Disabled,
				FormatDeploymentOrder(j.DeploymentOrder, j.DeploymentPriority, j.DeploymentSeq),
				FormatJobCPU(j.CPUMHz, j.CPUSource),
				FormatJobMemory(j.MemoryMB, j.MemorySource),
				strings.Join(j.Selectors, ","),
			},
		})
	}
	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func formatJobResource(value, unit, source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		source = "manifest"
	}
	value = strings.TrimSpace(value)
	if value == "" {
		value = "0"
	}
	return fmt.Sprintf("%s %s (%s)", value, unit, source)
}

// FormatDeploymentOrder formats the cat jobs deployment_order column as
// "order (priority, seq)".
func FormatDeploymentOrder(order, priority, seq int) string {
	return fmt.Sprintf("%d (%d, %d)", order, priority, seq)
}

// FormatJobCPU formats the cat jobs CPU column.
func FormatJobCPU(mhz, source string) string {
	return formatJobResource(mhz, "mhz", source)
}

// FormatJobMemory formats the cat jobs memory column.
func FormatJobMemory(mb, source string) string {
	return formatJobResource(mb, "mb", source)
}
