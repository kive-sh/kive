// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
)

const encryptedValuePrefix = "enc:v1:"

var (
	encryptNewCipher = aes.NewCipher
	encryptNewGCM    = cipher.NewGCM
	encryptReadNonce = func(r io.Reader, b []byte) (int, error) { return io.ReadFull(r, b) }
)

var (
	ErrEncryptionKeyMissing = errors.New("secrets/kv.key is missing or invalid")
	ErrNotEncrypted         = errors.New("value is not encrypted")
	ErrDecryptFailed        = errors.New("failed to decrypt kv value")
)

// IsEncryptedValue reports whether a stored value uses the encrypted prefix.
func IsEncryptedValue(value string) bool {
	return strings.HasPrefix(value, encryptedValuePrefix)
}

// EncryptPlaintext encrypts plaintext for storage in key_value.value.
func EncryptPlaintext(plaintext string) (string, error) {
	key, err := loadEncryptionKey()
	if err != nil {
		return "", err
	}

	block, err := encryptNewCipher(key)
	if err != nil {
		return "", fmt.Errorf("aes cipher: %w", err)
	}

	gcm, err := encryptNewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gcm: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := encryptReadNonce(rand.Reader, nonce); err != nil {
		return "", err
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return encryptedValuePrefix + base64.StdEncoding.EncodeToString(ciphertext), nil
}

// DecryptStoredValue decrypts a value previously written by EncryptPlaintext.
func DecryptStoredValue(stored string) (string, error) {
	if !IsEncryptedValue(stored) {
		return "", ErrNotEncrypted
	}

	key, err := loadEncryptionKey()
	if err != nil {
		return "", err
	}

	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, encryptedValuePrefix))
	if err != nil {
		return "", ErrDecryptFailed
	}

	block, err := encryptNewCipher(key)
	if err != nil {
		return "", ErrDecryptFailed
	}

	gcm, err := encryptNewGCM(block)
	if err != nil {
		return "", ErrDecryptFailed
	}

	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize {
		return "", ErrDecryptFailed
	}

	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", ErrDecryptFailed
	}
	return string(plaintext), nil
}
