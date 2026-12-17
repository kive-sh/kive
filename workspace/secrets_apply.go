// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const secretBcryptCost = 12

// readRandom is crypto/rand.Read. Tests replace it to cover the error return.
var readRandom = rand.Read

// ErrSecretWaiting means a copied secret is not in the upstream job yet.
var ErrSecretWaiting = errors.New("secret is waiting on another job")

// ApplySecretSpecs fills missing job secrets and refreshes sha256 digests.
// Existing generated, hex, literal, env, and copied values are left in place
// unless sync or rotate applies. A copy whose upstream secret is still empty
// returns ErrSecretWaiting. Require fails when the key is still empty after
// fill steps.
func ApplySecretSpecs(job string, specs []SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error) (bool, error) {
	return ApplySecretSpecsEnv(job, specs, setting, get, put, os.Getenv)
}

// ApplySecretSpecsEnv is ApplySecretSpecs with an injectable environment lookup.
func ApplySecretSpecsEnv(job string, specs []SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error, env func(string) string) (bool, error) {
	wrote := false
	rotated, err := stageSecretRotations(job, specs, setting, get, put)
	if err != nil {
		return false, err
	}
	if rotated {
		wrote = true
	}
	var waiting error
	for _, spec := range specs {
		changed, err := applySecretSpec(job, spec, setting, get, put, env)
		if err != nil {
			if errors.Is(err, ErrSecretWaiting) {
				waiting = errors.Join(waiting, err)
				continue
			}
			return wrote, err
		}
		if changed {
			wrote = true
		}
	}
	return wrote, waiting
}

func stageSecretRotations(job string, specs []SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error) (bool, error) {
	flags := map[string]struct{}{}
	for _, spec := range specs {
		if spec.Rotate != "" {
			flags[spec.Rotate] = struct{}{}
		}
	}
	wrote := false
	for flag := range flags {
		value, err := get(job, flag)
		if err != nil {
			return wrote, err
		}
		switch strings.TrimSpace(value) {
		case "requested":
			changed, err := rotateFlagSecrets(job, flag, specs, setting, get, put)
			if err != nil {
				return wrote, err
			}
			if changed {
				wrote = true
			}
		case "staged":
			// Digests refresh in applySecretSpec.
		}
	}
	return wrote, nil
}

func secretCopySource(spec SecretSpec, setting func(key string) (string, error)) (string, error) {
	if spec.CopySetting == "" {
		return "", nil
	}
	other, err := setting(spec.CopySetting)
	if err != nil {
		return "", err
	}
	other = strings.TrimSpace(other)
	if other == "" {
		other = spec.CopyDefault
	}
	return other, nil
}

func rotateFlagSecrets(job, flag string, specs []SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error) (bool, error) {
	rotated := map[string]struct{}{}
	wrote := false
	for _, spec := range specs {
		if spec.Rotate != flag {
			continue
		}
		if other, err := secretCopySource(spec, setting); err != nil {
			return wrote, err
		} else if other != "" {
			// Clone jobs sync rotated values from the upstream job.
			continue
		}
		var value string
		var err error
		switch {
		case spec.HasValue:
			value = spec.Value
		case spec.Generate > 0:
			value, err = tokenURLSafe(spec.Generate)
			if err != nil {
				return wrote, err
			}
		case spec.HexBytes > 0:
			buf := make([]byte, spec.HexBytes)
			if _, err := readRandom(buf); err != nil {
				return wrote, err
			}
			value = hex.EncodeToString(buf)
		}
		if value == "" {
			return wrote, fmt.Errorf("secrets: rotate %s produced an empty value", spec.Name)
		}
		if err := put(job, spec.Name, value); err != nil {
			return wrote, err
		}
		rotated[spec.Name] = struct{}{}
		wrote = true
	}
	for _, spec := range specs {
		if other, err := secretCopySource(spec, setting); err != nil {
			return wrote, err
		} else if other != "" {
			continue
		}
		source := spec.SHA256
		if source == "" {
			source = spec.Bcrypt
		}
		if source == "" {
			source = spec.SHA256Once
		}
		if _, ok := rotated[source]; !ok {
			continue
		}
		switch {
		case spec.SHA256 != "":
			digest, err := secretSHA256(job, source, get)
			if err != nil {
				return wrote, err
			}
			if err := put(job, spec.Name, digest); err != nil {
				return wrote, err
			}
			wrote = true
		case spec.Bcrypt != "":
			password, err := get(job, source)
			if err != nil {
				return wrote, err
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(password), secretBcryptCost)
			if err != nil {
				return wrote, err
			}
			if err := put(job, spec.Name, string(hash)); err != nil {
				return wrote, err
			}
			wrote = true
		}
	}
	if len(rotated) == 0 {
		return wrote, nil
	}
	if err := put(job, flag, "staged"); err != nil {
		return wrote, err
	}
	return true, nil
}

func applySecretSpec(job string, spec SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error, env func(string) string) (bool, error) {
	if spec.When != nil {
		value, err := setting(spec.When.Setting)
		if err != nil {
			return false, err
		}
		if !spec.When.Matches(value) {
			return false, nil
		}
	}
	current, err := get(job, spec.Name)
	if err != nil {
		return false, err
	}
	wrote := false
	if spec.CopySetting != "" {
		other, err := setting(spec.CopySetting)
		if err != nil {
			return false, err
		}
		other = strings.TrimSpace(other)
		if other == "" {
			other = spec.CopyDefault
		}
		if other != "" {
			if err := ValidateJobName(other); err != nil {
				return false, fmt.Errorf("secrets: %s copy_setting %s=%q: %w", spec.Name, spec.CopySetting, other, err)
			}
			if strings.TrimSpace(current) == "" || spec.Sync {
				remote, err := get(other, spec.Name)
				if err != nil {
					return false, err
				}
				if strings.TrimSpace(remote) == "" {
					return false, fmt.Errorf("%w: %s/%s", ErrSecretWaiting, other, spec.Name)
				}
				if current != remote {
					if err := put(job, spec.Name, remote); err != nil {
						return false, err
					}
					current = remote
					wrote = true
				}
			}
		}
	}
	if strings.TrimSpace(current) == "" {
		var value string
		switch {
		case spec.HasValue:
			value = spec.Value
		case spec.Generate > 0:
			value, err = tokenURLSafe(spec.Generate)
			if err != nil {
				return false, err
			}
		case spec.HexBytes > 0:
			buf := make([]byte, spec.HexBytes)
			if _, err := readRandom(buf); err != nil {
				return false, err
			}
			value = hex.EncodeToString(buf)
		case spec.FromEnv != "":
			value = strings.TrimSpace(env(spec.FromEnv))
		}
		if value != "" {
			if err := put(job, spec.Name, value); err != nil {
				return false, err
			}
			current = value
			wrote = true
		}
	}
	if spec.SHA256 != "" {
		digest, err := secretSHA256(job, spec.SHA256, get)
		if err != nil {
			return wrote, err
		}
		if current != digest {
			if err := put(job, spec.Name, digest); err != nil {
				return wrote, err
			}
			current = digest
			wrote = true
		}
	}
	if spec.SHA256Once != "" && strings.TrimSpace(current) == "" {
		digest, err := secretSHA256(job, spec.SHA256Once, get)
		if err != nil {
			return wrote, err
		}
		if err := put(job, spec.Name, digest); err != nil {
			return wrote, err
		}
		current = digest
		wrote = true
	}
	if spec.Bcrypt != "" && strings.TrimSpace(current) == "" {
		source, err := get(job, spec.Bcrypt)
		if err != nil {
			return wrote, err
		}
		if strings.TrimSpace(source) == "" {
			if spec.CopySetting != "" {
				return wrote, fmt.Errorf("%w: %s", ErrSecretWaiting, spec.Bcrypt)
			}
			return wrote, fmt.Errorf("secrets: %s requires %s", spec.Name, spec.Bcrypt)
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(source), secretBcryptCost)
		if err != nil {
			return wrote, err
		}
		if err := put(job, spec.Name, string(hash)); err != nil {
			return wrote, err
		}
		current = string(hash)
		wrote = true
	}
	if spec.Require && strings.TrimSpace(current) == "" {
		return wrote, fmt.Errorf("secrets: %s is required", spec.Name)
	}
	return wrote, nil
}

func secretSHA256(job, key string, get func(job, key string) (string, error)) (string, error) {
	source, err := get(job, key)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(source) == "" {
		return "", fmt.Errorf("secrets: digest requires %s", key)
	}
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:]), nil
}

// RequestSecretRotation sets each distinct rotate(...) flag to "requested".
// Already requested or staged flags are left alone.
func RequestSecretRotation(job string, specs []SecretSpec, get func(job, key string) (string, error), put func(job, key, value string) error) (bool, error) {
	flags := secretRotateFlags(specs)
	if len(flags) == 0 {
		return false, fmt.Errorf("secrets: job %s has no rotate(...) secrets", job)
	}
	wrote := false
	for _, flag := range flags {
		value, err := get(job, flag)
		if err != nil {
			return wrote, err
		}
		switch strings.TrimSpace(value) {
		case "requested", "staged":
			continue
		}
		if err := put(job, flag, "requested"); err != nil {
			return wrote, err
		}
		wrote = true
	}
	return wrote, nil
}

// FinishSecretRotations commits staged rotate(...) flags after the new secrets
// are live: refreshes sha256_once applied digests and clears the rotate flag.
// No-op when no flag is staged. Jobs that only copy
// rotated secrets (copy_setting) skip finish so the upstream job owns it.
func FinishSecretRotations(job string, specs []SecretSpec, setting func(key string) (string, error), get func(job, key string) (string, error), put func(job, key, value string) error, del func(job, key string) error) (bool, error) {
	flags := secretRotateFlags(specs)
	wrote := false
	for _, flag := range flags {
		value, err := get(job, flag)
		if err != nil {
			return wrote, err
		}
		if strings.TrimSpace(value) != "staged" {
			continue
		}
		rotated := map[string]struct{}{}
		for _, spec := range specs {
			if spec.Rotate != flag {
				continue
			}
			if other, err := secretCopySource(spec, setting); err != nil {
				return wrote, err
			} else if other != "" {
				continue
			}
			rotated[spec.Name] = struct{}{}
		}
		if len(rotated) == 0 {
			continue
		}
		for _, spec := range specs {
			if spec.SHA256Once == "" {
				continue
			}
			if _, ok := rotated[spec.SHA256Once]; !ok {
				continue
			}
			digest, err := secretSHA256(job, spec.SHA256Once, get)
			if err != nil {
				return wrote, err
			}
			if err := put(job, spec.Name, digest); err != nil {
				return wrote, err
			}
			wrote = true
		}
		if err := del(job, flag); err != nil {
			return wrote, err
		}
		wrote = true
	}
	return wrote, nil
}

func secretRotateFlags(specs []SecretSpec) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, spec := range specs {
		flag := strings.TrimSpace(spec.Rotate)
		if flag == "" {
			continue
		}
		if _, ok := seen[flag]; ok {
			continue
		}
		seen[flag] = struct{}{}
		out = append(out, flag)
	}
	return out
}

func tokenURLSafe(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := readRandom(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
