// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"kive/bucket"
	"kive/livecat"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Workers() error {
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

	workers, err := catProjectWorkers(tx)
	if err != nil {
		return err
	}
	if len(workers) == 0 {
		return bucket.NotFoundError("workers")
	}

	t := utils.GetTable(table.Row{"worker_id", "Worker IP", "zone", "CPU (mhz)", "Memory (mb)", "Position", "labels"})
	for _, w := range workers {
		t.AppendRows([]table.Row{{w.WorkerID, w.WorkerIP, w.Tags["zone"], w.CPU, w.Memory, w.Position, livecat.LabelsCSV(w.Labels)}})
	}
	t.Render()

	if err = commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}
