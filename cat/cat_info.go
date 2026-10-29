// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"os"

	"kive/bucket"
	"kive/buildinfo"

	"github.com/jedib0t/go-pretty/v6/table"
)

func Info() error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openCatDatabase(true)
	if err != nil {
		return err
	}
	defer db.Close()

	tx, err := beginCatTx(db)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	bucketID, err := catGetBucketID(tx)
	if err != nil {
		return err
	}

	generation, err := catGetBucketGeneration(tx)
	if err != nil {
		return err
	}

	workers, jobs, allocations, err := catLiveCounts(tx)
	if err != nil {
		return err
	}
	bundleMeta, err := catGetBundleMeta(tx)
	if err != nil {
		return err
	}
	timestamps, err := catGetBucketTimestamps(tx)
	if err != nil {
		return err
	}

	t := table.NewWriter()
	t.SetOutputMirror(os.Stdout)
	t.AppendHeader(table.Row{"Description", "Value"})
	t.SetStyle(table.StyleRounded)
	t.AppendRow(table.Row{"Kive Build", buildinfo.Hash()})
	t.AppendRow(table.Row{"Bucket ID", bucketID})
	t.AppendRow(table.Row{"Created At", timestamps.CreatedAt})
	t.AppendRow(table.Row{"Initialized At", timestamps.InitializedAt})
	t.AppendRow(table.Row{"Initialized By", bundleMeta.InitGitHash})
	t.AppendRow(table.Row{"Content Built By", bundleMeta.BuildGitHash})
	t.AppendRow(table.Row{"Bundle Version", bundleMeta.BundleVersion})
	t.AppendRow(table.Row{"Generation", generation})
	t.AppendRow(table.Row{"Number of Workers", workers})
	t.AppendRow(table.Row{"Number of Jobs", jobs})
	t.AppendRow(table.Row{"Number of Allocations", allocations})
	t.Render()

	return nil
}
