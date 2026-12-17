// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"strings"

	"kive/bucket"
	"kive/store"
	"kive/workspace"
)

const (
	// ReleaseStampNamespace is the KV namespace for the published workspace id.
	ReleaseStampNamespace = "kive"
	// ReleaseStampKey is the KV key paired with workspace/.kive-release.
	ReleaseStampKey = "release_id"
)

// CheckReleaseStamp fails when the catalog records a release id that data/kive
// does not carry. Builds from before this stamp have no KV row and are allowed.
func CheckReleaseStamp(tx store.Tx) error {
	rows, err := tx.ListLatestKVMatching(ReleaseStampNamespace, ReleaseStampKey)
	if err != nil {
		return err
	}
	want := ""
	found := false
	for _, row := range rows {
		if row.Namespace != ReleaseStampNamespace || row.Key != ReleaseStampKey || row.Deleted != 0 {
			continue
		}
		want = strings.TrimSpace(row.Value)
		found = true
	}
	if !found || want == "" {
		return nil
	}
	got, ok, err := workspace.PublishedReleaseID()
	if err != nil {
		return err
	}
	if !ok || got != want {
		return fmt.Errorf("%w: published workspace does not match the catalog; run kive build", bucket.ErrReleaseMissing)
	}
	return nil
}
