// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"kive/bucket"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Hooks() error {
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

	hooks, err := catProjectHooks(tx)
	if err != nil {
		return err
	}
	if len(hooks) == 0 {
		return bucket.NotFoundError("hooks")
	}

	t := utils.GetTable(table.Row{"job", "hook_name", "executed_on", "description", "schedule", "demand_job", "demand_hook", "demand_config"})
	for _, h := range hooks {
		t.AppendRows([]table.Row{{h.Job, h.HookName, h.ExecutedOn, h.Description, h.Schedule, h.DemandJob, h.DemandHook, h.DemandConfig}})
	}
	t.Render()

	if err = commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}
