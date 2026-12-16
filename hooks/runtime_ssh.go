// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, and distribute this software.
// See the LICENSE file (The Unlicense).

package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"kive/worker"
)

const (
	sshDefaultTimeoutSeconds = 300
	sshMaxTimeoutSeconds     = 86400
	sshTailBytes             = 1 << 20
	sshMaxRequestBytes       = 8 << 20
)

type sshRequest struct {
	Host           string `json:"host"`
	Command        string `json:"command"`
	Stdin          string `json:"stdin,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	// Quiet keeps stdout and stderr in the response and out of the hook log.
	Quiet bool `json:"quiet,omitempty"`
}

type sshResponse struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	Error    string `json:"error,omitempty"`
}

func serveSSH(apiCtx *runtimeAPIContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		jobName, workerIP, _, body, err := resolveAllocationFromRequestWithID(w, r, apiCtx.gate)
		if err != nil {
			return
		}
		defer func() { _ = body.Close() }()

		var payload sshRequest
		if err := json.NewDecoder(io.LimitReader(body, sshMaxRequestBytes+1)).Decode(&payload); err != nil {
			writeJSONDecodeError(w, err)
			return
		}
		timeout := payload.TimeoutSeconds
		if timeout == 0 {
			timeout = sshDefaultTimeoutSeconds
		}
		if err := validateSSHRequest(&payload, timeout); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		allowed, err := hookHostAllowed(apiCtx.gate, payload.Host, workerIP, jobName)
		if err != nil {
			http.Error(w, "Internal server error", http.StatusInternalServerError)
			return
		}
		if !allowed {
			http.Error(w, "host must be a worker IP in this bucket", http.StatusBadRequest)
			return
		}

		useSudo, err := hookSSHUseSudo()
		if err != nil {
			writeJSONResponse(w, http.StatusBadGateway, sshResponse{Error: err.Error()})
			return
		}
		remote := fmt.Sprintf("timeout %d %s", timeout, payload.Command)
		if useSudo {
			remote = "sudo -E " + remote
		} else {
			remote = `export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; ` + remote
		}
		argv, err := hookSSHArgv(payload.Host, remote)
		if err != nil {
			writeJSONResponse(w, http.StatusBadGateway, sshResponse{Error: err.Error()})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeout+30)*time.Second)
		defer cancel()
		stdout, stderr, code, runErr := runSSHHookArgv(ctx, argv, payload.Stdin, sshCommandLog(payload.Quiet, hookCommandLogFrom(r.Context())))
		resp := sshResponse{ExitCode: code, Stdout: stdout, Stderr: stderr}
		if runErr != nil && code == 0 {
			resp.Error = runErr.Error()
			writeJSONResponse(w, http.StatusBadGateway, resp)
			return
		}
		writeJSONResponse(w, http.StatusOK, resp)
	}
}

func validateSSHRequest(payload *sshRequest, timeout int) error {
	payload.Host = strings.TrimSpace(payload.Host)
	payload.Command = strings.TrimSpace(payload.Command)
	if payload.Host == "" {
		return fmt.Errorf("host is required")
	}
	if payload.Command == "" {
		return fmt.Errorf("command is required")
	}
	if timeout < 1 || timeout > sshMaxTimeoutSeconds {
		return fmt.Errorf("timeout_seconds must be 1..%d", sshMaxTimeoutSeconds)
	}
	return nil
}

var (
	runSSHHookArgv    = runSSHArgv
	hookSSHUseSudo    = worker.SSHUseSudo
	hookSSHArgv       = worker.SSHArgv
	sshExecCommand    = exec.CommandContext
	hookSSHStdoutPipe = func(c *exec.Cmd) (io.ReadCloser, error) { return c.StdoutPipe() }
	hookSSHStderrPipe = func(c *exec.Cmd) (io.ReadCloser, error) { return c.StderrPipe() }
	hookSSHStart      = func(c *exec.Cmd) error { return c.Start() }
	hookSSHWait       = func(c *exec.Cmd) error { return c.Wait() }
)

// sshCommandLog drops the hook log writers when quiet is set. The tails in
// runSSHArgv still capture stdout and stderr for the JSON response.
func sshCommandLog(quiet bool, logs hookCommandLog) hookCommandLog {
	if !quiet {
		return logs
	}
	return hookCommandLog{Stdout: io.Discard, Stderr: io.Discard}
}

func runSSHArgv(ctx context.Context, argv []string, stdin string, logs hookCommandLog) (string, string, int, error) {
	if len(argv) == 0 {
		return "", "", 0, fmt.Errorf("ssh argv is empty")
	}
	// SSHArgv returns ssh(1) options and the remote command, not the binary.
	cmd := sshExecCommand(ctx, "ssh", argv...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	stdoutPipe, err := hookSSHStdoutPipe(cmd)
	if err != nil {
		return "", "", 0, err
	}
	stderrPipe, err := hookSSHStderrPipe(cmd)
	if err != nil {
		return "", "", 0, err
	}
	if err := hookSSHStart(cmd); err != nil {
		return "", "", 0, err
	}
	var stdoutTail, stderrTail tailBuffer
	stdoutTail.max = sshTailBytes
	stderrTail.max = sshTailBytes
	errc := make(chan error, 2)
	go func() {
		errc <- copyToLogAndTail(stdoutPipe, logs.Stdout, &stdoutTail)
	}()
	go func() {
		errc <- copyToLogAndTail(stderrPipe, logs.Stderr, &stderrTail)
	}()
	copy1, copy2 := <-errc, <-errc
	waitErr := hookSSHWait(cmd)
	code := exitCode(waitErr)
	if copy1 != nil || copy2 != nil {
		return stdoutTail.String(), stderrTail.String(), code, errors.Join(copy1, copy2)
	}
	if waitErr != nil && code == 0 {
		return stdoutTail.String(), stderrTail.String(), code, waitErr
	}
	return stdoutTail.String(), stderrTail.String(), code, nil
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 0
}

func copyToLogAndTail(r io.Reader, log io.Writer, tail *tailBuffer) error {
	if log == nil {
		log = io.Discard
	}
	_, err := io.Copy(io.MultiWriter(log, tail), r)
	return err
}

// tailBuffer keeps the last max bytes written.
type tailBuffer struct {
	max int
	buf bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	if t.max <= 0 {
		return len(p), nil
	}
	_, _ = t.buf.Write(p)
	if t.buf.Len() > t.max {
		overflow := t.buf.Len() - t.max
		rest := append([]byte(nil), t.buf.Bytes()[overflow:]...)
		t.buf.Reset()
		_, _ = t.buf.Write(rest)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return t.buf.String() }
