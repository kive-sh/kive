// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kive/store"
)

const loadLatestEntriesQuery = `
SELECT namespace, key, value, version, ttl, deleted, created_date
FROM key_value AS outer_kv
WHERE version = (
	SELECT MAX(inner_kv.version)
	FROM key_value AS inner_kv
	WHERE inner_kv.namespace = outer_kv.namespace AND inner_kv.key = outer_kv.key
)`

func (t *Tx) ListLatestKV() ([]store.KVRow, error) {
	rows, err := t.Query(loadLatestEntriesQuery)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.KVRow, 0)
	for rows.Next() {
		var row store.KVRow
		if err := scanErr(rows.Scan(&row.Namespace, &row.Key, &row.Value, &row.Version, &row.TTL, &row.Deleted, &row.CreatedDate)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

const loadEntriesQuery = `
SELECT namespace, key, value, version, ttl, deleted, created_date
FROM key_value`

func (t *Tx) ListKV() ([]store.KVRow, error) {
	rows, err := t.Query(loadEntriesQuery)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.KVRow, 0)
	for rows.Next() {
		var row store.KVRow
		if err := scanErr(rows.Scan(&row.Namespace, &row.Key, &row.Value, &row.Version, &row.TTL, &row.Deleted, &row.CreatedDate)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) InsertKV(row store.KVRow) error {
	_, err := t.Exec(
		`INSERT INTO key_value (key, value, namespace, version, ttl, created_date, deleted)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		row.Key, row.Value, row.Namespace, row.Version, row.TTL, row.CreatedDate, row.Deleted,
	)
	return dbErr(err)
}

func (t *Tx) PurgeStaleKV(maxVersions, retainDays int) error {
	if retainDays < 0 {
		retainDays = 0
	}
	_, err := t.Exec(`
DELETE FROM key_value
WHERE EXISTS (
	SELECT 1
	FROM (
		SELECT key, namespace, MAX(version) AS latest_version, deleted, created_date
		FROM key_value
		GROUP BY key, namespace
	) AS latest
	WHERE key_value.key = latest.key
	  AND key_value.namespace = latest.namespace
	  AND (
	    key_value.version < latest.latest_version - ?
	    OR latest.deleted = 1
	  )
	  AND latest.created_date < strftime('%s', 'now') - ? * 24 * 60 * 60
)`, maxVersions, retainDays)
	return dbErr(err)
}

func (t *Tx) HasEncryptedLatest(valuePrefix string) (bool, error) {
	var exists int
	err := t.QueryRow(`
		SELECT 1
		FROM key_value AS outer_kv
		WHERE outer_kv.value LIKE ?
		AND outer_kv.deleted = 0
		AND outer_kv.version = (
			SELECT MAX(inner_kv.version)
			FROM key_value AS inner_kv
			WHERE inner_kv.namespace = outer_kv.namespace AND inner_kv.key = outer_kv.key
		)
		LIMIT 1`, valuePrefix+"%").Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, dbErr(err)
	}
	return true, nil
}

func (t *Tx) GetLatestKV(namespace, key string) (store.KVRow, bool, error) {
	var row store.KVRow
	err := t.QueryRow(`
		SELECT namespace, key, value, version, ttl, created_date, deleted FROM (
			SELECT namespace, key, value, max(version) AS version, ttl, created_date, deleted
			FROM key_value
			WHERE namespace = ? AND key = ?
			GROUP BY namespace, key
		)`, namespace, key).Scan(&row.Namespace, &row.Key, &row.Value, &row.Version, &row.TTL, &row.CreatedDate, &row.Deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return store.KVRow{}, false, nil
	}
	if err != nil {
		return store.KVRow{}, false, dbErr(err)
	}
	return row, true, nil
}

func (t *Tx) GetLatestKVValue(namespace, key string) (string, bool, error) {
	row, ok, err := t.GetLatestKV(namespace, key)
	if err != nil || !ok || row.Deleted != 0 {
		return "", false, err
	}
	return row.Value, true, nil
}

const catalogKVSQL = `
SELECT * FROM (
	SELECT namespace, key,
		(CASE
			WHEN value LIKE 'enc:v1:%' THEN '[encrypted]'
			WHEN LENGTH(value) > 50 THEN substr(value, 1, 50) || '...'
			ELSE value
		END) as value,
		max(version) as version, ttl, created_date, deleted
	FROM key_value GROUP BY namespace, key
) t`

func catalogKVWhere(opts store.CatalogKVFilter) (string, []any, error) {
	if opts.ActiveOnly && opts.DeletedOnly {
		return "", nil, fmt.Errorf("cannot use active and deleted together")
	}
	var conditions []string
	var args []any
	if len(opts.Namespaces) > 0 {
		placeholders := make([]string, len(opts.Namespaces))
		for i, ns := range opts.Namespaces {
			placeholders[i] = "?"
			args = append(args, ns)
		}
		conditions = append(conditions, "namespace IN ("+strings.Join(placeholders, ",")+")")
	}
	switch {
	case opts.ActiveOnly:
		conditions = append(conditions, "deleted = 0")
	case opts.DeletedOnly:
		conditions = append(conditions, "deleted = 1")
	}
	if len(conditions) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(conditions, " AND "), args, nil
}

func (t *Tx) ListCatalogKV(opts store.CatalogKVFilter) ([]store.KVRow, error) {
	where, args, err := catalogKVWhere(opts)
	if err != nil {
		return nil, err
	}
	rows, err := t.Query(`SELECT namespace, key, value, version, ttl, created_date, deleted FROM (`+catalogKVSQL+`) AS cat_kv`+where+` ORDER BY namespace, key`, args...)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.KVRow, 0)
	for rows.Next() {
		var row store.KVRow
		var ttl any
		var created any
		if err := scanErr(rows.Scan(&row.Namespace, &row.Key, &row.Value, &row.Version, &ttl, &created, &row.Deleted)); err != nil {
			return nil, dbErr(err)
		}
		row.TTL = asInt(ttl)
		row.CreatedDate = asInt64(created)
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func (t *Tx) CountCatalogKV(opts store.CatalogKVFilter) (int, error) {
	where, args, err := catalogKVWhere(opts)
	if err != nil {
		return 0, err
	}
	var count int
	err = t.QueryRow("SELECT count(*) FROM ("+catalogKVSQL+") AS cat_kv"+where, args...).Scan(&count)
	if err != nil {
		return 0, dbErr(err)
	}
	return count, nil
}

func (t *Tx) ListLatestKVMatching(namespaceLike, keyLike string) ([]store.KVRow, error) {
	rows, err := t.Query(`
		SELECT namespace, key, value, version, ttl, created_date, deleted
		FROM key_value kv
		WHERE deleted = 0
		  AND key LIKE ?
		  AND namespace LIKE ?
		  AND version = (
		    SELECT MAX(v2.version)
		    FROM key_value v2
		    WHERE v2.namespace = kv.namespace AND v2.key = kv.key
		  )
		ORDER BY namespace, key`, keyLike, namespaceLike)
	if err != nil {
		return nil, dbErr(err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]store.KVRow, 0)
	for rows.Next() {
		var row store.KVRow
		if err := scanErr(rows.Scan(&row.Namespace, &row.Key, &row.Value, &row.Version, &row.TTL, &row.CreatedDate, &row.Deleted)); err != nil {
			return nil, dbErr(err)
		}
		out = append(out, row)
	}
	if err := rowsErr(rows); err != nil {
		return nil, dbErr(err)
	}
	return out, nil
}

func asInt(v any) int {
	switch n := v.(type) {
	case int64:
		return int(n)
	case int:
		return n
	case []byte:
		var x int
		_, _ = fmt.Sscan(string(n), &x)
		return x
	case string:
		var x int
		_, _ = fmt.Sscan(n, &x)
		return x
	}
	return 0
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case []byte:
		var x int64
		_, _ = fmt.Sscan(string(n), &x)
		return x
	case string:
		var x int64
		_, _ = fmt.Sscan(n, &x)
		return x
	}
	return 0
}
