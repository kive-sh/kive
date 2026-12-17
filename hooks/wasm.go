// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"

	"kive/bucket"
)

const (
	// wasmMemoryLimitPages is 64 MiB (65536 bytes per page).
	wasmMemoryLimitPages = 1024
	// wasmMaxHostResponse bounds the runtime API body copied into guest memory.
	wasmMaxHostResponse = 8 << 20

	wasmHostModule = "kive"
	wasmHostCall   = "call"
)

// wasmMaxPayloadLen bounds guest write payloads; overridable in tests.
var wasmMaxPayloadLen = math.MaxInt32

// One runtime for the process. Compiling a hook is most of the ~2s each run
// used to take, and a kit deploy runs the same module hundreds of times.
var (
	wasmRuntimeOnce sync.Once
	wasmRuntime     wazero.Runtime
	wasmRuntimeErr  error

	wasmCompileMu sync.Mutex
	wasmCompiled  = map[string]wazero.CompiledModule{}
	wasmModuleSeq atomic.Uint64
)

type wasmCallerContextKey struct{}

var (
	hookWasmInstantiateHost = func(ctx context.Context, rt wazero.Runtime) error {
		_, err := rt.NewHostModuleBuilder(wasmHostModule).
			NewFunctionBuilder().
			WithFunc(hostDispatch).
			Export(wasmHostCall).
			Instantiate(ctx)
		return err
	}
	hookWasmInstantiateWASI = wasi_snapshot_preview1.Instantiate
)

func sharedWASMRuntime() (wazero.Runtime, error) {
	wasmRuntimeOnce.Do(func() {
		rt := wazero.NewRuntimeWithConfig(context.Background(), wazero.NewRuntimeConfig().
			WithMemoryLimitPages(wasmMemoryLimitPages).
			WithCloseOnContextDone(true))
		if err := hookWasmInstantiateHost(context.Background(), rt); err != nil {
			wasmRuntimeErr = err
			return
		}
		if _, err := hookWasmInstantiateWASI(context.Background(), rt); err != nil {
			wasmRuntimeErr = err
			return
		}
		wasmRuntime = rt
	})
	return wasmRuntime, wasmRuntimeErr
}

// resetWASMRuntimeForTest closes the shared runtime so init hooks can be exercised again.
func resetWASMRuntimeForTest() {
	if wasmRuntime != nil {
		_ = wasmRuntime.Close(context.Background())
	}
	wasmCompileMu.Lock()
	wasmCompiled = map[string]wazero.CompiledModule{}
	wasmCompileMu.Unlock()
	wasmRuntimeOnce = sync.Once{}
	wasmRuntime = nil
	wasmRuntimeErr = nil
}

func hostDispatch(ctx context.Context, mod api.Module, methodPtr, methodLen, pathPtr, pathLen, bodyPtr, bodyLen, outPtr, outCap uint32) int32 {
	caller, _ := ctx.Value(wasmCallerContextKey{}).(*wasmCaller)
	if caller == nil {
		caller = &wasmCaller{}
		return caller.writeResult(mod.Memory(), outPtr, outCap, 0, []byte("kive.call: missing caller"), "")
	}
	return caller.call(ctx, mod, methodPtr, methodLen, pathPtr, pathLen, bodyPtr, bodyLen, outPtr, outCap)
}

func compiledGuest(ctx context.Context, rt wazero.Runtime, wasmBytes []byte) (wazero.CompiledModule, error) {
	sum := sha256.Sum256(wasmBytes)
	key := hex.EncodeToString(sum[:])
	wasmCompileMu.Lock()
	defer wasmCompileMu.Unlock()
	if compiled, ok := wasmCompiled[key]; ok {
		return compiled, nil
	}
	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		return nil, err
	}
	wasmCompiled[key] = compiled
	return compiled, nil
}

// wasmExitError is a non-zero WASI exit, shaped like bucket command failures.
type wasmExitError struct {
	code int
	err  error
}

func (e *wasmExitError) Error() string {
	return fmt.Sprintf("command execution failed (exit %d)", e.code)
}

func (e *wasmExitError) Unwrap() error { return e.err }

func (e *wasmExitError) ExitCode() int { return e.code }

// runWASMHook executes a wasip1 hook module in-process and logs it like rt.Exec.
func runWASMHook(
	ctx context.Context,
	rt *bucket.Runtime,
	workerIP string,
	cmdCtx bucket.CommandContext,
	hooksDir, scriptPath, hookName string,
	env, scriptArgs []string,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var streams *bucket.CommandStreams
	if rt != nil {
		var beginErr error
		streams, beginErr = hookRuntimeBeginCommand(rt, workerIP, cmdCtx)
		if beginErr != nil {
			return beginErr
		}
	}
	var outW, errW io.Writer
	if streams != nil {
		outW = streams.Stdout()
		errW = streams.Stderr()
	}
	_, _, exitCode, runErr := executeWASM(ctx, hooksDir, scriptPath, hookName, env, scriptArgs, outW, errW)
	if runErr != nil {
		var coded interface{ ExitCode() int }
		if !errors.As(runErr, &coded) && exitCode == 0 {
			exitCode = 1
			if errW != nil {
				_, _ = io.WriteString(errW, runErr.Error()+"\n")
			}
		}
	}
	if streams != nil {
		if err := hookCommandStreamsFinish(streams, exitCode); err != nil {
			return err
		}
	}
	return runErr
}

var hookCommandStreamsFinish = func(streams *bucket.CommandStreams, exitCode int) error {
	return streams.Finish(exitCode)
}

var hookRuntimeBeginCommand = func(rt *bucket.Runtime, workerIP string, cmdCtx bucket.CommandContext) (*bucket.CommandStreams, error) {
	return rt.BeginCommand(workerIP, cmdCtx)
}

var hookWasmHTTPNewRequest = http.NewRequestWithContext

var hookWasmReadResponseBody = func(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}

var hookWasmFSConfig = func(sandboxDir string) wazero.FSConfig {
	return wazero.NewFSConfig().WithReadOnlyDirMount(sandboxDir, "/")
}

func wasiModuleNanosleep(ctx context.Context, ns int64) {
	if ns <= 0 {
		return
	}
	timer := time.NewTimer(time.Duration(ns))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

func appendTextLine(text, line string) string {
	if line == "" {
		return text
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + line + "\n"
}

func executeWASM(ctx context.Context, hooksDir, scriptPath, hookName string, env, scriptArgs []string, mirrorOut, mirrorErr io.Writer) (stdout, stderr string, exitCode int, err error) {
	wasmBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		return "", "", 0, err
	}

	args := make([]string, 0, 1+len(scriptArgs))
	if hookName == "" {
		hookName = "hook"
	}
	args = append(args, hookName)
	for _, arg := range scriptArgs {
		if arg == "" || strings.ContainsRune(arg, 0) {
			return "", "", 0, fmt.Errorf("wasm hook args must be non-empty and must not contain NUL")
		}
		args = append(args, arg)
	}

	var outBuf, errBuf bytes.Buffer
	var stdoutW io.Writer = &outBuf
	var stderrW io.Writer = &errBuf
	if mirrorOut != nil {
		stdoutW = io.MultiWriter(&outBuf, mirrorOut)
	}
	if mirrorErr != nil {
		stderrW = io.MultiWriter(&errBuf, mirrorErr)
	}
	caller := &wasmCaller{env: envMap(env), stdout: stdoutW, stderr: stderrW}
	if session := activeRuntimeSession(); session != nil {
		caller.handler = session.handler
	}

	rt, err := sharedWASMRuntime()
	if err != nil {
		return "", "", 0, err
	}
	compiled, err := compiledGuest(ctx, rt, wasmBytes)
	if err != nil {
		return "", "", 0, err
	}

	sandboxDir, cleanupSandbox, err := hookSandboxHooksDir(hooksDir)
	if err != nil {
		return "", "", 0, err
	}
	defer cleanupSandbox()

	cfg := wazero.NewModuleConfig().
		WithName(fmt.Sprintf("kive-hook-%d", wasmModuleSeq.Add(1))).
		WithStdout(stdoutW).
		WithStderr(stderrW).
		WithStdin(bytes.NewReader(nil)).
		WithArgs(args...).
		WithRandSource(rand.Reader).
		WithSysWalltime().
		WithSysNanotime().
		WithNanosleep(func(ns int64) { wasiModuleNanosleep(ctx, ns) }).
		WithFSConfig(hookWasmFSConfig(sandboxDir))
	for key, value := range caller.env {
		cfg = cfg.WithEnv(key, value)
	}

	callCtx := context.WithValue(ctx, wasmCallerContextKey{}, caller)
	mod, err := rt.InstantiateModule(callCtx, compiled, cfg)
	if mod != nil {
		_ = mod.Close(context.Background())
	}
	stdout, stderr = outBuf.String(), errBuf.String()
	exitCode, runErr := wasmGuestExitResult(err)
	return stdout, stderr, exitCode, runErr
}

func wasmSpecialExitCode(code uint32) (exitCode int, runErr error, ok bool) {
	if code == sys.ExitCodeContextCanceled {
		return 1, context.Canceled, true
	}
	if code == sys.ExitCodeDeadlineExceeded {
		return 1, context.DeadlineExceeded, true
	}
	return 0, nil, false
}

func wasmGuestExitResult(err error) (exitCode int, runErr error) {
	if err == nil {
		return 0, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return 1, err
	}
	var exitErr *sys.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code == 0 || code == sys.ExitCodeContextCanceled || code == sys.ExitCodeDeadlineExceeded {
			if exitCode, runErr, ok := wasmSpecialExitCode(code); ok {
				return exitCode, runErr
			}
			return 0, nil
		}
		if code > math.MaxInt32 {
			return 1, &wasmExitError{code: 1, err: err}
		}
		return int(code), &wasmExitError{code: int(code), err: err}
	}
	return 1, err
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, item := range env {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" || strings.ContainsRune(key, 0) || strings.ContainsRune(value, 0) {
			continue
		}
		out[key] = value
	}
	return out
}

// wasmCaller serves kive.call by dispatching to the in-process runtime handler.
// A response that does not fit the guest buffer is cached so the retry does
// not repeat a side-effecting call.
type wasmCaller struct {
	env        map[string]string
	handler    http.Handler
	stdout     io.Writer
	stderr     io.Writer
	pending    []byte
	pendingKey string
}

func (h *wasmCaller) call(
	ctx context.Context,
	mod api.Module,
	methodPtr, methodLen, pathPtr, pathLen, bodyPtr, bodyLen, outPtr, outCap uint32,
) int32 {
	mem := mod.Memory()
	method, err := readWasmString(mem, methodPtr, methodLen)
	if err != nil {
		return h.writeResult(mem, outPtr, outCap, 0, []byte(err.Error()), "")
	}
	path, err := readWasmString(mem, pathPtr, pathLen)
	if err != nil {
		return h.writeResult(mem, outPtr, outCap, 0, []byte(err.Error()), "")
	}
	body, err := readWasmBytes(mem, bodyPtr, bodyLen)
	if err != nil {
		return h.writeResult(mem, outPtr, outCap, 0, []byte(err.Error()), "")
	}

	key := method + "\n" + path + "\n" + string(body)
	payload := h.pending
	if h.pendingKey != key || payload == nil {
		var status int
		var respBody []byte
		status, respBody, err = h.doHTTP(ctx, method, path, body)
		if err != nil {
			status = 0
			respBody = []byte(err.Error())
		}
		payload = encodeHostResult(status, respBody)
		h.pending = payload
		h.pendingKey = key
	}
	return h.writePayload(mem, outPtr, outCap, payload, key)
}

func (h *wasmCaller) writeResult(mem api.Memory, outPtr, outCap uint32, status int, body []byte, key string) int32 {
	payload := encodeHostResult(status, body)
	if key == "" {
		key = "err\n" + string(payload)
	}
	h.pending = payload
	h.pendingKey = key
	return h.writePayload(mem, outPtr, outCap, payload, key)
}

func (h *wasmCaller) writePayload(mem api.Memory, outPtr, outCap uint32, payload []byte, key string) int32 {
	if len(payload) > wasmMaxPayloadLen {
		payload = encodeHostResult(0, []byte("kive.call: response exceeds int32"))
	}
	if uint32(len(payload)) > outCap {
		h.pending = payload
		h.pendingKey = key
		return -int32(len(payload))
	}
	if len(payload) > 0 && !mem.Write(outPtr, payload) {
		// The guest buffer cannot hold the message. Report the size so it can retry.
		h.pending = payload
		h.pendingKey = key
		return -int32(len(payload))
	}
	h.pending = nil
	h.pendingKey = ""
	return int32(len(payload))
}

func encodeHostResult(status int, body []byte) []byte {
	prefix := strconv.AppendInt(nil, int64(status), 10)
	payload := make([]byte, 0, len(prefix)+1+len(body))
	payload = append(payload, prefix...)
	payload = append(payload, '\n')
	payload = append(payload, body...)
	return payload
}

func (h *wasmCaller) doHTTP(ctx context.Context, method, path string, body []byte) (int, []byte, error) {
	switch method {
	case http.MethodGet, http.MethodPut, http.MethodPost, http.MethodDelete:
	default:
		return 0, nil, fmt.Errorf("kive.call: unsupported method %q", method)
	}
	if h.handler == nil {
		return 0, nil, fmt.Errorf("kive.call: runtime API session is not active")
	}
	target, err := runtimeAPIRequestURL(path)
	if err != nil {
		return 0, nil, err
	}
	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	} else {
		// NewRequest leaves Body nil when reader is nil. GET handlers close it.
		reader = http.NoBody
	}
	req, err := hookWasmHTTPNewRequest(withHookCommandLog(ctx, h.stdout, h.stderr), method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if id := h.env["ALLOCATION_ID"]; id != "" {
		req.Header.Set(HeaderAllocationID, id)
	}
	if hook := h.env["HOOK"]; hook != "" {
		req.Header.Set(HeaderHookName, hook)
	}
	if event := h.env["EVENT"]; event != "" {
		req.Header.Set(HeaderHookEvent, event)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	defer func() { _ = resp.Body.Close() }()
	respBody, err := hookWasmReadResponseBody(io.LimitReader(resp.Body, wasmMaxHostResponse+1))
	if err != nil {
		return 0, nil, err
	}
	if len(respBody) > wasmMaxHostResponse {
		return 0, nil, fmt.Errorf("kive.call: response exceeds %d bytes", wasmMaxHostResponse)
	}
	return resp.StatusCode, respBody, nil
}

// runtimeAPIRequestURL checks that path stays on the in-process runtime.
// The host name is not dialed.
func runtimeAPIRequestURL(path string) (string, error) {
	const host = "kive.internal"
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return "", fmt.Errorf("kive.call: path must be an absolute runtime API path")
	}
	parsedPath, err := url.Parse(path)
	if err != nil || parsedPath.IsAbs() || parsedPath.Host != "" {
		return "", fmt.Errorf("kive.call: path must be an absolute runtime API path")
	}
	target := "http://" + host + path
	parsed, err := hookRuntimeAPIParseURL(target)
	if err != nil {
		return "", err
	}
	if hookRuntimeAPIHostMismatch(parsed, host) {
		return "", fmt.Errorf("kive.call: path must be an absolute runtime API path")
	}
	return target, nil
}

var (
	hookRuntimeAPIParseURL     = url.Parse
	hookRuntimeAPIHostMismatch = func(u *url.URL, host string) bool {
		return u.Hostname() != host
	}
)

func readWasmString(mem api.Memory, ptr, size uint32) (string, error) {
	buf, err := readWasmBytes(mem, ptr, size)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func readWasmBytes(mem api.Memory, ptr, size uint32) ([]byte, error) {
	if size == 0 {
		return []byte{}, nil
	}
	buf, ok := mem.Read(ptr, size)
	if !ok {
		return nil, fmt.Errorf("kive.call: memory read out of range")
	}
	copied := make([]byte, len(buf))
	copy(copied, buf)
	return copied, nil
}
