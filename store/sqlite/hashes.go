// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"database/sql"
	"errors"

	"kive/store"
)

func (t *Tx) GetBuildHash(namespace, key string) (pending, applied string, ok bool, err error) {
	var p, a sql.NullString
	err = t.QueryRow(
		`SELECT ifnull(pending_hash, ''), ifnull(applied_hash, '') FROM build_hashes WHERE namespace = ? AND key = ?`,
		namespace, key,
	).Scan(&p, &a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, dbErr(err)
	}
	return p.String, a.String, true, nil
}

func (t *Tx) UpsertBuildPendingHash(namespace, key, hash string) error {
	var stored string
	err := t.QueryRow("SELECT pending_hash FROM build_hashes WHERE namespace = ? AND key = ?", namespace, key).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = t.Exec("INSERT INTO build_hashes (namespace, key, pending_hash) VALUES (?, ?, ?)", namespace, key, hash)
		return dbErr(err)
	}
	if err != nil {
		return dbErr(err)
	}
	_, err = t.Exec("UPDATE build_hashes SET pending_hash = ? WHERE namespace = ? AND key = ?", hash, namespace, key)
	return dbErr(err)
}

func (t *Tx) PromoteBuildHash(namespace, key string) error {
	_, err := t.Exec("UPDATE build_hashes SET applied_hash = pending_hash WHERE namespace = ? AND key = ?", namespace, key)
	return dbErr(err)
}

func (t *Tx) DeleteBuildHash(namespace, key string) error {
	_, err := t.Exec("DELETE FROM build_hashes WHERE namespace = ? AND key = ?", namespace, key)
	return dbErr(err)
}

func (t *Tx) GetAllocationHash(allocID string) (pending, applied, appliedVersion string, ok bool, err error) {
	var p, a, v sql.NullString
	err = t.QueryRow(
		`SELECT ifnull(pending_hash, ''), ifnull(applied_hash, ''), ifnull(applied_version, '')
		 FROM allocation_hashes WHERE alloc_id = ?`,
		allocID,
	).Scan(&p, &a, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", false, nil
	}
	if err != nil {
		return "", "", "", false, dbErr(err)
	}
	return p.String, a.String, v.String, true, nil
}

func (t *Tx) InsertAllocationHash(allocID, pendingHash, appliedVersion string) error {
	_, err := t.Exec(
		`INSERT INTO allocation_hashes (alloc_id, pending_hash, applied_version) VALUES (?, ?, ?)`,
		allocID, pendingHash, appliedVersion,
	)
	return dbErr(err)
}

func (t *Tx) UpdateAllocationPendingHash(allocID, hash string) error {
	_, err := t.Exec(`UPDATE allocation_hashes SET pending_hash = ? WHERE alloc_id = ?`, hash, allocID)
	return dbErr(err)
}

func (t *Tx) SetAllocationAppliedHash(allocID, applied string) error {
	_, err := t.Exec(`UPDATE allocation_hashes SET applied_hash = ? WHERE alloc_id = ?`, applied, allocID)
	return dbErr(err)
}

func (t *Tx) SetAllocationApplied(allocID, appliedHash, appliedVersion string) error {
	_, err := t.Exec(
		`UPDATE allocation_hashes SET applied_hash = ?, applied_version = ? WHERE alloc_id = ?`,
		appliedHash, appliedVersion, allocID,
	)
	return dbErr(err)
}

func (t *Tx) ClearAllocationApplied(allocID string, clearVersion bool) error {
	if clearVersion {
		_, err := t.Exec(`UPDATE allocation_hashes SET applied_hash = NULL, applied_version = NULL WHERE alloc_id = ?`, allocID)
		return dbErr(err)
	}
	_, err := t.Exec(`UPDATE allocation_hashes SET applied_hash = NULL WHERE alloc_id = ?`, allocID)
	return dbErr(err)
}

func (t *Tx) DeleteAllocationHash(allocID string) error {
	_, err := t.Exec(`DELETE FROM allocation_hashes WHERE alloc_id = ?`, allocID)
	if err != nil {
		return dbErr(err)
	}
	_, err = t.Exec(`DELETE FROM allocation_file_hashes WHERE alloc_id = ?`, allocID)
	return dbErr(err)
}

func (t *Tx) ListAllocationFileHashes(allocID string) ([]store.FileHashRow, error) {
	rows, err := t.Query(`SELECT path, pending_hash, applied_hash FROM allocation_file_hashes WHERE alloc_id = ?`, allocID)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.FileHashRow, 0)
	for rows.Next() {
		var row store.FileHashRow
		var pending, applied sql.NullString
		if err := scanErr(rows.Scan(&row.Path, &pending, &applied)); err != nil {
			return nil, dbErr(err)
		}
		row.AllocID = allocID
		row.PendingValid = pending.Valid
		row.PendingHash = pending.String
		row.AppliedValid = applied.Valid
		row.AppliedHash = applied.String
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) UpsertAllocationFileHash(row store.FileHashRow) error {
	var pending any
	if row.PendingValid {
		pending = row.PendingHash
	}
	var applied any
	if row.AppliedValid {
		applied = row.AppliedHash
	}
	_, err := t.Exec(
		`INSERT INTO allocation_file_hashes (alloc_id, path, pending_hash, applied_hash)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT(alloc_id, path) DO UPDATE SET pending_hash = excluded.pending_hash`,
		row.AllocID, row.Path, pending, applied,
	)
	return dbErr(err)
}

func (t *Tx) DeleteAllocationFileHash(allocID, path string) error {
	_, err := t.Exec(`DELETE FROM allocation_file_hashes WHERE alloc_id = ? AND path = ?`, allocID, path)
	return dbErr(err)
}

func (t *Tx) PromoteAllocationFileHashes(allocID string) error {
	_, err := t.Exec(`UPDATE allocation_file_hashes SET applied_hash = pending_hash WHERE alloc_id = ?`, allocID)
	return dbErr(err)
}

func (t *Tx) ClearAllocationAppliedFiles(allocID string) error {
	_, err := t.Exec(`UPDATE allocation_file_hashes SET applied_hash = NULL WHERE alloc_id = ?`, allocID)
	return dbErr(err)
}

func (t *Tx) DeleteOrphanFileHashes(allocID string) error {
	_, err := t.Exec(
		`DELETE FROM allocation_file_hashes WHERE alloc_id = ? AND pending_hash IS NULL AND applied_hash IS NULL`,
		allocID,
	)
	return dbErr(err)
}
