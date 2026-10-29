// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

func applyJobFileRules(bucketID, job string, rules []workspace.FileRule) ([]string, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	root := bucket.WorkerJobPath(bucketID, job)
	cmds := make([]string, 0, len(rules))
	for _, rule := range rules {
		if rule.Memory {
			continue
		}
		cmd, err := fileRuleCommand(root, rule)
		if err != nil {
			return nil, fmt.Errorf("job %s files %s: %w", job, rule.Path, err)
		}
		if cmd == "" {
			continue
		}
		cmds = append(cmds, cmd)
	}
	return cmds, nil
}

func fileRuleCommand(jobRoot string, rule workspace.FileRule) (string, error) {
	rel, err := workspace.CleanJobRelative(rule.Path)
	if err != nil {
		return "", err
	}
	target := rel
	if !strings.HasPrefix(rel, "/") {
		target = path.Join(jobRoot, rel)
		if target != jobRoot && !strings.HasPrefix(target, jobRoot+"/") {
			return "", fmt.Errorf("path escapes the job directory")
		}
	}
	quoted := shellQuote(target)
	var parts []string
	if rule.Recurse && !rule.Optional {
		parts = append(parts, "mkdir -p "+quoted)
	}
	if rule.UID != nil || rule.GID != nil {
		flag := ""
		if rule.Recurse {
			flag = "-R "
		}
		chown, err := chownCommand(flag, quoted, rule.UID, rule.GID)
		if err != nil {
			return "", err
		}
		if chown != "" {
			parts = append(parts, chown)
		}
	}
	if rule.Mode != "" {
		parts = append(parts, "chmod "+rule.Mode+" "+quoted)
	}
	if rule.SELinux != "" {
		if err := workspace.ValidSELinuxType(rule.SELinux); err != nil {
			return "", err
		}
		flag := ""
		if rule.Recurse {
			flag = "-R "
		}
		parts = append(parts, "if [ -d /sys/fs/selinux ] && command -v chcon >/dev/null; then chcon "+flag+"-t "+rule.SELinux+" -l s0 "+quoted+" || true; fi")
	}
	for _, uid := range rule.Read {
		if err := rootlessCheckUID(uid); err != nil {
			return "", err
		}
		parts = append(parts, accessCheck(quoted, rule.Path, uid, "r", "readable"))
	}
	for _, uid := range rule.Exec {
		if err := rootlessCheckUID(uid); err != nil {
			return "", err
		}
		parts = append(parts, accessCheck(quoted, rule.Path, uid, "x", "executable"))
	}
	if len(parts) == 0 {
		// Rootless chown to uid 0 or 1000 is skipped. The deploy user already
		// owns the file, so a rule with only that owner is done.
		if deployRootless() && rootlessChownAllowed(rule.UID, rule.GID) == nil && (rule.UID != nil || rule.GID != nil) {
			return "", nil
		}
		return "", errors.New("file rule requires uid, gid, mode, selinux, read, or exec")
	}
	cmd := strings.Join(parts, " && ")
	if rule.Optional {
		cmd = "if [ -e " + quoted + " ]; then " + cmd + "; fi"
	}
	return cmd, nil
}

func accessCheck(quoted, display string, uid int, flag, word string) string {
	id := strconv.Itoa(uid)
	fail := " || { echo " + shellQuote(display+" not "+word+" by uid "+id) + " >&2; exit 1; }"
	// Rootless deploy runs as uid 1000. setpriv --clear-groups needs root,
	// so a check for that user is a plain test.
	if deployRootless() && (uid == 0 || uid == 1000) {
		return "test -" + flag + " " + quoted + fail
	}
	return "if command -v setpriv >/dev/null; then setpriv --reuid=" + id + " --regid=" + id + " --clear-groups -- test -" + flag + " " + quoted + fail + "; fi"
}

// chownSpecFn formats a chown owner. Both nil is rejected by chownSpec, and
// fileRuleCommand only calls it when one id is set, so tests replace this to
// exercise the error return.
var chownSpecFn = chownSpec

func chownCommand(flag, quoted string, uid, gid *int) (string, error) {
	if deployRootless() {
		if err := rootlessChownAllowed(uid, gid); err != nil {
			return "", err
		}
		// The deploy user is uid 1000 and already owns the rsynced file.
		// chown as that user fails even when the ids match.
		return "", nil
	}
	if !isZeroUID(uid) && !isZeroUID(gid) {
		owner, err := chownSpecFn(uid, gid)
		if err != nil {
			return "", err
		}
		return "chown " + flag + owner + " " + quoted, nil
	}
	return "chown " + flag + rootlessChownExpr(uid, gid) + " " + quoted, nil
}

// rootlessChownAllowed accepts uid and gid 0 or 1000. Those files stay owned
// by the deploy user. Any other id cannot be applied without root.
func rootlessChownAllowed(uid, gid *int) error {
	if err := rootlessChownID(uid, "uid"); err != nil {
		return err
	}
	return rootlessChownID(gid, "gid")
}

// rootlessCheckUID accepts uid 0 and 1000. setpriv --clear-groups needs root,
// so any other id cannot be checked by the deploy user.
func rootlessCheckUID(uid int) error {
	if !deployRootless() || uid == 0 || uid == 1000 {
		return nil
	}
	return fmt.Errorf("rootless Podman cannot check uid %d", uid)
}

func rootlessChownID(id *int, kind string) error {
	if id == nil || *id == 0 || *id == 1000 {
		return nil
	}
	return fmt.Errorf("rootless Podman cannot chown to %s %d", kind, *id)
}

func isZeroUID(id *int) bool {
	return id != nil && *id == 0
}

// rootlessChownExpr chowns to uid 0 when the process is root, and to the
// current user otherwise. Host scripts that were root-only then belong to
// the deploy user under rootless Podman.
func rootlessChownExpr(uid, gid *int) string {
	rootUser, nowUser := "0", "$(id -u)"
	rootGroup, nowGroup := "0", "$(id -g)"
	if uid != nil && *uid != 0 {
		rootUser = strconv.Itoa(*uid)
		nowUser = rootUser
	}
	if gid != nil && *gid != 0 {
		rootGroup = strconv.Itoa(*gid)
		nowGroup = rootGroup
	}
	switch {
	case uid != nil && gid != nil:
		return `$(if [ "$(id -u)" -eq 0 ]; then echo ` + rootUser + `:` + rootGroup + `; else echo ` + nowUser + `:` + nowGroup + `; fi)`
	case uid != nil:
		return `$(if [ "$(id -u)" -eq 0 ]; then echo 0; else id -u; fi)`
	default:
		return `$(if [ "$(id -u)" -eq 0 ]; then echo :0; else echo :$(id -g); fi)`
	}
}

func chownSpec(uid, gid *int) (string, error) {
	switch {
	case uid != nil && gid != nil:
		return strconv.Itoa(*uid) + ":" + strconv.Itoa(*gid), nil
	case uid != nil:
		return strconv.Itoa(*uid), nil
	case gid != nil:
		return ":" + strconv.Itoa(*gid), nil
	default:
		return "", errors.New("chown requires uid or gid")
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}
