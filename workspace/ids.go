// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"crypto/sha256"
	"strings"
)

const (
	publicIDLen      = 6
	publicIDAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
)

// StableJobID derives a deterministic 6-character [0-9a-z] id from arbitrary input.
func StableJobID(value string) string {
	sum := sha256.Sum256([]byte(value))
	var b strings.Builder
	b.Grow(publicIDLen)
	for i := 0; i < publicIDLen; i++ {
		b.WriteByte(publicIDAlphabet[int(sum[i])%len(publicIDAlphabet)])
	}
	return b.String()
}
