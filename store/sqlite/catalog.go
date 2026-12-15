// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	sqlite3 "github.com/mattn/go-sqlite3"

	"kive/bucket"
	"kive/store"
)

func dbErr(err error) error {
	if err == nil {
		return nil
	}
	if isUnique(err) {
		return fmt.Errorf("%w: %v", store.ErrConflict, err)
	}
	return bucket.DatabaseError(err)
}

func isUnique(err error) bool {
	var se sqlite3.Error
	if errors.As(err, &se) {
		return se.ExtendedCode == sqlite3.ErrConstraintUnique || se.ExtendedCode == sqlite3.ErrConstraintPrimaryKey
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "constraint")
}

func (t *Tx) BucketInitialized() (bool, error) {
	var bucketID string
	err := t.QueryRow(`SELECT bucket_id FROM bucket LIMIT 1`).Scan(&bucketID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbErr(err)
	}
	return bucketID != "", nil
}

func (t *Tx) InsertBucketRecord(bucketID string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := t.Exec(
		`INSERT INTO bucket (bucket_id, generation, created_at, initialized_at) VALUES (?, 0, ?, ?)`,
		bucketID, now, now,
	)
	return dbErr(err)
}

func (t *Tx) SetInitGitHash(hash string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := t.Exec(
		`UPDATE bucket SET init_git_hash = ?, initialized_at = ?`,
		strings.TrimSpace(hash), now,
	)
	return dbErr(err)
}

func (t *Tx) GetBucketTimestamps() (store.BucketTimestamps, error) {
	var createdAt, initializedAt sql.NullString
	err := t.QueryRow(`SELECT created_at, initialized_at FROM bucket LIMIT 1`).Scan(&createdAt, &initializedAt)
	if err != nil {
		return store.BucketTimestamps{}, dbErr(err)
	}
	return store.BucketTimestamps{
		CreatedAt:     strings.TrimSpace(createdAt.String),
		InitializedAt: strings.TrimSpace(initializedAt.String),
	}, nil
}

func (t *Tx) SetBundleMeta(version int, hash string) error {
	_, err := t.Exec(
		`UPDATE bucket SET bundle_version = ?, build_git_hash = ?`,
		version, strings.TrimSpace(hash),
	)
	return dbErr(err)
}

func (t *Tx) GetBundleMeta() (store.BundleMeta, error) {
	var meta store.BundleMeta
	var initHash, buildHash sql.NullString
	err := t.QueryRow(
		`SELECT init_git_hash, build_git_hash, bundle_version FROM bucket LIMIT 1`,
	).Scan(&initHash, &buildHash, &meta.BundleVersion)
	if err != nil {
		return store.BundleMeta{}, dbErr(err)
	}
	meta.InitGitHash = strings.TrimSpace(initHash.String)
	meta.BuildGitHash = strings.TrimSpace(buildHash.String)
	return meta, nil
}

func (t *Tx) GetBucketID() (string, error) {
	var bucketID string
	err := t.QueryRow(`SELECT bucket_id FROM bucket LIMIT 1`).Scan(&bucketID)
	if err != nil {
		return "", dbErr(err)
	}
	return bucketID, nil
}

func (t *Tx) GetBucketGeneration() (int, error) {
	var generation int
	err := t.QueryRow(`SELECT generation FROM bucket`).Scan(&generation)
	if err != nil {
		return -1, dbErr(err)
	}
	return generation, nil
}

func (t *Tx) SetBucketGeneration(generation int) error {
	_, err := t.Exec(`UPDATE bucket SET generation = ?`, generation)
	return dbErr(err)
}

func (t *Tx) LookupPublicID(kind, naturalKey string) (string, error) {
	var id string
	err := t.QueryRow(
		`SELECT public_id FROM public_id WHERE kind = ? AND natural_key = ?`,
		kind, naturalKey,
	).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", dbErr(err)
	}
	return id, nil
}

func (t *Tx) InsertPublicID(kind, naturalKey, id string) error {
	_, err := t.Exec(
		`INSERT INTO public_id (kind, natural_key, public_id) VALUES (?, ?, ?)`,
		kind, naturalKey, id,
	)
	return dbErr(err)
}

func (t *Tx) DeletePublicID(kind, naturalKey string) error {
	_, err := t.Exec(`DELETE FROM public_id WHERE kind = ? AND natural_key = ?`, kind, naturalKey)
	return dbErr(err)
}

func (t *Tx) LookupNaturalKey(kind, publicID string) (string, error) {
	var key string
	err := t.QueryRow(
		`SELECT natural_key FROM public_id WHERE kind = ? AND public_id = ?`,
		kind, publicID,
	).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", dbErr(err)
	}
	return key, nil
}

func (t *Tx) ListPublicIDs(kind string) ([]store.PublicIDRecord, error) {
	rows, err := t.Query(
		`SELECT kind, natural_key, public_id FROM public_id WHERE kind = ? ORDER BY natural_key`,
		kind,
	)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.PublicIDRecord, 0)
	for rows.Next() {
		var rec store.PublicIDRecord
		if err := scanErr(rows.Scan(&rec.Kind, &rec.NaturalKey, &rec.PublicID)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, rec)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) ListPorts() ([]store.PortRow, error) {
	rows, err := t.Query(`SELECT job_id, name, port, protocol, exposure FROM job_ports`)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.PortRow, 0)
	for rows.Next() {
		var row store.PortRow
		if err := scanErr(rows.Scan(&row.JobID, &row.Name, &row.Port, &row.Protocol, &row.Exposure)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) ListPortsForJob(jobID string) ([]store.PortRow, error) {
	rows, err := t.Query(`SELECT job_id, name, port, protocol, exposure FROM job_ports WHERE job_id = ?`, jobID)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.PortRow, 0)
	for rows.Next() {
		var row store.PortRow
		if err := scanErr(rows.Scan(&row.JobID, &row.Name, &row.Port, &row.Protocol, &row.Exposure)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) GetPort(jobID, name string) (int, bool, error) {
	var port int
	err := t.QueryRow(`SELECT port FROM job_ports WHERE job_id = ? AND name = ?`, jobID, name).Scan(&port)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, dbErr(err)
	}
	return port, true, nil
}

func (t *Tx) DeleteJobPorts(jobID string) error {
	_, err := t.Exec(`DELETE FROM job_ports WHERE job_id = ?`, jobID)
	return dbErr(err)
}

func (t *Tx) InsertPort(row store.PortRow) error {
	protocol := row.Protocol
	if protocol == "" {
		protocol = "tcp"
	}
	exposure := row.Exposure
	if exposure == "" {
		exposure = "cluster"
	}
	_, err := t.Exec(
		`INSERT INTO job_ports (job_id, name, port, protocol, exposure) VALUES (?, ?, ?, ?, ?)`,
		row.JobID, row.Name, row.Port, protocol, exposure,
	)
	return dbErr(err)
}

func (t *Tx) ListCertsForJob(jobID string) ([]store.CertRow, error) {
	rows, err := t.Query(`SELECT job_id, name, pkcs8, one, subject, external FROM job_certs WHERE job_id = ?`, jobID)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.CertRow, 0)
	for rows.Next() {
		var row store.CertRow
		var pkcs8, one, external sql.NullInt64
		var subject sql.NullString
		if err := scanErr(rows.Scan(&row.JobID, &row.Name, &pkcs8, &one, &subject, &external)); err != nil {
			return nil, dbErr(err)
		}
		row.PKCS8 = int(pkcs8.Int64)
		row.One = int(one.Int64)
		row.Subject = subject.String
		row.External = int(external.Int64)
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) DeleteJobCerts(jobID string) error {
	_, err := t.Exec(`DELETE FROM job_certs WHERE job_id = ?`, jobID)
	return dbErr(err)
}

func (t *Tx) InsertCert(row store.CertRow) error {
	_, err := t.Exec(
		`INSERT INTO job_certs (job_id, name, pkcs8, one, subject, external) VALUES (?, ?, ?, ?, ?, ?)`,
		row.JobID, row.Name, row.PKCS8, row.One, row.Subject, row.External,
	)
	return dbErr(err)
}
