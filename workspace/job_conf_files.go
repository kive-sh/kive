// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"kive/bucket"
	"kive/conf"
)

func applyManifestFilesBlock(m *Manifest, filePath string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "files block must not have an identifier")
	}
	if len(m.Files) > 0 {
		return conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "duplicate files block")
	}
	seen := map[string]struct{}{}
	for _, stmt := range b.Body {
		cb, ok := stmt.(*conf.Block)
		if !ok {
			return conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"files body only allows path blocks").
				WithHint(`certs { uid(99); gid(99); recurse(true); };`)
		}
		rule, err := parseFileRuleBlock(filePath, cb)
		if err != nil {
			return err
		}
		if _, ok := seen[rule.Path]; ok {
			return conf.Err(filePath, cb.NamePos.Line, cb.NamePos.Column,
				fmt.Sprintf("duplicate files path %q", rule.Path))
		}
		seen[rule.Path] = struct{}{}
		m.Files = append(m.Files, rule)
	}
	return nil
}

func parseFileRuleBlock(filePath string, b *conf.Block) (FileRule, error) {
	rule := FileRule{Path: b.Name}
	known := []string{"path", "uid", "gid", "mode", "recurse", "optional", "selinux", "read", "exec", "secret", "from_job_setting", "memory"}
	var sawUID, sawGID, sawMode, sawSELinux, sawAccess, sawSecret, sawMemory bool
	for _, stmt := range b.Body {
		if block, ok := stmt.(*conf.Block); ok {
			if block.Name != "when" {
				return FileRule{}, conf.Err(filePath, block.NamePos.Line, block.NamePos.Column,
					"file rule body only allows calls and when")
			}
			if rule.When != nil {
				return FileRule{}, conf.Err(filePath, block.NamePos.Line, block.NamePos.Column, "file rule allows one when")
			}
			when, err := parseHealthCheckWhenBlock(filePath, block)
			if err != nil {
				return FileRule{}, err
			}
			rule.When = when
			continue
		}
		c, ok := stmt.(*conf.Call)
		if !ok {
			return FileRule{}, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"file rule body only allows calls and when")
		}
		switch c.Name {
		case "path":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			rule.Path = s
		case "uid":
			n, err := conf.SingleIntArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if n < 0 {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "uid must be >= 0")
			}
			rule.UID = &n
			sawUID = true
		case "gid":
			n, err := conf.SingleIntArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if n < 0 {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "gid must be >= 0")
			}
			rule.GID = &n
			sawGID = true
		case "mode":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if err := validateFileMode(s); err != nil {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, err.Error()).
					WithHint(`mode("0640")`)
			}
			rule.Mode = s
			sawMode = true
		case "recurse":
			v, err := conf.SingleBoolArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			rule.Recurse = v
		case "optional":
			v, err := conf.SingleBoolArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			rule.Optional = v
		case "read", "exec":
			n, err := conf.SingleIntArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if n < 0 {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, c.Name+" uid must be >= 0")
			}
			if c.Name == "read" {
				rule.Read = append(rule.Read, n)
			} else {
				rule.Exec = append(rule.Exec, n)
			}
			sawAccess = true
		case "selinux":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if err := ValidSELinuxType(s); err != nil {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, err.Error()).
					WithHint(`selinux("container_file_t")`)
			}
			rule.SELinux = s
			sawSELinux = true
		case "secret":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if !validSecretKey(s) {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "secret must be a key name").
					WithHint(`secret("admin_password")`)
			}
			rule.Secret = s
			sawSecret = true
		case "from_job_setting":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			if !manifestToken(s) {
				return FileRule{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "from_job_setting must name a job setting").
					WithHint(`from_job_setting("master_job")`)
			}
			rule.FromJobSetting = s
		case "memory":
			v, err := conf.SingleBoolArg(c, filePath)
			if err != nil {
				return FileRule{}, err
			}
			rule.Memory = v
			sawMemory = true
		default:
			return FileRule{}, conf.UnknownSetting(filePath, c.NamePos, c.Name, known)
		}
	}
	cleaned, err := cleanJobRelativePath(rule.Path)
	if err != nil {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, err.Error())
	}
	rule.Path = cleaned
	if rule.FromJobSetting != "" && rule.Secret == "" {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "from_job_setting requires secret(...)")
	}
	if rule.When != nil && rule.Secret == "" {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "when requires secret(...)")
	}
	if rule.Secret != "" && rule.Recurse {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secret cannot recurse")
	}
	if rule.Secret != "" && strings.HasPrefix(rule.Path, "/") {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secret path must stay in the job directory")
	}
	// run/ is never synced, so a secret there can only arrive as a memory secret.
	if inRunDir(rule.Path) {
		if rule.Secret == "" {
			return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
				"run/ is not synced; a run/<name> rule needs secret(...)").
				WithHint(`path("run/admin_password"); secret("admin_password");`)
		}
		if sawMemory && !rule.Memory {
			return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
				"run/ is not synced; a run/<name> secret cannot set memory(false)").
				WithHint(`path("admin_password"); secret("admin_password");`)
		}
		rule.Memory = true
	}
	if rule.Memory && rule.Secret == "" {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "memory requires secret(...)").
			WithHint(`secret("admin_password"); memory(true);`)
	}
	if rule.Memory {
		if err := validateMemorySecretPath(rule.Path); err != nil {
			return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, err.Error()).
				WithHint(`path("run/admin_password"); memory(true);`)
		}
	}
	if !sawUID && !sawGID && !sawMode && !sawSELinux && !sawAccess && !sawSecret {
		return FileRule{}, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
			"file rule requires uid, gid, mode, selinux, read, exec, or secret")
	}
	return rule, nil
}

func inRunDir(p string) bool {
	return p == "run" || strings.HasPrefix(p, "run/")
}

func validateMemorySecretPath(p string) error {
	rest, ok := strings.CutPrefix(p, "run/")
	if !ok || rest == "" || strings.Contains(rest, "/") {
		return fmt.Errorf("memory secret path must be run/<name>")
	}
	return nil
}

// ValidateMemorySecretDelivery rejects memory secrets that the Quadlet unit
// cannot install. A memory secret needs the generated job.kube, which means
// a kube block and no shipped *.kube or *.kube.tpl.
func ValidateMemorySecretDelivery(jobDir, jobName string, m Manifest) error {
	if !manifestHasMemorySecret(m) {
		return nil
	}
	if m.Kube == nil {
		return fmt.Errorf("%w: job %s memory secrets require a kube block (files path %s)", bucket.ErrInvalidJob, jobName, firstMemorySecretPath(m))
	}
	for _, pattern := range []string{"*.kube", "*.kube.tpl"} {
		matches, err := filepath.Glob(path.Join(jobDir, pattern))
		if err != nil {
			return fmt.Errorf("%w: job %s: %v", bucket.ErrInvalidJob, jobName, err)
		}
		if len(matches) > 0 {
			return fmt.Errorf("%w: job %s memory secrets require the generated job.kube; remove %s", bucket.ErrInvalidJob, jobName, path.Base(matches[0]))
		}
	}
	return nil
}

func manifestHasMemorySecret(m Manifest) bool {
	return firstMemorySecretPath(m) != ""
}

func firstMemorySecretPath(m Manifest) string {
	for _, rule := range m.Files {
		if rule.Memory {
			return rule.Path
		}
	}
	return ""
}

func validSecretKey(key string) bool {
	if key == "" || len(key) > 64 {
		return false
	}
	for _, r := range key {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

// ValidSELinuxType reports whether selinux is a single SELinux type name.
func ValidSELinuxType(selinux string) error {
	if selinux == "" || len(selinux) > 64 {
		return fmt.Errorf("selinux type must be a name such as container_file_t")
	}
	for _, r := range selinux {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return fmt.Errorf("selinux type must be a name such as container_file_t")
		}
	}
	return nil
}

func validateFileMode(mode string) error {
	if len(mode) < 3 || len(mode) > 4 || mode[0] != '0' {
		return fmt.Errorf("mode must be an octal string such as 0640")
	}
	for _, r := range mode[1:] {
		if r < '0' || r > '7' {
			return fmt.Errorf("mode must be an octal string such as 0640")
		}
	}
	return nil
}

// CleanJobRelative returns p relative to a job directory.
func CleanJobRelative(p string) (string, error) {
	return cleanJobRelativePath(p)
}

// cleanSlashPath is path.Clean. Tests replace it to cover the stay-inside
// check: a ".." segment is rejected before Clean, so Clean never yields "." or "..".
var cleanSlashPath = path.Clean

// matchPattern is regexp.MatchString. Tests replace it to cover the error
// return after the pattern has already been compiled.
var matchPattern = regexp.MatchString

func cleanJobRelativePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "." {
		return "", fmt.Errorf("file path is required")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("file path must not contain a parent directory segment")
		}
	}
	cleaned := cleanSlashPath(p)
	if strings.HasPrefix(p, "/") {
		if cleaned == "/" || cleaned == "." {
			return "", fmt.Errorf("file path must name a file or directory")
		}
		return cleaned, nil
	}
	if cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", fmt.Errorf("file path must stay inside the job directory")
	}
	return cleaned, nil
}

func emitFilesBlock(m Manifest) *conf.Block {
	if len(m.Files) == 0 {
		return nil
	}
	out := &conf.Block{Name: "files"}
	for _, rule := range m.Files {
		name := rule.Path
		if strings.ContainsAny(name, "./") {
			name = "file"
		}
		b := &conf.Block{Name: name}
		if name == "file" {
			b.Body = append(b.Body, conf.CallStmt("path", rule.Path))
		}
		if rule.UID != nil {
			b.Body = append(b.Body, conf.CallStmtInt("uid", *rule.UID))
		}
		if rule.GID != nil {
			b.Body = append(b.Body, conf.CallStmtInt("gid", *rule.GID))
		}
		if rule.Mode != "" {
			b.Body = append(b.Body, conf.CallStmt("mode", rule.Mode))
		}
		if rule.Recurse {
			b.Body = append(b.Body, conf.CallStmtBool("recurse", true))
		}
		if rule.Optional {
			b.Body = append(b.Body, conf.CallStmtBool("optional", true))
		}
		if rule.SELinux != "" {
			b.Body = append(b.Body, conf.CallStmt("selinux", rule.SELinux))
		}
		for _, uid := range rule.Read {
			b.Body = append(b.Body, conf.CallStmtInt("read", uid))
		}
		for _, uid := range rule.Exec {
			b.Body = append(b.Body, conf.CallStmtInt("exec", uid))
		}
		if rule.Secret != "" {
			b.Body = append(b.Body, conf.CallStmt("secret", rule.Secret))
		}
		if rule.FromJobSetting != "" {
			b.Body = append(b.Body, conf.CallStmt("from_job_setting", rule.FromJobSetting))
		}
		if rule.Memory {
			b.Body = append(b.Body, conf.CallStmtBool("memory", true))
		}
		if rule.When != nil {
			when := &conf.Block{Name: "when"}
			args := append([]string{rule.When.Setting}, rule.When.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
			b.Body = append(b.Body, when)
		}
		out.Body = append(out.Body, b)
	}
	return out
}
