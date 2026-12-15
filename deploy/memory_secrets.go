// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

const memorySecretLog = "stage memory secrets"

func memoryFileRules(rules []workspace.FileRule) []workspace.FileRule {
	var out []workspace.FileRule
	for _, rule := range rules {
		if rule.Memory && rule.Secret != "" {
			out = append(out, rule)
		}
	}
	return out
}

// memorySecretCommand encrypts memory secrets into the worker credstore.
// The command carries a base64 payload. Log memorySecretLog instead.
// An existing blob is left in place when it decrypts to the same bytes.
func memorySecretCommand(bucketID, job string, files []resolvedSecretFile) (string, error) {
	var memory []resolvedSecretFile
	for _, file := range files {
		if file.rule.Memory {
			memory = append(memory, file)
		}
	}
	if len(memory) == 0 {
		return "", nil
	}
	var writes, removes []resolvedSecretFile
	for _, file := range memory {
		if _, err := memorySecretRel(file.rule.Path); err != nil {
			return "", err
		}
		if file.write {
			writes = append(writes, file)
			continue
		}
		removes = append(removes, file)
	}
	runDir := shellQuote(path.Join(bucket.WorkerJobPath(bucketID, job), "run"))
	var lines []string
	lines = append(lines, "if mountpoint -q "+runDir+"; then umount -l "+runDir+" || true; fi")
	for _, file := range removes {
		lines = append(lines, "rm -f "+shellQuote(memoryBlobPath(bucketID, job, path.Base(file.rule.Path))))
	}
	if len(writes) == 0 {
		return strings.Join(lines, "\n"), nil
	}
	lines = append([]string{
		"command -v systemd-creds >/dev/null 2>&1 || { echo 'systemd-creds is required for memory secrets' >&2; exit 1; }",
		"install -d -m 0700 " + shellQuote(bucket.WorkerCredstorePath(bucketID, job)),
	}, lines...)
	var body []string
	body = append(body, "umask 077", "work=$(mktemp -d) || exit 1", "trap 'rm -rf \"$work\"' EXIT")
	for i, file := range writes {
		base := path.Base(file.rule.Path)
		blob := memoryBlobPath(bucketID, job, base)
		id := memoryCredID(bucketID, job, base)
		payload := base64.StdEncoding.EncodeToString([]byte(file.value))
		plain := fmt.Sprintf(`"$work/p%d"`, i)
		body = append(body, fmt.Sprintf("printf '%%s' '%s' | base64 -d > %s", payload, plain))
		decryptKey, encryptKey := systemdCredsKeyArgs()
		body = append(body, fmt.Sprintf(
			"if [ -f %s ] && systemd-creds decrypt --newline=no %s--name=%s %s - 2>/dev/null | cmp -s - %s; then :; else systemd-creds encrypt --name=%s %s %s %s && chmod 0400 %s && mv -f %s %s; fi",
			shellQuote(blob), decryptKey, shellQuote(id), shellQuote(blob), plain,
			shellQuote(id), encryptKey, plain, shellQuote(blob+".tmp"),
			shellQuote(blob+".tmp"), shellQuote(blob+".tmp"), shellQuote(blob),
		))
	}
	lines = append(lines, "(\n"+strings.Join(body, "\n")+"\n)")
	return strings.Join(lines, "\n"), nil
}

// systemdCredsKeyArgs selects the key the Quadlet unit can decrypt.
// A system unit uses the host key. A user unit (rootless Podman) can decrypt
// only a user-scoped credential. The decrypt prefix includes a trailing space
// when set so the rootful command stays "decrypt --newline=no --name=".
func systemdCredsKeyArgs() (decryptPrefix, encryptArgs string) {
	if deployRootless() {
		return "--user ", "--user"
	}
	return "", "--with-key=host"
}

func memoryBlobPath(bucketID, job, name string) string {
	return path.Join(bucket.WorkerCredstorePath(bucketID, job), name)
}

func memoryCredID(bucketID, job, name string) string {
	return bucketID + "-" + job + "-" + name
}

// activeMemoryRules returns memory secrets whose when matches.
// get is read for the when setting only. The secret value is not read.
func activeMemoryRules(job string, rules []workspace.FileRule, get func(namespace, key string) (string, error)) ([]workspace.FileRule, error) {
	var out []workspace.FileRule
	for _, rule := range rules {
		if !rule.Memory || rule.Secret == "" {
			continue
		}
		if rule.When != nil {
			value, err := get("vars/bucket/job/"+job, rule.When.Setting)
			if err != nil {
				return nil, err
			}
			if !rule.When.Matches(value) {
				continue
			}
		}
		out = append(out, rule)
	}
	return out, nil
}

func memorySecretRel(rel string) (string, error) {
	cleaned := path.Clean(rel)
	rest, ok := strings.CutPrefix(cleaned, "run/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return "", fmt.Errorf("memory secret path %q must be run/<name>", rel)
	}
	return cleaned, nil
}

func secretFileModeString(mode string) string {
	if mode == "" {
		return "0600"
	}
	return mode
}

// memorySecretDigests maps each written memory secret path to the sha256 of its file bytes.
func memorySecretDigests(job string, rules []workspace.FileRule, get func(namespace, key string) (string, error), secret func(namespace, key string) (string, error)) (map[string]string, error) {
	files, err := resolveSecretFiles(job, rules, get, secret)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, file := range files {
		if !file.rule.Memory || !file.write {
			continue
		}
		sum := sha256.Sum256([]byte(file.value))
		out[file.rule.Path] = hex.EncodeToString(sum[:])
	}
	return out, nil
}
