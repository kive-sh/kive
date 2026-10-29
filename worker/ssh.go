// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kive/bucket"
)

const (
	defaultSSHUser          = "agent"
	defaultSSHTimeoutSecs   = 300
	defaultSSHConnectSecs   = 15
	serverAliveIntervalSecs = 15
)

// ValidateSSHConfig checks kive.conf SSH settings and that the private key file exists.
func ValidateSSHConfig() error {
	_, _, _, err := sshSettingsFromConf()
	return err
}

// sshSettings applies defaults and validates SSH configuration for remote execution.
func sshSettings(conf bucket.KiveConf) (user string, keyHostPath string, useSudo bool, err error) {
	user = strings.TrimSpace(conf.SSHUser)
	if user == "" {
		user = defaultSSHUser
	}

	keyHostPath, keyName, err := bucket.SSHKeyHostPath(conf.SSHKeyFile)
	if err != nil {
		return "", "", false, err
	}

	info, statErr := os.Stat(keyHostPath)
	if statErr != nil {
		return "", "", false, sshKeyError(keyName, keyHostPath, statErr)
	}
	if info.IsDir() {
		return "", "", false, fmt.Errorf("SSH private key path %s is a directory; ssh_key in kive.conf must point to a file", secretKeyDisplayPath(keyHostPath))
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", "", false, fmt.Errorf(
			"SSH private key %s has mode %o; chmod 600 %s",
			secretKeyDisplayPath(keyHostPath),
			perm,
			secretKeyDisplayPath(keyHostPath),
		)
	}

	return user, keyHostPath, conf.UseSUDO, nil
}

func sshKeyError(keyName, keyHostPath string, statErr error) error {
	displayPath := secretKeyDisplayPath(keyHostPath)
	if os.IsNotExist(statErr) {
		return fmt.Errorf(
			"SSH private key not found at %s (ssh { key(%q); } in kive.conf); copy your worker private key to %s",
			displayPath,
			keyName,
			displayPath,
		)
	}
	return fmt.Errorf("SSH private key %s (ssh.key in kive.conf): %w", displayPath, statErr)
}

func secretKeyDisplayPath(keyHostPath string) string {
	rel, err := filepath.Rel(bucket.Location, keyHostPath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return keyHostPath
	}
	return rel
}

// EnsureSSHStateDir creates the short ControlPath directory for per-worker mux sockets.
// Sockets live under /tmp/kive-ssh (not bucket/tmp/ssh): sockaddr_un.sun_path is ~104
// bytes on macOS, and OpenSSH appends a ~17-char random suffix when binding the listener.
func EnsureSSHStateDir() error {
	return os.MkdirAll(sshControlDir(), 0o700)
}

// SSHClientArgs returns ssh(1) arguments shared by worker commands and rsync --rsh.
// workerIP selects a dedicated control socket path so parallel rsync does not race on ControlMaster.
func SSHClientArgs(keyPath, workerIP string) []string {
	controlPath := controlSocketPath(workerIP)
	strict := "yes"
	port := 22
	if conf, err := bucket.GetKiveConf(); err == nil && bucket.KiveConfExists() {
		if s, err := conf.SSHStrictHostKeyChecking(); err == nil {
			strict = s
		}
		if conf.SSHPort > 0 {
			port = conf.SSHPort
		}
	}

	args := []string{
		"-o", "StrictHostKeyChecking=" + strict,
		"-o", "UserKnownHostsFile=" + KnownHostsPath(),
		"-o", "GlobalKnownHostsFile=/dev/null",
		"-o", "LogLevel=ERROR",
		"-o", "BatchMode=yes",
		"-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no",
		"-o", "PreferredAuthentications=publickey",
		"-o", "KexAlgorithms=curve25519-sha256,curve25519-sha256@libssh.org,diffie-hellman-group-exchange-sha256",
		"-o", "Ciphers=chacha20-poly1305@openssh.com,aes256-gcm@openssh.com,aes128-gcm@openssh.com",
		"-o", "MACs=hmac-sha2-512-etm@openssh.com,hmac-sha2-256-etm@openssh.com,umac-128-etm@openssh.com",
		"-o", "HostKeyAlgorithms=ssh-ed25519,ecdsa-sha2-nistp256,rsa-sha2-512,rsa-sha2-256",
		"-o", fmt.Sprintf("ConnectTimeout=%d", defaultSSHConnectSecs),
		// Unanswered probes drop the session after interval * count. That
		// window matches the remote command timeout so a quiet pull or
		// checkpoint is not cut off at 45s (exit 255) while the command
		// is still allowed to run.
		"-o", fmt.Sprintf("ServerAliveInterval=%d", serverAliveIntervalSecs),
		"-o", fmt.Sprintf("ServerAliveCountMax=%d", serverAliveCountMax()),
		"-o", "IdentitiesOnly=yes",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath=" + controlPath,
		"-o", "ControlPersist=60",
		"-i", keyPath,
	}
	if port != 22 {
		args = append([]string{"-p", strconv.Itoa(port)}, args...)
	}
	return args
}

func sshControlDir() string {
	// Fixed short root — os.TempDir() on macOS is often /var/folders/.../T and eats the budget.
	return filepath.Join("/tmp", "kive-ssh")
}

// DropSSHControl removes the ControlMaster socket for workerIP.
// A reboot leaves that master dead; the next session has to dial again.
func DropSSHControl(workerIP string) {
	workerIP = strings.TrimSpace(workerIP)
	if workerIP == "" {
		return
	}
	_ = os.Remove(controlSocketPath(workerIP))
}

// controlSocketPath returns a short absolute ControlPath unique to this bucket + worker.
func controlSocketPath(workerIP string) string {
	sum := sha256.Sum256([]byte(bucket.Location + "\x00" + workerIP))
	return filepath.Join(sshControlDir(), hex.EncodeToString(sum[:8]))
}

// shellQuote wraps a value for a single-quoted POSIX shell argument.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func sshTarget(user, workerIP string) string {
	host := workerIP
	if parsed := net.ParseIP(workerIP); parsed != nil && parsed.To4() == nil {
		host = "[" + workerIP + "]"
	}
	return user + "@" + host
}

// rootlessRuntimeEnv exports the user runtime dir so systemctl --user and
// rootless Podman can reach the user bus from a non-login SSH command.
const rootlessRuntimeEnv = `export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; `

// remoteShellCommand is the remote command that reads a bash script from stdin.
func remoteShellCommand(useSudo bool) string {
	parts := []string{fmt.Sprintf("timeout %d", defaultSSHTimeoutSecs)}
	if useSudo {
		parts = append(parts, "sudo", "-E", "bash", "-s")
		return strings.Join(parts, " ")
	}
	parts = append(parts, "bash", "-c", shellQuote(rootlessRuntimeEnv+"exec bash -s"))
	return strings.Join(parts, " ")
}

// wrapRemoteCommand runs command on the worker. Rootless Podman needs
// XDG_RUNTIME_DIR even for a one-shot systemctl --user probe.
func wrapRemoteCommand(command string, useSudo bool) string {
	if useSudo {
		return fmt.Sprintf("sudo -E bash -lc %s", shellQuote(command))
	}
	return fmt.Sprintf("bash -lc %s", shellQuote(rootlessRuntimeEnv+command))
}

func ensureCommandScript(hostScriptPath string) error {
	info, err := os.Stat(hostScriptPath)
	if err != nil {
		return fmt.Errorf("command script: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("command script %s is a directory", hostScriptPath)
	}
	if info.Size() == 0 {
		return fmt.Errorf("command script %s is empty", hostScriptPath)
	}
	return nil
}

func remoteExecTimeout() time.Duration {
	return defaultSSHTimeoutSecs * time.Second
}

// serverAliveIntervalForMax is overridden in tests to exercise the minimum clamp branch.
var serverAliveIntervalForMax = serverAliveIntervalSecs

func serverAliveCountMax() int {
	n := defaultSSHTimeoutSecs / serverAliveIntervalForMax
	if n < 3 {
		n = 3
	}
	return n
}
