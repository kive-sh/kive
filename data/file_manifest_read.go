// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// FileManifests holds pending and applied per-file digests for an allocation.
type FileManifests struct {
	Pending FileManifest
	Applied FileManifest
}

// GetAllocationFileManifests returns pending and applied file manifests for an allocation.
func GetAllocationFileManifests(tx store.Tx, allocID string) (FileManifests, error) {
	pending := FileManifest{}
	applied := FileManifest{}
	rows, err := tx.ListAllocationFileHashes(allocID)
	if err != nil {
		return FileManifests{}, err
	}
	for _, row := range rows {
		if row.PendingValid {
			pending[row.Path] = row.PendingHash
		}
		if row.AppliedValid {
			applied[row.Path] = row.AppliedHash
		}
	}
	return FileManifests{
		Pending: pending,
		Applied: applied,
	}, nil
}
