// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"kive/store"
)

// RemoveAllocationHash deletes plan and per-file digest rows for an allocation.
func RemoveAllocationHash(tx store.Tx, allocID string) error {
	return tx.DeleteAllocationHash(allocID)
}

// UpdateAllocationPlan records pending content hash and file digests for an allocation.
func UpdateAllocationPlan(tx store.Tx, allocID, hash string, pendingFiles FileManifest) error {
	pending, _, _, ok, err := tx.GetAllocationHash(allocID)
	if err != nil {
		return err
	}
	if !ok {
		if err := tx.InsertAllocationHash(allocID, hash, DefaultAllocationVersion); err != nil {
			return err
		}
		return upsertAllocationPendingFiles(tx, allocID, pendingFiles)
	}
	if pending == hash {
		return nil
	}
	if err := tx.UpdateAllocationPendingHash(allocID, hash); err != nil {
		return err
	}
	return upsertAllocationPendingFiles(tx, allocID, pendingFiles)
}

func upsertAllocationPendingFiles(tx store.Tx, allocID string, pendingFiles FileManifest) error {
	if pendingFiles == nil {
		pendingFiles = FileManifest{}
	}
	existing, err := tx.ListAllocationFileHashes(allocID)
	if err != nil {
		return err
	}
	existingByPath := make(map[string]store.FileHashRow, len(existing))
	for _, row := range existing {
		existingByPath[row.Path] = row
	}
	seen := make(map[string]struct{}, len(pendingFiles))
	for path, digest := range pendingFiles {
		seen[path] = struct{}{}
		row := store.FileHashRow{
			AllocID:      allocID,
			Path:         path,
			PendingHash:  digest,
			PendingValid: true,
		}
		if prev, ok := existingByPath[path]; ok && prev.AppliedValid {
			row.AppliedValid = true
			row.AppliedHash = prev.AppliedHash
		}
		if err := tx.UpsertAllocationFileHash(row); err != nil {
			return err
		}
	}
	for path, prev := range existingByPath {
		if _, ok := seen[path]; ok {
			continue
		}
		if !prev.AppliedValid {
			if err := tx.DeleteAllocationFileHash(allocID, path); err != nil {
				return err
			}
			continue
		}
		cleared := prev
		cleared.PendingValid = false
		cleared.PendingHash = ""
		if err := tx.UpsertAllocationFileHash(cleared); err != nil {
			return err
		}
	}
	return nil
}

func deleteOrphanFileHashRows(tx store.Tx, allocID string) error {
	return tx.DeleteOrphanFileHashes(allocID)
}

// PromoteAllocationState marks pending content and running version as applied on the allocation.
func PromoteAllocationState(tx store.Tx, allocID string) error {
	version, err := GetAllocationVersion(tx, allocID)
	if err != nil {
		return err
	}
	pending, _, _, ok, err := tx.GetAllocationHash(allocID)
	if err != nil {
		return err
	}
	if ok {
		if err := tx.SetAllocationApplied(allocID, pending, version); err != nil {
			return err
		}
	}
	if err := tx.PromoteAllocationFileHashes(allocID); err != nil {
		return err
	}
	return deleteOrphanFileHashRows(tx, allocID)
}

// MarkAllocationHealthFailed records that post-batch health failed after promote
// so the next deploy retries this allocation instead of treating it as complete.
func MarkAllocationHealthFailed(tx store.Tx, allocID string) error {
	return tx.SetAllocationAppliedHash(allocID, HealthFailedAppliedHash)
}

// MarkAllocationStartPending clears applied_hash so deploy treats a re-enabled allocation as needing start.
func MarkAllocationStartPending(tx store.Tx, allocID string) error {
	if err := tx.ClearAllocationApplied(allocID, false); err != nil {
		return err
	}
	return clearAllocationAppliedFiles(tx, allocID)
}

// ClearAllocationLiveState clears promoted hash and running version for disabled allocations.
func ClearAllocationLiveState(tx store.Tx, allocID string) error {
	if err := tx.ClearAllocationApplied(allocID, true); err != nil {
		return err
	}
	return clearAllocationAppliedFiles(tx, allocID)
}

func clearAllocationAppliedFiles(tx store.Tx, allocID string) error {
	if err := tx.ClearAllocationAppliedFiles(allocID); err != nil {
		return err
	}
	return deleteOrphanFileHashRows(tx, allocID)
}

// GetAllocationVersions returns applied version from allocation_hashes and target from allocations.
func GetAllocationVersions(tx store.Tx, allocID string) (AllocationVersions, error) {
	_, _, appliedVersion, _, err := tx.GetAllocationHash(allocID)
	if err != nil {
		return AllocationVersions{}, err
	}
	version, err := GetAllocationVersion(tx, allocID)
	if err != nil {
		return AllocationVersions{}, err
	}
	return AllocationVersions{
		AppliedVersion: NormalizeDeployVersion(appliedVersion),
		Version:        version,
	}, nil
}
