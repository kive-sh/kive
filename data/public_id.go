// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"kive/store"
	"strings"
)

const (
	PublicIDLen      = 6
	publicIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	publicIDMaxTries = 64

	PublicIDKindBucket     = "bucket"
	PublicIDKindWorker     = "worker"
	PublicIDKindJob        = "job"
	PublicIDKindAllocation = "allocation"
	PublicIDBucketKey      = "bucket"
)

// IsPublicID reports whether s is a catalog public id (exactly 6 chars [0-9a-z]).
func IsPublicID(s string) bool {
	if len(s) != PublicIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') {
			return false
		}
	}
	return true
}

// AllocationPublicIDSeed is the MintUniquePublicID base for a job allocation on a worker.
func AllocationPublicIDSeed(jobName, workerIP string) string {
	return jobName + "|" + workerIP
}

// PublicIDFromString derives a stable 6-character [0-9a-z] id from any string.
func PublicIDFromString(s string) string {
	sum := sha256.Sum256([]byte(s))
	var b strings.Builder
	b.Grow(PublicIDLen)
	for i := 0; i < PublicIDLen; i++ {
		b.WriteByte(publicIDAlphabet[int(sum[i])%len(publicIDAlphabet)])
	}
	return b.String()
}

// NewPublicID returns a random 6-character [0-9a-z] catalog id.
func NewPublicID() (string, error) {
	var raw [PublicIDLen]byte
	if _, err := readPublicIDEntropy(raw[:]); err != nil {
		return "", fmt.Errorf("generate public id: %w", err)
	}
	var b strings.Builder
	b.Grow(PublicIDLen)
	for i := 0; i < PublicIDLen; i++ {
		b.WriteByte(publicIDAlphabet[int(raw[i])%len(publicIDAlphabet)])
	}
	return b.String(), nil
}

// MintUniquePublicID tries candidates until accept returns nil.
// The first candidate is base (if non-empty); then NewPublicID; then salted hashes of base.
func MintUniquePublicID(base string, accept func(id string) error) (string, error) {
	try := func(id string) (string, bool, error) {
		if !acceptPublicID(id) {
			return "", false, nil
		}
		err := accept(id)
		if err == nil {
			return id, true, nil
		}
		if isUniqueConflict(err) {
			return "", false, nil
		}
		return "", false, err
	}

	if base != "" {
		if id, ok, err := try(PublicIDFromString(base)); err != nil {
			return "", err
		} else if ok {
			return id, nil
		}
	}

	for i := 0; i < publicIDMaxTries; i++ {
		var candidate string
		if base != "" {
			candidate = PublicIDFromString(fmt.Sprintf("%s:%d", base, i+1))
		} else {
			var err error
			candidate, err = NewPublicID()
			if err != nil {
				return "", err
			}
		}
		if id, ok, err := try(candidate); err != nil {
			return "", err
		} else if ok {
			return id, nil
		}
	}
	return "", fmt.Errorf("exhausted public id candidates")
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, store.ErrConflict) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "constraint")
}

// WorkerPublicIDSeed is the MintUniquePublicID base for a worker host.
func WorkerPublicIDSeed(bucketID, host string) string {
	return bucketID + "|" + host
}

// JobPublicIDSeed is the MintUniquePublicID base for a job name.
func JobPublicIDSeed(bucketID, jobName string) string {
	return bucketID + "|" + jobName
}

// AllocationPublicIDKey is the public_id natural_key for a job on a worker.
func AllocationPublicIDKey(jobName, workerIP string) string {
	return jobName + "|" + workerIP
}

// LookupPublicID returns the stored id for kind+key, or "" when missing.
func LookupPublicID(tx store.Tx, kind, naturalKey string) (string, error) {
	return tx.LookupPublicID(kind, naturalKey)
}

// DeletePublicID removes one public_id row. Missing rows are ignored.
func DeletePublicID(tx store.Tx, kind, naturalKey string) error {
	return tx.DeletePublicID(kind, naturalKey)
}

// EnsurePublicID returns the stored id for kind+key, minting and inserting when missing.
func EnsurePublicID(tx store.Tx, kind, naturalKey, seed string) (string, error) {
	id, err := LookupPublicID(tx, kind, naturalKey)
	if err != nil {
		return "", err
	}
	if id != "" {
		return id, nil
	}

	var existing string
	minted, err := MintUniquePublicID(seed, func(candidate string) error {
		err := insertPublicID(tx, kind, naturalKey, candidate)
		if err != nil && isUniqueConflict(err) {
			// A concurrent writer may have inserted this natural_key first.
			if id, lerr := LookupPublicID(tx, kind, naturalKey); lerr == nil && id != "" {
				existing = id
				return nil
			}
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if existing != "" {
		return existing, nil
	}
	return minted, nil
}

func insertPublicID(tx store.Tx, kind, naturalKey, id string) error {
	return tx.InsertPublicID(kind, naturalKey, id)
}

// LookupNaturalKey returns the stored natural_key for kind+public_id, or "" when missing.
func LookupNaturalKey(tx store.Tx, kind, publicID string) (string, error) {
	return tx.LookupNaturalKey(kind, publicID)
}

// PublicIDRecord is one public_id row.
type PublicIDRecord = store.PublicIDRecord

// ListPublicIDs returns all public_id rows for kind, ordered by natural_key.
func ListPublicIDs(tx store.Tx, kind string) ([]PublicIDRecord, error) {
	return tx.ListPublicIDs(kind)
}

// SplitAllocationKey parses job|workerIP from an allocation natural_key.
func SplitAllocationKey(naturalKey string) (job, workerIP string, ok bool) {
	job, workerIP, ok = strings.Cut(naturalKey, "|")
	if !ok || job == "" || workerIP == "" {
		return "", "", false
	}
	return job, workerIP, true
}

// AllocationPairByID returns the job and worker for an allocation public id.
func AllocationPairByID(tx store.Tx, allocID string) (job, workerIP string, err error) {
	key, err := LookupNaturalKey(tx, PublicIDKindAllocation, allocID)
	if err != nil {
		return "", "", err
	}
	if key == "" {
		return "", "", sql.ErrNoRows
	}
	job, workerIP, ok := SplitAllocationKey(key)
	if !ok {
		return "", "", sql.ErrNoRows
	}
	return job, workerIP, nil
}
