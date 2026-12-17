// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/kv"
	"kive/workspace"
)

// stageSecretFiles writes manifest secret files into the job directory.
// A from_job_setting that names another job reads that job's secret.
// A when that does not match removes the file.
func stageSecretFiles(jobDir, job string) error {
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
			return nil
		}
		return err
	}
	return writeSecretFiles(jobDir, job, manifest.Files, readKV, readSecret)
}

func readSecret(namespace, key string) (string, error) {
	store, err := kv.RequireStore()
	if err != nil {
		return "", err
	}
	return store.GetSecret(namespace, key, 0)
}

// resolvedSecretFile is one secret file rule after settings and KV lookup.
// Value includes a trailing newline. Memory rules are not written into the staged tree.
type resolvedSecretFile struct {
	rule  workspace.FileRule
	value string
	write bool
}

func resolveSecretFiles(job string, rules []workspace.FileRule, get func(namespace, key string) (string, error), secret func(namespace, key string) (string, error)) ([]resolvedSecretFile, error) {
	out := make([]resolvedSecretFile, 0)
	for _, rule := range rules {
		if rule.Secret == "" {
			continue
		}
		resolved, err := resolveSecretFile(job, rule, get, secret)
		if err != nil {
			return nil, err
		}
		out = append(out, resolved)
	}
	return out, nil
}

func resolveSecretFile(job string, rule workspace.FileRule, get func(namespace, key string) (string, error), secret func(namespace, key string) (string, error)) (resolvedSecretFile, error) {
	resolved := resolvedSecretFile{rule: rule, write: true}
	if rule.When != nil {
		value, err := get("vars/bucket/job/"+job, rule.When.Setting)
		if err != nil {
			return resolvedSecretFile{}, err
		}
		resolved.write = rule.When.Matches(value)
	}
	if !resolved.write {
		return resolved, nil
	}
	srcJob := job
	if rule.FromJobSetting != "" {
		other, err := get("vars/bucket/job/"+job, rule.FromJobSetting)
		if err != nil {
			return resolvedSecretFile{}, err
		}
		other = strings.TrimSpace(other)
		if other != "" {
			if !safeMakeToken(other) {
				return resolvedSecretFile{}, fmt.Errorf("secret file %s: %s=%q is not a job name", rule.Path, rule.FromJobSetting, other)
			}
			srcJob = other
		}
	}
	value, err := secret(kv.SecretJobNamespace(srcJob), rule.Secret)
	if err != nil {
		return resolvedSecretFile{}, fmt.Errorf("secret file %s: %w", rule.Path, err)
	}
	if !strings.HasSuffix(value, "\n") {
		value += "\n"
	}
	resolved.value = value
	return resolved, nil
}

func writeSecretFiles(jobDir, job string, rules []workspace.FileRule, get func(namespace, key string) (string, error), secret func(namespace, key string) (string, error)) error {
	resolved, err := resolveSecretFiles(job, rules, get, secret)
	if err = injected(err); err != nil {
		return err
	}
	for _, file := range resolved {
		if file.rule.Memory {
			continue
		}
		dest := path.Join(jobDir, file.rule.Path)
		if !file.write {
			if err := os.Remove(dest); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(path.Dir(dest), 0o755); err != nil {
			return err
		}
		// Mode may be 0400 from a prior stage; chmod so WriteFile can truncate.
		mode := secretFileMode(file.rule.Mode)
		_ = os.Chmod(dest, 0o600)
		if err := injected(os.WriteFile(dest, []byte(file.value), mode)); err != nil {
			return err
		}
		if err := injected(os.Chmod(dest, mode)); err != nil {
			return err
		}
	}
	return nil
}

func secretFileMode(mode string) os.FileMode {
	if mode == "" {
		return 0o600
	}
	n, err := strconv.ParseUint(mode, 8, 32)
	if err != nil || n == 0 {
		return 0o600
	}
	return os.FileMode(n)
}
