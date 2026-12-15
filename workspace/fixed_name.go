// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"bytes"
	"fmt"
	"path"

	"kive/bucket"
	"kive/conf"
)

// ValidateJobFixedName ensures a manifest name() matches the job directory.
func ValidateJobFixedName(jobName, fixed string) error {
	if fixed == "" {
		return nil
	}
	if err := ValidateJobName(fixed); err != nil {
		return err
	}
	if fixed != jobName {
		return fmt.Errorf(
			"%w: job declares name(%q) and directory is %q",
			bucket.ErrInvalidJob, fixed, jobName,
		)
	}
	return nil
}

// ManifestFixedNameFromDir reads job.conf or job.conf.bt without transpile and
// returns the value of name(), if any.
func ManifestFixedNameFromDir(jobDir string) (string, error) {
	confPath := path.Join(jobDir, JobConfName)
	confBTPath := path.Join(jobDir, JobConfBTName)

	hasConf := manifestFileExists(confPath)
	hasBT := manifestFileExists(confBTPath)
	if hasConf && hasBT {
		return "", fmt.Errorf(
			"%w: job has both job.conf and job.conf.bt",
			bucket.ErrInvalidJob,
		)
	}
	switch {
	case hasConf:
		data, err := conf.ReadBytes(confPath)
		if err != nil {
			return "", fmt.Errorf("%w:%w", bucket.ErrUnexpectedError, err)
		}
		return ManifestFixedNameFromBytes(confPath, data)
	case hasBT:
		data, err := conf.ReadBytes(confBTPath)
		if err != nil {
			return "", fmt.Errorf("%w:%w", bucket.ErrUnexpectedError, err)
		}
		return ManifestFixedNameFromBytes(confBTPath, data)
	default:
		return "", nil
	}
}

// ManifestFixedNameFromBytes parses name() from manifest bytes without transpile.
// Unquoted .bt placeholders such as [[job_name]]_port_https are masked so the
// scan can read name() before those tokens are replaced. Quoted placeholders
// stay in place, so name("[[job_name]]") is still rejected.
func ManifestFixedNameFromBytes(filePath string, data []byte) (string, error) {
	f, err := conf.Parse(filePath, maskUnquotedTemplateIdents(data))
	if err != nil {
		return "", err
	}
	var fixed string
	for _, stmt := range f.Stmts {
		c, ok := stmt.(*conf.Call)
		if !ok || c.Name != "name" {
			continue
		}
		if fixed != "" {
			return "", conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "duplicate name")
		}
		s, err := conf.SingleStringArg(c, filePath)
		if err != nil {
			return "", err
		}
		if err := ValidateJobName(s); err != nil {
			return "", err
		}
		fixed = s
	}
	return fixed, nil
}

// templateIdentMasks rewrites each placeholder to an identifier of the same
// length so parse positions still match the original file.
var templateIdentMasks = []struct{ from, to string }{
	{KiveGitHashPlaceholder, "__kive_git_hash__"},
	{KiveGitHashPlaceholderAlias, "__kivegithash__"},
	{BucketIDPlaceholder, "__bucket_id__"},
	{JobNamePlaceholder, "__job_name__"},
	{BucketIDPlaceholderAlias, "__bucketid__"},
	{JobIDPlaceholder, "__job_id__"},
	{JobNamePlaceholderAlias, "__jobname__"},
	{JobIDPlaceholderAlias, "__jobid__"},
}

func maskUnquotedTemplateIdents(src []byte) []byte {
	if !bytes.Contains(src, []byte("[[")) {
		return src
	}
	out := make([]byte, 0, len(src))
	i := 0
	for i < len(src) {
		switch src[i] {
		case '#':
			j := i
			for j < len(src) && src[j] != '\n' {
				j++
			}
			out = append(out, src[i:j]...)
			i = j
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				j := i
				for j < len(src) && src[j] != '\n' {
					j++
				}
				out = append(out, src[i:j]...)
				i = j
				continue
			}
			out = append(out, src[i])
			i++
		case '"':
			j := i + 1
			for j < len(src) {
				if src[j] == '\\' && j+1 < len(src) {
					j += 2
					continue
				}
				if src[j] == '"' || src[j] == '\n' {
					if src[j] == '"' {
						j++
					}
					break
				}
				j++
			}
			out = append(out, src[i:j]...)
			i = j
		case '[':
			if to, n, ok := maskedPlaceholder(src[i:]); ok {
				out = append(out, to...)
				i += n
				continue
			}
			out = append(out, src[i])
			i++
		default:
			out = append(out, src[i])
			i++
		}
	}
	return out
}

func maskedPlaceholder(src []byte) (string, int, bool) {
	for _, mask := range templateIdentMasks {
		if bytes.HasPrefix(src, []byte(mask.from)) {
			return mask.to, len(mask.from), true
		}
	}
	return "", 0, false
}
