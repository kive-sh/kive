// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cat

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/store/sqlite"
	"kive/utils"

	"github.com/jedib0t/go-pretty/v6/table"
)

var (
	countCatalogKVList = func(tx *sqlite.Tx, where string) (int, error) {
		var count int
		row := tx.QueryRow("SELECT count(*) FROM (" + data.CatalogKVSQL + ") AS cat_kv" + where)
		err := row.Scan(&count)
		return count, err
	}
	queryCatalogKVList = func(tx *sqlite.Tx, where string) (*sql.Rows, error) {
		return tx.Query(`SELECT namespace, key, value, version, ttl, created_date, deleted FROM (` + data.CatalogKVSQL + `) AS cat_kv` + where)
	}
	scanCatalogKVListRow = func(rows *sql.Rows, namespace, key, value, version *string, ttl *int, createdDate *string, deleted *int) error {
		return rows.Scan(namespace, key, value, version, ttl, createdDate, deleted)
	}
	scanKVGetRow = func(rows *sql.Rows, value *string, version *int, ttl *int, createdDate *string, deleted *int) error {
		return rows.Scan(value, version, ttl, createdDate, deleted)
	}
	catalogKVRowsErr = data.RowsErr
	kvGetRowsErr     = func(rows *sql.Rows) error { return rows.Err() }
	kvGetRowsClose   = func(rows *sql.Rows) error { return rows.Close() }
	queryKVGetRows   = func(tx *sqlite.Tx, namespace, key string) (*sql.Rows, error) {
		return tx.Query(`
		SELECT value, version, ttl, created_date, deleted
		FROM key_value
		WHERE namespace = ? AND key = ?
		ORDER BY version ASC`, namespace, key)
	}
)

func KV(jobsCSV string, activeOnly, deletedOnly bool) error {
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	jobsFilter := parseCSVFilter(jobsCSV)
	if err := validateKVJobFilter(tx, jobsFilter); err != nil {
		return err
	}

	namespaces, err := jobKVListNamespaces(tx, jobsFilter)
	if err != nil {
		return err
	}
	if len(jobsFilter) > 0 && len(namespaces) == 0 {
		return bucket.NotFoundError("key values")
	}

	where, err := kvListWhere(activeOnly, deletedOnly, namespaces)
	if err != nil {
		return err
	}

	count, err := countCatalogKVList(tx, where)
	if errors.Is(err, sql.ErrNoRows) || count == 0 {
		return bucket.NotFoundError("key values")
	}
	if err != nil {
		return bucket.DatabaseError(err)
	}

	rows, err := queryCatalogKVList(tx, where)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = rows.Close()
	}()

	t := utils.GetTable(table.Row{"Namespace", "Key", "Value", "Version", "ttl", "createdDate", "deleted"})

	for rows.Next() {
		var namespace string
		var key string
		var value string
		var version string
		var ttl int
		var createdDate string
		var deleted int

		err = scanCatalogKVListRow(rows, &namespace, &key, &value, &version, &ttl, &createdDate, &deleted)
		if err != nil {
			return bucket.DatabaseError(err)
		}

		if strings.HasPrefix(key, "certs/") {
			value = strings.Split(value, "\n")[0]
		}
		if kv.IsEncryptedValue(value) {
			value = "[encrypted]"
		}

		t.AppendRows([]table.Row{{namespace, key, value, version, ttl, createdDate, deleted}})
	}
	if err := catalogKVRowsErr(rows); err != nil {
		return err
	}

	t.Render()

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	return nil
}

func KVGet(namespace, key string, version int, reveal bool) error {
	if version > 0 {
		return fmt.Errorf("kv version %d must be 0 or negative", version)
	}
	if err := bucket.RequireRelease(); err != nil {
		return err
	}
	db, err := openCatDatabase(true)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = db.Close()
	}()

	tx, err := beginCatTx(db)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	rows, err := queryKVGetRows(tx, namespace, key)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() { _ = rows.Close() }()

	stored := make([]kvStoredRow, 0)
	for rows.Next() {
		var row kvStoredRow
		if err := scanKVGetRow(rows, &row.value, &row.version, &row.ttl, &row.createdDate, &row.deleted); err != nil {
			return bucket.DatabaseError(err)
		}
		stored = append(stored, row)
	}
	if err := kvGetRowsErr(rows); err != nil {
		return bucket.DatabaseError(err)
	}
	if err := kvGetRowsClose(rows); err != nil {
		return bucket.DatabaseError(err)
	}
	chosen, ok := selectKVVersion(stored, version)
	if !ok {
		return bucket.KeyNotFoundError(namespace, key)
	}

	value, err := formatKVValue(namespace, key, chosen.value, reveal)
	if err != nil {
		return err
	}

	fmt.Printf("namespace: %s\n", namespace)
	fmt.Printf("key: %s\n", key)
	fmt.Printf("value: %s\n", value)
	fmt.Printf("version: %d\n", chosen.version)
	fmt.Printf("ttl: %d\n", chosen.ttl)
	fmt.Printf("created_date: %s\n", chosen.createdDate)

	if err := commitCatTx(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	return nil
}

type kvStoredRow struct {
	value       string
	version     int
	ttl         int
	createdDate string
	deleted     int
}

// selectKVVersion matches kv.Store.Get. Offset 0 is the latest row. A negative
// offset walks older non-deleted rows from the end. The latest deleted row is
// not a current value.
func selectKVVersion(rows []kvStoredRow, offset int) (kvStoredRow, bool) {
	if len(rows) == 0 {
		return kvStoredRow{}, false
	}
	latest := rows[len(rows)-1]
	prior := make([]kvStoredRow, 0, len(rows)-1)
	for _, row := range rows[:len(rows)-1] {
		if row.deleted != 0 {
			continue
		}
		prior = append(prior, row)
	}
	if extra := len(prior) - kv.MaxVersionsToKeep; extra > 0 {
		prior = prior[extra:]
	}
	if offset == 0 {
		if latest.deleted == 1 {
			return kvStoredRow{}, false
		}
		return latest, true
	}
	idx := len(prior) + offset
	if idx < 0 || idx >= len(prior) {
		return kvStoredRow{}, false
	}
	return prior[idx], true
}

func validateKVJobFilter(tx store.Tx, jobsFilter []string) error {
	if len(jobsFilter) == 0 {
		return nil
	}
	allJobs, err := catGetAllAllocatedJobs(tx)
	if err != nil {
		return err
	}
	if len(utils.Intersection(allJobs, jobsFilter)) == 0 {
		return fmt.Errorf("invalid input, jobs %v", jobsFilter)
	}
	return nil
}

func jobKVListNamespaces(tx store.Tx, jobsFilter []string) ([]string, error) {
	if len(jobsFilter) == 0 {
		return nil, nil
	}

	namespaces := make([]string, 0)
	for _, job := range jobsFilter {
		allowed, err := catAccessibleKVNamespaces(tx, job)
		if err != nil {
			return nil, err
		}
		namespaces = append(namespaces, allowed...)
	}
	return utils.Unique(namespaces), nil
}

func kvListWhere(activeOnly, deletedOnly bool, namespaces []string) (string, error) {
	if activeOnly && deletedOnly {
		return "", fmt.Errorf("cannot use --active and --deleted together")
	}

	var conditions []string
	if len(namespaces) > 0 {
		conditions = append(conditions, fmt.Sprintf("namespace IN ('%s')", strings.Join(namespaces, "','")))
	}
	switch {
	case activeOnly:
		conditions = append(conditions, "deleted = 0")
	case deletedOnly:
		conditions = append(conditions, "deleted = 1")
	}
	if len(conditions) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conditions, " AND "), nil
}

func formatKVValue(namespace, key, value string, reveal bool) (string, error) {
	if !kv.IsEncryptedValue(value) {
		return value, nil
	}
	if !reveal {
		return "[encrypted]", nil
	}
	plaintext, err := kv.DecryptStoredValue(value)
	if err != nil {
		return "", fmt.Errorf("decrypt %s/%s: %w", namespace, key, err)
	}
	return plaintext, nil
}
