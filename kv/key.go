// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path"
	"sync"

	"kive/bucket"
	"kive/data"
	"kive/store"
)

const encryptionKeyFile = "kv.key"
const encryptionKeySize = 32

var (
	ensureKeyLstat              = os.Lstat
	encryptionKeyRandRead       = rand.Read
	encryptionKeyFileChmod      = func(f *os.File, mode os.FileMode) error { return f.Chmod(mode) }
	encryptionKeyFileWrite      = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
	encryptionKeyFileClose      = func(f *os.File) error { return f.Close() }
	encryptionKeyReadFile       = os.ReadFile
	secureKeyLstat              = os.Lstat
	secureKeyChmod              = func(path string, mode os.FileMode) error { return os.Chmod(path, mode) }
	hasEncryptedOpenBucketStore = data.OpenBucketStore
	hasEncryptedBeginTx         = func(db store.DB) (store.Tx, error) { return db.Begin(context.Background()) }
	ensureKeyHasEncryptedFn     = HasPersistedEncryptedValuesTx
)

var encryptionKeyCache struct {
	sync.Mutex
	key    []byte
	path   string
	loaded bool
}

// EnsureEncryptionKey creates secrets/kv.key when missing (32-byte AES-256 key).
// If encrypted values already exist in kive.db, a missing key returns ErrEncryptionKeyMissing
// instead of generating a new key that could not decrypt existing secrets.
func EnsureEncryptionKey() error {
	return EnsureEncryptionKeyTx(nil)
}

// EnsureEncryptionKeyTx is like EnsureEncryptionKey but reads encrypted-value state from tx
// when provided. Pass the open init transaction so an uncommitted schema is visible.
func EnsureEncryptionKeyTx(tx store.Tx) error {
	keyPath := path.Join(bucket.SecretLocation, encryptionKeyFile)
	if _, err := ensureKeyLstat(keyPath); err == nil {
		return secureEncryptionKeyFile(keyPath)
	} else if !os.IsNotExist(err) {
		return bucket.UnexpectedError(err)
	}

	hasEncrypted, err := ensureKeyHasEncryptedFn(tx)
	if err != nil {
		return err
	}
	if hasEncrypted {
		return ErrEncryptionKeyMissing
	}

	key := make([]byte, encryptionKeySize)
	if _, err := encryptionKeyRandRead(key); err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := writeEncryptionKeyExclusive(keyPath, key); err != nil {
		return bucket.UnexpectedError(err)
	}
	if err := secureEncryptionKeyFile(keyPath); err != nil {
		return err
	}
	return nil
}

func writeEncryptionKeyExclusive(keyPath string, key []byte) error {
	file, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := encryptionKeyFileChmod(file, 0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(keyPath)
		return err
	}
	n, err := encryptionKeyFileWrite(file, key)
	if err != nil || n != len(key) {
		_ = file.Close()
		_ = os.Remove(keyPath)
		if err != nil {
			return err
		}
		return fmt.Errorf("short write: wrote %d of %d bytes", n, len(key))
	}
	if err := encryptionKeyFileClose(file); err != nil {
		_ = os.Remove(keyPath)
		return err
	}
	return nil
}

func secureEncryptionKeyFile(keyPath string) error {
	info, err := secureKeyLstat(keyPath)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return bucket.UnexpectedError(fmt.Errorf("%s is not a regular file", keyPath))
	}
	if err := secureKeyChmod(keyPath, 0o600); err != nil {
		return bucket.UnexpectedError(err)
	}
	info, err = secureKeyLstat(keyPath)
	if err != nil {
		return bucket.UnexpectedError(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return bucket.UnexpectedError(fmt.Errorf("%s permissions are %04o, want 0600", keyPath, info.Mode().Perm()))
	}
	return nil
}

func loadEncryptionKey() ([]byte, error) {
	encryptionKeyCache.Lock()
	defer encryptionKeyCache.Unlock()

	keyPath := path.Join(bucket.SecretLocation, encryptionKeyFile)
	if encryptionKeyCache.loaded && encryptionKeyCache.path == keyPath {
		if len(encryptionKeyCache.key) != encryptionKeySize {
			return nil, ErrEncryptionKeyMissing
		}
		return encryptionKeyCache.key, nil
	}

	key, err := encryptionKeyReadFile(keyPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrEncryptionKeyMissing
		}
		return nil, bucket.UnexpectedError(err)
	}
	if len(key) != encryptionKeySize {
		return nil, ErrEncryptionKeyMissing
	}

	encryptionKeyCache.key = key
	encryptionKeyCache.path = keyPath
	encryptionKeyCache.loaded = true
	return key, nil
}

// HasPersistedEncryptedValues reports whether kive.db contains a non-deleted
// key_value row whose latest version uses the encrypted value prefix.
func HasPersistedEncryptedValues() (bool, error) {
	return HasPersistedEncryptedValuesTx(nil)
}

// HasPersistedEncryptedValuesTx is like HasPersistedEncryptedValues but reads from tx when provided.
func HasPersistedEncryptedValuesTx(tx store.Tx) (bool, error) {
	if tx != nil {
		return tx.HasEncryptedLatest(encryptedValuePrefix)
	}
	if !data.CatalogReady() {
		return false, nil
	}
	db, err := hasEncryptedOpenBucketStore(true)
	if err != nil {
		return false, err
	}
	defer func() {
		_ = db.Close()
	}()
	stx, err := hasEncryptedBeginTx(db)
	if err != nil {
		return false, bucket.DatabaseError(err)
	}
	defer func() {
		_ = stx.Rollback()
	}()
	return stx.HasEncryptedLatest(encryptedValuePrefix)
}

// ResetEncryptionKeyCacheForTest clears the in-process encryption key cache.
func ResetEncryptionKeyCacheForTest() {
	encryptionKeyCache.Lock()
	encryptionKeyCache.key = nil
	encryptionKeyCache.path = ""
	encryptionKeyCache.loaded = false
	encryptionKeyCache.Unlock()
}
