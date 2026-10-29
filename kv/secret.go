// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package kv

import (
	"fmt"
	"strings"
)

// SecretJobNamespace is the KV namespace for encrypted job secrets.
func SecretJobNamespace(job string) string {
	return fmt.Sprintf("secrets/job/%s", job)
}

// IsSecretNamespace reports whether namespace holds encrypted secrets.
func IsSecretNamespace(namespace string) bool {
	return strings.HasPrefix(namespace, "secrets/job/")
}

// PutSecret encrypts plaintext and stores it under namespace/key.
func (s *Store) PutSecret(namespace, key, plaintext string, ttl int) error {
	encrypted, err := EncryptPlaintext(plaintext)
	if err != nil {
		return err
	}
	s.putValue(namespace, key, encrypted, ttl, false)
	return nil
}

// GetSecret returns decrypted plaintext for an encrypted KV entry.
// version is the same relative offset as Get.
func (s *Store) GetSecret(namespace, key string, version int) (string, error) {
	entry, err := s.Get(namespace, key, version)
	if err != nil {
		return "", err
	}
	return DecryptStoredValue(entry.Value)
}
