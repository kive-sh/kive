// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"context"
	"sort"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

var (
	loadFromListKV   = func(tx store.Tx) ([]store.KVRow, error) { return tx.ListKV() }
	persistInsertKV  = func(tx store.Tx, row store.KVRow) error { return tx.InsertKV(row) }
	sessionOpenStore = data.OpenBucketStore
	sessionBeginTx   = func(db store.DB) (store.Tx, error) { return db.Begin(context.Background()) }
)

// LoadFromTransaction hydrates a store from every key_value row. The highest
// version is the current entry. Older non-deleted values are Prior, oldest first.
func LoadFromTransaction(tx store.Tx) (*Store, error) {
	kvStore := NewStore()

	rows, err := loadFromListKV(tx)
	if err != nil {
		return nil, err
	}

	type nk struct {
		ns  string
		key string
	}
	grouped := map[nk][]store.KVRow{}
	for _, row := range rows {
		k := nk{row.Namespace, row.Key}
		grouped[k] = append(grouped[k], row)
	}

	kvStore.mu.Lock()
	defer kvStore.mu.Unlock()

	for k, group := range grouped {
		sort.Slice(group, func(i, j int) bool { return group[i].Version < group[j].Version })
		latest := group[len(group)-1]
		var prior []string
		for _, row := range group[:len(group)-1] {
			if row.Deleted != 0 {
				continue
			}
			prior = append(prior, row.Value)
		}
		if extra := len(prior) - MaxVersionsToKeep; extra > 0 {
			prior = prior[extra:]
		}
		ns := kvStore.namespaceMap(k.ns)
		ns[k.key] = &Entry{
			Value:            latest.Value,
			Version:          latest.Version,
			TTL:              latest.TTL,
			Deleted:          latest.Deleted,
			LastModifiedTime: latest.CreatedDate,
			Prior:            prior,
			Changed:          false,
		}
	}
	return kvStore, nil
}

// PersistToTransaction writes changed entries as new version rows.
func PersistToTransaction(tx store.Tx, kvStore *Store) error {
	createdAt := time.Now().Unix()

	kvStore.mu.Lock()
	defer kvStore.mu.Unlock()

	for namespace, keys := range kvStore.namespaces {
		for key, entry := range keys {
			if !entry.Changed {
				continue
			}
			if err := persistInsertKV(tx, store.KVRow{
				Namespace:   namespace,
				Key:         key,
				Value:       entry.Value,
				Version:     entry.Version,
				TTL:         entry.TTL,
				CreatedDate: createdAt,
				Deleted:     entry.Deleted,
			}); err != nil {
				return err
			}
			entry.Changed = false
			entry.LastModifiedTime = createdAt
		}
	}
	return nil
}

// PersistToSessionTransaction writes pending session KV changes into tx.
func PersistToSessionTransaction(tx store.Tx) error {
	kvStore, err := RequireStore()
	if err != nil {
		return err
	}
	if !kvStore.HasPendingChanges() {
		return nil
	}
	return PersistToTransaction(tx, kvStore)
}

// PersistSession writes pending session KV changes in a committed transaction.
func PersistSession() error {
	kvStore, err := RequireStore()
	if err != nil {
		return err
	}
	if !kvStore.HasPendingChanges() {
		return nil
	}

	persistDB, err := sessionOpenStore(true)
	if err != nil {
		return err
	}
	defer func() {
		_ = persistDB.Close()
	}()

	tx, err := sessionBeginTx(persistDB)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := PersistToTransaction(tx, kvStore); err != nil {
		return err
	}
	return tx.Commit()
}
