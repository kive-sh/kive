// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"kive/bucket"
	"kive/collect"
	"kive/data"
)

type runStatus string

const (
	runRunning   runStatus = "running"
	runSucceeded runStatus = "succeeded"
	runFailed    runStatus = "failed"
	runCancelled runStatus = "cancelled"
)

// ErrOpInProgress is returned when this bucket already has an active serve run,
// or its flock is held (for example by the CLI).
var ErrOpInProgress = errors.New("another exclusive operation is already running")

// ErrHealthInProgress is returned when a health sample is already running.
var ErrHealthInProgress = errors.New("a health check is already running")

// ErrTooManyOps is returned when the server has reached max_concurrent_ops
// active bucket operations across all buckets.
var ErrTooManyOps = errors.New("server at capacity: too many concurrent bucket operations")

type runRecord struct {
	ID           string     `json:"id"`
	BucketID     string     `json:"bucket_id"`
	Op           string     `json:"op"`
	Status       runStatus  `json:"status"`
	Error        string     `json:"error,omitempty"`
	Result       any        `json:"result,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	EndedAt      *time.Time `json:"ended_at,omitempty"`
	InitiatedBy  string     `json:"initiated_by,omitempty"`

	mu            sync.Mutex
	ioMu          sync.Mutex   // serializes durable activity/manifest writes; never hold with mu
	logBuf        bytes.Buffer // action stdout/stderr only (Activity)
	logBase       int          // absolute byte offset of first retained logBuf byte
	auditBuf      bytes.Buffer // lifecycle audit (log screen / recent runs)
	ctx           context.Context
	cancel        context.CancelFunc
	cancelled     bool
	finishing     bool // finishRun wrote the final manifest; the run dir may be archived away
	work          func(ctx context.Context, r *runRecord) error
	waiters       []chan struct{}
	bucketLock    *bucket.ExclusiveLock // per-bucket flock held for the run
	slotRelease   sync.Once             // releaseExclusive runs from finishRun and execute's defer
	lifecycleMu   *sync.Mutex           // held from before Launch until execute returns
	admitBuckets  []string              // buckets reserved in reg.active for this run
	shared        bool                  // health sample: no exclusive slot or flock
	process       workerProcess
	processDone   chan struct{}
	controlCloser io.Closer // parent control-pipe reader; closed on force-kill
	store         *runStore
	persistErr    error
	workerRequest *WorkerRequest
	reg           *runRegistry // back-reference for list-change broadcasts; nil for loaded/historical records
	archived      bool         // run dir moved to ClickHouse
	archivedLogs  []byte       // cached activity.log from ClickHouse
}

// maxActivityMemoryBytes caps in-memory activity/audit tails per run.
const maxActivityMemoryBytes = 1 << 20

// workerWaitDelay bounds how long Wait may block on stdout/stderr copy after the
// worker exits when a descendant still holds an inherited write end.
const workerWaitDelay = 250 * time.Millisecond

func (r *runRecord) Write(p []byte) (int, error) {
	r.appendLogBytes(p)
	return len(p), nil
}

type workerProcess interface {
	Wait() error
	Signal(os.Signal) error
	Kill() error
}

type execWorkerProcess struct {
	cmd *exec.Cmd
}

func (p *execWorkerProcess) Wait() error { return p.cmd.Wait() }

func (p *execWorkerProcess) Signal(signal os.Signal) error {
	if p.cmd.Process == nil {
		return os.ErrProcessDone
	}
	sig, ok := signal.(syscall.Signal)
	if !ok {
		return p.cmd.Process.Signal(signal)
	}
	// Negative PID targets the worker process group so child processes die too.
	return syscall.Kill(-p.cmd.Process.Pid, sig)
}

func (p *execWorkerProcess) Kill() error {
	if p.cmd.Process == nil {
		return os.ErrProcessDone
	}
	return syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

type launchedWorker struct {
	process       workerProcess
	result        <-chan workerDecodeResult
	controlCloser io.Closer
}

type workerDecodeResult struct {
	result WorkerResult
	err    error
}

type workerLauncher interface {
	Launch(WorkerRequest, *bucket.ExclusiveLock, io.Writer) (*launchedWorker, error)
}

type execWorkerLauncher struct{}

var workerExecutable = os.Executable

var openWorkerPipe = os.Pipe

var marshalWorkerRequest = func(v any) ([]byte, error) {
	return json.Marshal(v)
}

func (execWorkerLauncher) Launch(request WorkerRequest, lock *bucket.ExclusiveLock, output io.Writer) (*launchedWorker, error) {
	executable, err := workerExecutable()
	if err != nil {
		return nil, err
	}
	var lockFile *os.File
	lockFD := 0
	controlFD := defaultWorkerLockFD
	if lock != nil {
		lockFile, err = lock.Dup()
		if err != nil {
			return nil, fmt.Errorf("duplicate bucket lock: %w", err)
		}
		lockFD = defaultWorkerLockFD
		controlFD = defaultWorkerControlFD
	}
	controlReader, controlWriter, err := openWorkerPipe()
	if err != nil {
		if lockFile != nil {
			_ = lockFile.Close()
		}
		return nil, fmt.Errorf("create worker control pipe: %w", err)
	}
	encoded, err := marshalWorkerRequest(request)
	if err != nil {
		if lockFile != nil {
			_ = lockFile.Close()
		}
		_ = controlReader.Close()
		_ = controlWriter.Close()
		return nil, err
	}

	extra := make([]*os.File, 0, 2)
	if lockFile != nil {
		extra = append(extra, lockFile)
	}
	extra = append(extra, controlWriter)

	cmd := exec.Command(executable, "server-worker")
	cmd.Stdin = bytes.NewReader(append(encoded, '\n'))
	cmd.Stdout = output
	cmd.Stderr = output
	cmd.ExtraFiles = extra
	cmd.Env = workerEnvironment(request.BucketRoot, lockFD, controlFD)
	cmd.SysProcAttr = workerSysProcAttr()
	cmd.WaitDelay = workerWaitDelay
	if err := cmd.Start(); err != nil {
		if lockFile != nil {
			_ = lockFile.Close()
		}
		_ = controlReader.Close()
		_ = controlWriter.Close()
		return nil, err
	}
	// Only the child's inherited descriptors remain after a successful start.
	if lockFile != nil {
		_ = lockFile.Close()
	}
	_ = controlWriter.Close()

	resultCh := make(chan workerDecodeResult, 1)
	go func() {
		defer close(resultCh)
		defer func() { _ = controlReader.Close() }()
		result, decodeErr := decodeWorkerResult(controlReader)
		resultCh <- workerDecodeResult{result: result, err: decodeErr}
	}()
	return &launchedWorker{
		process:       &execWorkerProcess{cmd: cmd},
		result:        resultCh,
		controlCloser: controlReader,
	}, nil
}

func workerEnvironment(bucketRoot string, lockFD, controlFD int) []string {
	overrides := map[string]string{
		bucket.EnvBucketRoot: bucketRoot,
		WorkerControlFDEnv:   strconv.Itoa(controlFD),
	}
	if lockFD > 0 {
		overrides[WorkerLockFDEnv] = strconv.Itoa(lockFD)
	}
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if _, replaced := overrides[key]; !replaced {
			env = append(env, item)
		}
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

func decodeWorkerResult(reader io.Reader) (WorkerResult, error) {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	var result WorkerResult
	if err := decoder.Decode(&result); err != nil {
		return result, fmt.Errorf("decode worker result: %w", err)
	}
	var trailing any
	// os.ErrClosed is expected here: once the result has decoded, superviseWorker
	// closes the read end of the control pipe (its safety net for a grandchild
	// that inherited the write end) and that close can race this trailing read.
	// A pipe closed by our own supervisor is a clean end-of-stream, not a
	// protocol error, so treat it like io.EOF.
	if err := decoder.Decode(&trailing); err == nil {
		return result, fmt.Errorf("decode worker result: multiple JSON values")
	} else if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
		return result, fmt.Errorf("decode worker result trailing data: %w", err)
	}
	return result, nil
}

func superviseWorker(request WorkerRequest, launched *launchedWorker, record *runRecord) error {
	waitErr := launched.process.Wait()
	// Unblock result decode if a grandchild inherited the control pipe write end.
	if launched.controlCloser != nil {
		_ = launched.controlCloser.Close()
	}
	decoded, ok := <-launched.result
	if !ok {
		return errors.New("operation worker produced no result")
	}
	record.mu.Lock()
	cancelled := record.cancelled
	record.mu.Unlock()
	if decoded.err != nil {
		if cancelled {
			return context.Canceled
		}
		return decoded.err
	}
	result := decoded.result
	if result.Version != WorkerProtocolVersion {
		return fmt.Errorf("operation worker protocol version %d does not match %d", result.Version, WorkerProtocolVersion)
	}
	if result.BucketID != request.BucketID || result.RunID != request.RunID || result.Op != request.Op {
		return errors.New("operation worker result identity mismatch")
	}
	for _, line := range result.Audit {
		record.appendAudit(line)
	}
	record.mu.Lock()
	record.Result = result.Result
	record.mu.Unlock()
	if waitErr != nil {
		if cancelled {
			return context.Canceled
		}
		return fmt.Errorf("operation worker exited unexpectedly: %w", waitErr)
	}
	switch result.Status {
	case "succeeded":
		if result.Error != nil {
			return errors.New("operation worker succeeded with an error payload")
		}
		return nil
	case "cancelled":
		if result.Error != nil && result.Error.Message != "" {
			return errors.New(result.Error.Message)
		}
		return context.Canceled
	case "failed":
		if result.Error == nil || result.Error.Message == "" {
			return errors.New("operation worker failed without an error")
		}
		return errors.New(result.Error.Message)
	default:
		return fmt.Errorf("operation worker returned invalid status %q", result.Status)
	}
}

// appendAudit records a lifecycle event for the log screen (not Activity output).
func (r *runRecord) appendAudit(line string) {
	r.ioMu.Lock()
	defer r.ioMu.Unlock()
	r.mu.Lock()
	r.appendAuditLocked(line)
	store := r.store
	if r.finishing {
		store = nil
	}
	var manifest runManifest
	if store != nil {
		manifest = r.manifestLocked()
	}
	r.mu.Unlock()
	if store != nil {
		if err := store.writeManifest(manifest); err != nil {
			r.mu.Lock()
			if r.persistErr == nil {
				r.persistErr = err
			}
			r.mu.Unlock()
		}
	}
	r.reg.bumpRuns()
}

// appendAuditLocked updates the in-memory audit buffer. Caller must hold r.mu.
// Does not touch disk; callers flush after unlocking (holding ioMu).
func (r *runRecord) appendAuditLocked(line string) {
	_, _ = r.auditBuf.WriteString(line)
	if len(line) == 0 || line[len(line)-1] != '\n' {
		_ = r.auditBuf.WriteByte('\n')
	}
	trimBufferTail(&r.auditBuf, maxActivityMemoryBytes)
}

func (r *runRecord) appendLogBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	payload := append([]byte(nil), p...)
	r.ioMu.Lock()
	r.mu.Lock()
	store := r.store
	if r.finishing {
		store = nil
	}
	r.appendActivityLocked(payload)
	r.mu.Unlock()
	if store != nil {
		if err := store.appendActivity(r, payload); err != nil {
			r.mu.Lock()
			if r.persistErr == nil {
				r.persistErr = err
			}
			r.mu.Unlock()
		}
	}
	r.mu.Lock()
	r.wakeWaiters()
	r.mu.Unlock()
	r.ioMu.Unlock()
}

// appendActivityLocked updates the in-memory activity tail. Caller must hold r.mu.
// Does not touch disk; callers flush after unlocking (holding ioMu).
func (r *runRecord) appendActivityLocked(p []byte) {
	if len(p) == 0 {
		return
	}
	_, _ = r.logBuf.Write(p)
	dropped := trimBufferTail(&r.logBuf, maxActivityMemoryBytes)
	r.logBase += dropped
}

// indexTrimByte is bytes.IndexByte. Tests replace it to reach the defensive
// drop > len(b) clamp, which IndexByte cannot produce.
var indexTrimByte = bytes.IndexByte

// activityOffset is after-logBase. Tests replace it to reach the rel < 0 clamp,
// which the preceding after < logBase adjustment makes unreachable.
var activityOffset = func(after, logBase int) int { return after - logBase }

// readLogsRecheckHook runs before the second status check. Tests use it to
// publish completion in the window where a real run would finish.
var readLogsRecheckHook = func(*runRecord) {}

// trimBufferTail drops oldest bytes from buf so Len() <= max. Prefers a newline
// boundary. Returns how many bytes were discarded.
func trimBufferTail(buf *bytes.Buffer, max int) int {
	if max <= 0 || buf.Len() <= max {
		return 0
	}
	b := buf.Bytes()
	excess := len(b) - max
	drop := excess
	if i := indexTrimByte(b[excess:], '\n'); i >= 0 {
		drop = excess + i + 1
	}
	if drop > len(b) {
		drop = len(b)
	}
	kept := append([]byte(nil), b[drop:]...)
	buf.Reset()
	_, _ = buf.Write(kept)
	return drop
}

// manifestLocked builds a durable manifest snapshot. Caller must hold r.mu.
func (r *runRecord) manifestLocked() runManifest {
	return runManifest{
		ID:          r.ID,
		BucketID:    r.BucketID,
		Op:          r.Op,
		Status:      r.Status,
		Error:       r.Error,
		Result:      r.Result,
		StartedAt:   r.StartedAt,
		EndedAt:     r.EndedAt,
		InitiatedBy: r.InitiatedBy,
		Audit:       splitLogLines(r.auditBuf.String()),
	}
}

// requireServerSchema fails fast with an init hint when the bucket catalog does not match this binary.
// Call from ops other than init; CLI already gates via PersistentPreRunE.
func requireServerSchema() error {
	if err := data.CheckSchemaVersion(); err != nil {
		if errors.Is(err, bucket.ErrNotInitialized) {
			return fmt.Errorf("%w: restart the kive server to run init", err)
		}
		if errors.Is(err, bucket.ErrSchemaIncompatible) {
			return fmt.Errorf("%w (restart the kive server to run init)", err)
		}
		return err
	}
	return nil
}

func (r *runRecord) wakeWaiters() {
	for _, ch := range r.waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	r.waiters = nil
}

// removeWaiter drops a log long-poll that timed out. Caller must not hold r.mu.
func (r *runRecord) removeWaiter(ch chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	filtered := make([]chan struct{}, 0, len(r.waiters))
	for _, w := range r.waiters {
		if w != ch {
			filtered = append(filtered, w)
		}
	}
	r.waiters = filtered
}

func (r *runRecord) snapshot() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := map[string]any{
		"id":         r.ID,
		"bucket_id":  r.BucketID,
		"op":         r.Op,
		"status":     r.Status,
		"started_at": r.StartedAt,
	}
	if r.Error != "" {
		m["error"] = r.Error
	}
	if r.Result != nil {
		m["result"] = r.Result
	}
	if r.EndedAt != nil {
		m["ended_at"] = r.EndedAt
	}
	if r.InitiatedBy != "" {
		m["initiated_by"] = r.InitiatedBy
	}
	if r.auditBuf.Len() > 0 {
		m["audit"] = splitLogLines(r.auditBuf.String())
	}
	return m
}

type runRegistry struct {
	mu               sync.Mutex
	version          uint64          // bumped on any list-affecting change; drives long-poll
	listWaiters      []chan struct{} // woken on version bump (registry-wide run-list changes)
	runs             map[string]*runRecord
	active           map[string]string
	healthActive     map[string]string // bucketID → shared health sample run
	store            bucketStore
	lifecycle        *bucketLifecycle
	launcher         workerLauncher
	cancelGrace      time.Duration
	maxConcurrentOps int                   // 0 = unlimited
	webhookEntries   []bucket.WebhookEntry // server-wide default run webhook entries
	webhookCtx       context.Context       // cancelled on server shutdown; nil means Background
	// afterSourceMutate is invoked asynchronously after a successful push or
	// source rollback so the parent process can reload promotion.conf without restart.
	afterSourceMutate func(bucketID string)
	// afterSuccessfulDeploy is invoked asynchronously after a succeeded deploy
	// so missing observe.conf can be auto-written once allocations exist.
	afterSuccessfulDeploy func(bucketID string)
	archive               *runActivityArchive
	sweepMu               sync.Mutex

	sourceMu      sync.Mutex
	sourcePending map[string]struct{}
	sourceKick    chan struct{}
}

func newRunRegistry(store bucketStore, lifecycle *bucketLifecycle, maxConcurrentOps int, webhookEntries []bucket.WebhookEntry) *runRegistry {
	reg := newEmptyRunRegistry(store, lifecycle, maxConcurrentOps, webhookEntries)
	reg.loadManifests()
	return reg
}

// newEmptyRunRegistry builds a registry without loading persisted run manifests.
func newEmptyRunRegistry(store bucketStore, lifecycle *bucketLifecycle, maxConcurrentOps int, webhookEntries []bucket.WebhookEntry) *runRegistry {
	return &runRegistry{
		runs:             make(map[string]*runRecord),
		active:           make(map[string]string),
		healthActive:     make(map[string]string),
		store:            store,
		lifecycle:        lifecycle,
		launcher:         execWorkerLauncher{},
		cancelGrace:      5 * time.Second,
		maxConcurrentOps: maxConcurrentOps,
		webhookEntries:   append([]bucket.WebhookEntry(nil), webhookEntries...),
	}
}

// loadManifests adds persisted runs not already in memory, marking runs left
// running by a previous process as failed.
func (reg *runRegistry) loadManifests() {
	loaded := newRunStore(reg.store).load()
	reg.mu.Lock()
	added := false
	for _, r := range loaded {
		if _, ok := reg.runs[r.ID]; ok {
			continue
		}
		reg.runs[r.ID] = r
		added = true
	}
	reg.mu.Unlock()
	if added {
		reg.bumpRuns()
	}
}

func (reg *runRegistry) get(id string) (*runRecord, bool) {
	reg.mu.Lock()
	r, ok := reg.runs[id]
	reg.mu.Unlock()
	if !ok {
		return nil, false
	}
	if !runRecordStillRetained(r) {
		reg.mu.Lock()
		if cur, still := reg.runs[id]; still && cur == r {
			delete(reg.runs, id)
		}
		reg.mu.Unlock()
		return nil, false
	}
	return r, true
}

func runRecordStillRetained(r *runRecord) bool {
	r.mu.Lock()
	status := r.Status
	store := r.store
	archived := r.archived
	r.mu.Unlock()
	if status == runRunning || store == nil || archived {
		return true
	}
	return store.exists(r)
}

// deleteClaim marks reg.active[bucketID] as reserved by an in-progress bucket
// delete (as opposed to a run ID), so admission can reject concurrent work.
const deleteClaim = "delete"

// claimForDelete atomically reserves a bucket in the run registry so a
// concurrent push/promotion/health run cannot be admitted while delete removes
// it from disk. Admission (startPreparedMode) rejects when active[bucketID] is
// already set, so this closes the TOCTOU between delete's busy check and its
// RemoveAll. Returns ErrOpInProgress if the bucket is already busy.
//
// On success forgetBucket consumes the claim (it deletes active[bucketID]); the
// returned release is only for the delete-failure path. release is value-guarded
// so it never clobbers a run belonging to a same-ID bucket recreated afterward.
func (reg *runRegistry) claimForDelete(bucketID string) (func(), error) {
	if reg == nil || bucketID == "" {
		return func() {}, nil
	}
	reg.mu.Lock()
	if reg.active == nil {
		reg.active = make(map[string]string)
	}
	if _, exists := reg.active[bucketID]; exists {
		reg.mu.Unlock()
		return nil, ErrOpInProgress
	}
	reg.active[bucketID] = deleteClaim
	reg.mu.Unlock()
	// Cancel any in-flight shared health sample so it stops writing under the
	// bucket dir we are about to remove; new samples are already blocked by the
	// active[bucketID] claim above.
	reg.preemptHealth(bucketID)
	return func() {
		reg.mu.Lock()
		if reg.active[bucketID] == deleteClaim {
			delete(reg.active, bucketID)
		}
		reg.mu.Unlock()
	}, nil
}

func (reg *runRegistry) forgetBucket(bucketID string) {
	if reg == nil || bucketID == "" {
		return
	}
	reg.mu.Lock()
	for id, r := range reg.runs {
		if r != nil && r.BucketID == bucketID {
			delete(reg.runs, id)
		}
	}
	delete(reg.active, bucketID)
	delete(reg.healthActive, bucketID)
	reg.mu.Unlock()
	reg.bumpRuns()
}

func (reg *runRegistry) busy(bucketID ...string) bool {
	if reg == nil {
		return false
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if len(bucketID) == 0 {
		return len(reg.active) != 0
	}
	for _, id := range bucketID {
		if id == "" {
			continue
		}
		if _, ok := reg.active[id]; ok {
			return true
		}
	}
	return false
}

// bumpRuns advances the list version and wakes any long-poll waiters. Safe to
// call with a nil receiver (records loaded from disk carry no back-reference).
func (reg *runRegistry) bumpRuns() {
	if reg == nil {
		return
	}
	reg.mu.Lock()
	reg.version++
	waiters := reg.listWaiters
	reg.listWaiters = nil
	reg.mu.Unlock()
	for _, ch := range waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// waitForRunChange blocks until the list version differs from since, ctx is
// done, or timeout elapses. Returns true only when a change was observed.
func (reg *runRegistry) waitForRunChange(ctx context.Context, since uint64, timeout time.Duration) bool {
	reg.mu.Lock()
	if reg.version != since {
		reg.mu.Unlock()
		return true
	}
	ch := make(chan struct{}, 1)
	reg.listWaiters = append(reg.listWaiters, ch)
	reg.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		reg.removeListWaiter(ch)
		return false
	case <-timer.C:
		reg.removeListWaiter(ch)
		return false
	}
}

// removeListWaiter drops a waiter that gave up before being woken so idle
// long-polls do not accumulate channels on a quiet registry.
func (reg *runRegistry) removeListWaiter(ch chan struct{}) {
	reg.mu.Lock()
	for i, w := range reg.listWaiters {
		if w == ch {
			reg.listWaiters = append(reg.listWaiters[:i], reg.listWaiters[i+1:]...)
			break
		}
	}
	reg.mu.Unlock()
}

func (reg *runRegistry) list(bucketID string) []map[string]any {
	out, _, _ := reg.listWithETag(bucketID, 0)
	return out
}

// listWithETag returns the run snapshots for a bucket (newest-first, optionally
// capped to limit), a strong ETag over the serialized result, and the list
// version captured before the snapshot was taken. Callers pass the version to
// waitForRunChange so a concurrent change between capture and wait is not lost.
func (reg *runRegistry) listWithETag(bucketID string, limit int) ([]map[string]any, string, uint64) {
	type listed struct {
		id string
		r  *runRecord
	}
	reg.mu.Lock()
	ver := reg.version
	candidates := make([]listed, 0, len(reg.runs))
	for id, r := range reg.runs {
		if bucketID != "" && r.BucketID != bucketID {
			continue
		}
		candidates = append(candidates, listed{id: id, r: r})
	}
	reg.mu.Unlock()

	out := make([]map[string]any, 0, len(candidates))
	stale := make([]listed, 0)
	for _, c := range candidates {
		if !runRecordStillRetained(c.r) {
			stale = append(stale, c)
			continue
		}
		out = append(out, c.r.snapshot())
	}
	if len(stale) > 0 {
		reg.mu.Lock()
		for _, c := range stale {
			if cur, ok := reg.runs[c.id]; ok && cur == c.r {
				delete(reg.runs, c.id)
			}
		}
		reg.mu.Unlock()
		reg.bumpRuns()
	}

	sort.SliceStable(out, func(i, j int) bool {
		ti, _ := out[i]["started_at"].(time.Time)
		tj, _ := out[j]["started_at"].(time.Time)
		return ti.After(tj)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, computeRunsETag(out), ver
}

// computeRunsETag hashes the serialized run list into a strong ETag. An empty
// string is returned only if marshaling fails, which the caller treats as "no
// ETag" (never matches If-None-Match).
func computeRunsETag(out []map[string]any) string {
	b, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return "\"" + hex.EncodeToString(sum[:]) + "\""
}

func (reg *runRegistry) start(ctx context.Context, bucketID, op string, fn func(ctx context.Context, r *runRecord) error) (*runRecord, error) {
	return reg.startPrepared(ctx, bucketID, op, fn, nil)
}

func (reg *runRegistry) startWorker(ctx context.Context, bucketID, op string, args WorkerOperationArgs, extraAdmit ...string) (*runRecord, error) {
	return reg.startPrepared(ctx, bucketID, op, nil, &WorkerRequest{
		Version:  WorkerProtocolVersion,
		BucketID: bucketID,
		Op:       op,
		Args:     args,
	}, extraAdmit...)
}

func normalizeAdmitBuckets(primary string, extra ...string) []string {
	out := make([]string, 0, 1+len(extra))
	seen := make(map[string]struct{}, 1+len(extra))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	add(primary)
	for _, id := range extra {
		add(id)
	}
	return out
}

func (reg *runRegistry) startPrepared(ctx context.Context, bucketID, op string, fn func(context.Context, *runRecord) error, request *WorkerRequest, extraAdmit ...string) (*runRecord, error) {
	return reg.startPreparedMode(ctx, bucketID, op, fn, request, false, extraAdmit...)
}

func (reg *runRegistry) startPreparedMode(ctx context.Context, bucketID, op string, fn func(context.Context, *runRecord) error, request *WorkerRequest, shared bool, extraAdmit ...string) (*runRecord, error) {
	admitBuckets := normalizeAdmitBuckets(bucketID, extraAdmit...)
	for _, id := range admitBuckets {
		if _, err := reg.store.get(id); err != nil {
			return nil, err
		}
	}
	if !shared {
		reg.preemptHealth(bucketID)
	}

	reg.mu.Lock()
	if reg.active == nil {
		reg.active = make(map[string]string)
	}
	if reg.healthActive == nil {
		reg.healthActive = make(map[string]string)
	}
	if shared {
		if _, exists := reg.active[bucketID]; exists {
			reg.mu.Unlock()
			return nil, ErrOpInProgress
		}
		if _, exists := reg.healthActive[bucketID]; exists {
			reg.mu.Unlock()
			return nil, ErrHealthInProgress
		}
		reg.healthActive[bucketID] = ""
		reg.mu.Unlock()
	} else {
		for _, id := range admitBuckets {
			if _, exists := reg.active[id]; exists {
				reg.mu.Unlock()
				return nil, ErrOpInProgress
			}
		}
		if reg.maxConcurrentOps > 0 && len(reg.active)+len(admitBuckets) > reg.maxConcurrentOps {
			reg.mu.Unlock()
			return nil, ErrTooManyOps
		}
		for _, id := range admitBuckets {
			reg.active[id] = ""
		}
		reg.mu.Unlock()
		// Cancel a sample that started after the first preempt and before this slot.
		reg.preemptHealth(bucketID)
	}
	releaseAdmission := func() {
		reg.mu.Lock()
		if shared {
			delete(reg.healthActive, bucketID)
		} else {
			for _, id := range admitBuckets {
				delete(reg.active, id)
			}
		}
		reg.mu.Unlock()
	}

	var lock *bucket.ExclusiveLock
	if !shared {
		var err error
		lock, err = bucket.TryExclusive(reg.store.path(bucketID))
		if err != nil {
			releaseAdmission()
			if errors.Is(err, bucket.ErrBucketBusy) {
				return nil, ErrOpInProgress
			}
			return nil, err
		}
	}

	id := uuid.NewString()
	runCtx, cancel := context.WithCancel(context.Background())
	initiatedBy := runActorFromContext(ctx)
	r := &runRecord{
		ID:           id,
		BucketID:     bucketID,
		Op:           op,
		Status:       runRunning,
		StartedAt:    time.Now().UTC(),
		InitiatedBy:  initiatedBy,
		ctx:          runCtx,
		cancel:       cancel,
		work:         fn,
		bucketLock:   lock,
		admitBuckets: admitBuckets,
		shared:       shared,
		store:        newRunStore(reg.store),
		reg:          reg,
	}
	unlock := func() {
		if lock != nil {
			_ = lock.Unlock()
		}
	}
	if request != nil {
		reqCopy := *request
		r.workerRequest = &reqCopy
		request.BucketRoot = reg.store.path(bucketID)
		request.RunID = id
		if err := request.Validate(); err != nil {
			unlock()
			releaseAdmission()
			cancel()
			return nil, fmt.Errorf("validate operation worker request: %w", err)
		}
	}
	if err := r.store.create(r); err != nil {
		_ = r.store.remove(r)
		unlock()
		releaseAdmission()
		return nil, fmt.Errorf("initialize durable run history: %w", err)
	}

	if request != nil && !shared && reg.lifecycle != nil {
		r.lifecycleMu = reg.lifecycle.lockFor(bucketID)
		r.lifecycleMu.Lock()
	}
	if request != nil {
		launched, launchErr := reg.launcher.Launch(*request, lock, r)
		if launchErr != nil {
			if r.lifecycleMu != nil {
				r.lifecycleMu.Unlock()
				r.lifecycleMu = nil
			}
			_ = r.store.remove(r)
			unlock()
			releaseAdmission()
			return nil, fmt.Errorf("start operation worker: %w", launchErr)
		}
		r.process = launched.process
		r.processDone = make(chan struct{})
		r.controlCloser = launched.controlCloser
		r.work = func(context.Context, *runRecord) error {
			return superviseWorker(*request, launched, r)
		}
	}

	reg.mu.Lock()
	reg.runs[id] = r
	if shared {
		reg.healthActive[bucketID] = id
	} else {
		for _, admitID := range admitBuckets {
			reg.active[admitID] = id
		}
	}
	reg.mu.Unlock()
	reg.bumpRuns()

	if webhookNotifyOp(op) {
		notifyRunWebhookAsync(reg.webhookCtx, reg.store.path(bucketID), reg.webhookEntries, webhookEventStarted, bucketID, op, id, "")
	}

	go reg.execute(r)
	return r, nil
}

func (reg *runRegistry) releaseExclusive(r *runRecord) {
	if r == nil {
		return
	}
	// finishRun releases before Status is visible. execute also defers this
	// after finishRun returns; a second pass would treat a new admission's
	// empty placeholder as ours and delete it.
	r.slotRelease.Do(func() { reg.releaseExclusiveSlot(r) })
}

func (reg *runRegistry) releaseExclusiveSlot(r *runRecord) {
	if r.shared {
		reg.releaseHealth(r)
		return
	}
	if r.bucketLock != nil {
		_ = r.bucketLock.Unlock()
		r.bucketLock = nil
	}
	admitBuckets := r.admitBuckets
	if len(admitBuckets) == 0 {
		admitBuckets = []string{r.BucketID}
	}
	reg.mu.Lock()
	for _, id := range admitBuckets {
		if reg.active[id] == r.ID || reg.active[id] == "" {
			delete(reg.active, id)
		}
	}
	reg.mu.Unlock()
}

func (reg *runRegistry) releaseHealth(r *runRecord) {
	reg.mu.Lock()
	if reg.healthActive[r.BucketID] == r.ID || reg.healthActive[r.BucketID] == "" {
		delete(reg.healthActive, r.BucketID)
	}
	reg.mu.Unlock()
}

func (reg *runRegistry) healthRun(bucketID string) (*runRecord, bool) {
	if reg == nil {
		return nil, false
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	id := reg.healthActive[bucketID]
	if id == "" {
		return nil, false
	}
	r := reg.runs[id]
	if r == nil || r.status() != runRunning {
		return nil, false
	}
	return r, true
}

func (r *runRecord) status() runStatus {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Status
}

func (reg *runRegistry) preemptHealth(bucketID string) {
	r, ok := reg.healthRun(bucketID)
	if !ok {
		return
	}
	_ = reg.cancel(r.ID)
	grace := reg.cancelGrace
	if grace <= 0 {
		grace = time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	_ = waitUntil(ctx, func() bool {
		_, running := reg.healthRun(bucketID)
		return !running
	})
}

// panicStackFn is debug.Stack. A real stack from this process stays under the cap.
var panicStackFn = debug.Stack

// beforeTerminalStatusHook runs on the execute goroutine after the exclusive
// slot is released and before Status is published. Tests use it to assert that
// a terminal status is not visible while the bucket is still busy.
var beforeTerminalStatusHook func(*runRegistry, *runRecord)

func (reg *runRegistry) execute(r *runRecord) {
	r.mu.Lock()
	r.Status = runRunning
	ctx := r.ctx
	fn := r.work
	r.mu.Unlock()

	var err error
	var panicValue any
	var panicStack []byte
	var kickSourceMutate bool
	var kickDeploy bool
	defer func() {
		reg.releaseExclusive(r)
		reg.scheduleRunActivitySweep()
		if kickSourceMutate && reg.afterSourceMutate != nil {
			reg.kickSourceMutate(r.BucketID)
		}
		if kickDeploy && reg.afterSuccessfulDeploy != nil {
			go reg.afterSuccessfulDeploy(r.BucketID)
		}
	}()
	defer func() {
		if recovered := recover(); recovered != nil {
			panicValue = recovered
			panicStack = panicStackFn()
			const maxPanicStack = 64 << 10
			if len(panicStack) > maxPanicStack {
				panicStack = panicStack[:maxPanicStack]
			}
		}
		if r.processDone != nil {
			close(r.processDone)
		}
		reg.finishRun(r, err, panicValue, panicStack)
		r.mu.Lock()
		kickSourceMutate = r.Status == runSucceeded &&
			(r.Op == WorkerOpPush || r.Op == WorkerOpSourceRollback)
		kickDeploy = r.Status == runSucceeded && r.Op == WorkerOpDeploy
		r.mu.Unlock()
	}()
	if r.lifecycleMu != nil {
		defer r.lifecycleMu.Unlock()
	} else if reg.lifecycle != nil && !r.shared {
		lock := reg.lifecycle.lockFor(r.BucketID)
		lock.Lock()
		defer lock.Unlock()
	}
	if fn != nil {
		err = fn(ctx, r)
	}
}

func (reg *runRegistry) finishRun(r *runRecord, err error, panicValue any, panicStack []byte) {
	now := time.Now().UTC()
	var activity bytes.Buffer
	appendAct := func(p []byte) {
		r.appendActivityLocked(p)
		_, _ = activity.Write(p)
	}

	// Lock order: ioMu before r.mu. Hold ioMu across terminal memory + disk writes
	// so concurrent appendLogBytes cannot reorder against the finish trailer.
	// Status stays non-terminal across those writes. The exclusive slot is
	// released just before Status is published: execute unlocks the lifecycle
	// mutex before finishRun, and its releaseExclusive defer runs only after
	// this function returns. Waiters that see a terminal status start the next
	// operation immediately.
	r.ioMu.Lock()
	r.mu.Lock()
	var newStatus runStatus
	var errMsg string
	switch {
	case panicValue != nil:
		newStatus = runFailed
		errMsg = fmt.Sprintf("panic: %v", panicValue)
		msg := "error: " + errMsg
		r.appendAuditLocked(msg)
		appendAct([]byte(msg + "\n"))
		if len(panicStack) > 0 {
			appendAct(panicStack)
			if panicStack[len(panicStack)-1] != '\n' {
				appendAct([]byte("\n"))
			}
		}
	case r.cancelled || (r.ctx != nil && r.ctx.Err() != nil):
		newStatus = runCancelled
		errMsg = "cancelled"
		if err != nil {
			msg := "error: " + err.Error()
			r.appendAuditLocked(msg)
			appendAct([]byte(msg + "\n"))
		}
	case err == nil:
		newStatus = runSucceeded
	default:
		newStatus = runFailed
		errMsg = err.Error()
		msg := "error: " + errMsg
		r.appendAuditLocked(msg)
		// Surface returned errors in Activity (many kive ops fail without printing to stdout/stderr).
		appendAct([]byte(msg + "\n"))
	}
	appendAct([]byte("--\n"))
	endedAt := now
	store := r.store
	manifest := runManifest{
		ID:          r.ID,
		BucketID:    r.BucketID,
		Op:          r.Op,
		Status:      newStatus,
		Error:       errMsg,
		Result:      r.Result,
		StartedAt:   r.StartedAt,
		EndedAt:     &endedAt,
		InitiatedBy: r.InitiatedBy,
		Audit:       splitLogLines(r.auditBuf.String()),
	}
	bucketID := r.BucketID
	op := r.Op
	runID := r.ID
	r.work = nil
	cancelFn := r.cancel
	r.cancel = nil
	r.finishing = true
	r.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}

	if store != nil {
		if activity.Len() > 0 {
			if writeErr := store.appendActivity(r, activity.Bytes()); writeErr != nil {
				r.mu.Lock()
				if r.persistErr == nil {
					r.persistErr = writeErr
				}
				r.mu.Unlock()
			}
		}
		if writeErr := store.writeManifest(manifest); writeErr != nil {
			r.mu.Lock()
			if r.persistErr == nil {
				r.persistErr = writeErr
			}
			r.mu.Unlock()
		}
	}

	// finishing stops further disk writes and cancels, so the slow ClickHouse
	// archival below runs without ioMu.
	r.ioMu.Unlock()
	archived, archivedLogs := reg.archiveFinishedRun(r, manifest)
	reg.storeHealthCheckHistory(r)

	reg.releaseExclusive(r)
	if beforeTerminalStatusHook != nil {
		beforeTerminalStatusHook(reg, r)
	}

	r.ioMu.Lock()
	r.mu.Lock()
	r.Status = newStatus
	r.Error = errMsg
	r.EndedAt = &endedAt
	if archived {
		r.archived = true
		r.archivedLogs = archivedLogs
	}
	r.wakeWaiters()
	persistErr := r.persistErr
	r.mu.Unlock()
	r.ioMu.Unlock()
	reg.bumpRuns()

	if persistErr != nil {
		log.Printf("server runs: persist %s: %v", r.ID, persistErr)
	}
	if webhookNotifyOp(op) {
		switch newStatus {
		case runSucceeded:
			notifyRunWebhookAsync(reg.webhookCtx, reg.store.path(bucketID), reg.webhookEntries, webhookEventSucceeded, bucketID, op, runID, "")
		case runFailed:
			notifyRunWebhookAsync(reg.webhookCtx, reg.store.path(bucketID), reg.webhookEntries, webhookEventFailed, bucketID, op, runID, errMsg)
		}
	}
}

func (reg *runRegistry) cancel(id string) error {
	reg.mu.Lock()
	r, ok := reg.runs[id]
	if !ok {
		reg.mu.Unlock()
		return fmt.Errorf("run not found")
	}
	grace := reg.cancelGrace
	reg.mu.Unlock()

	// ioMu before r.mu so cancel's durable trail cannot race finishRun's final manifest.
	r.ioMu.Lock()
	r.mu.Lock()
	if r.Status != runRunning || r.finishing {
		r.mu.Unlock()
		r.ioMu.Unlock()
		return fmt.Errorf("run not active")
	}
	cancel := r.cancel
	process := r.process
	processDone := r.processDone
	controlCloser := r.controlCloser
	r.cancelled = true
	r.appendAuditLocked("cancel requested")
	act := []byte("cancel requested\n")
	r.appendActivityLocked(act)
	store := r.store
	manifest := r.manifestLocked()
	if cancel != nil {
		cancel()
	}
	r.wakeWaiters()
	r.mu.Unlock()
	if store != nil {
		if err := store.appendActivity(r, act); err != nil {
			r.mu.Lock()
			if r.persistErr == nil {
				r.persistErr = err
			}
			r.mu.Unlock()
		}
		if err := store.writeManifest(manifest); err != nil {
			r.mu.Lock()
			if r.persistErr == nil {
				r.persistErr = err
			}
			r.mu.Unlock()
		}
	}
	r.ioMu.Unlock()
	reg.bumpRuns()

	if process != nil {
		if err := process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			r.appendAudit("cancel signal failed: " + err.Error())
		}
		if grace <= 0 {
			grace = time.Second
		}
		go func() {
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-processDone:
			case <-timer.C:
				_ = process.Kill()
				// Unblock result decode even if a descendant still holds the write end.
				if controlCloser != nil {
					_ = controlCloser.Close()
				}
			}
		}()
	}
	return nil
}

const workerReapGrace = 5 * time.Second

// shutdown cancels every active run and waits until workers are reaped (Wait
// completed and exclusive locks released). If ctx expires, remaining workers are
// force-killed and Wait is still given a short window so the parent leaves no
// zombies.
func (reg *runRegistry) shutdown(ctx context.Context) error {
	if reg == nil {
		return nil
	}
	reg.mu.Lock()
	ids := make([]string, 0, len(reg.active)+len(reg.healthActive))
	for _, id := range reg.active {
		if id != "" {
			ids = append(ids, id)
		}
	}
	for _, id := range reg.healthActive {
		if id != "" {
			ids = append(ids, id)
		}
	}
	reg.mu.Unlock()
	for _, id := range ids {
		_ = reg.cancel(id)
	}
	return reg.waitIdle(ctx)
}

func (reg *runRegistry) waitIdle(ctx context.Context) error {
	if err := waitUntil(ctx, func() bool { return reg.idle() }); err == nil {
		return nil
	}
	reg.forceKillActive()
	reapCtx, cancel := context.WithTimeout(context.Background(), workerReapGrace)
	defer cancel()
	if err := waitUntil(reapCtx, func() bool { return reg.idle() }); err != nil {
		return fmt.Errorf("drain workers: unreaped after force kill: %w", context.Cause(ctx))
	}
	return nil
}

func (reg *runRegistry) idle() bool {
	if reg == nil {
		return true
	}
	if reg.busy() {
		return false
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	for _, id := range reg.healthActive {
		if id != "" {
			return false
		}
	}
	return true
}

type killTarget struct {
	process workerProcess
	closer  io.Closer
}

func (reg *runRegistry) forceKillActive() {
	reg.mu.Lock()
	targets := make([]killTarget, 0, len(reg.active)+len(reg.healthActive))
	add := func(runID string) {
		if runID == "" {
			return
		}
		r := reg.runs[runID]
		if r == nil {
			return
		}
		r.mu.Lock()
		r.cancelled = true
		if r.cancel != nil {
			r.cancel()
		}
		targets = append(targets, killTarget{process: r.process, closer: r.controlCloser})
		r.mu.Unlock()
	}
	for _, runID := range reg.active {
		add(runID)
	}
	for _, runID := range reg.healthActive {
		add(runID)
	}
	reg.mu.Unlock()
	for _, t := range targets {
		if t.process != nil {
			_ = t.process.Kill()
		}
		if t.closer != nil {
			_ = t.closer.Close()
		}
	}
}

func waitUntil(ctx context.Context, ready func() bool) error {
	if ready() {
		return nil
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if ready() {
				return nil
			}
			return ctx.Err()
		case <-ticker.C:
			if ready() {
				return nil
			}
		}
	}
}

func execWorkerPID(p workerProcess) int {
	ep, ok := p.(*execWorkerProcess)
	if !ok || ep.cmd == nil || ep.cmd.Process == nil {
		return 0
	}
	return ep.cmd.Process.Pid
}

func runStatusDone(status runStatus) bool {
	return status == runSucceeded || status == runFailed || status == runCancelled
}

func (reg *runRegistry) readLogs(r *runRecord, after int, timeout time.Duration) (cursor int, lines []string, eof bool) {
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		status := r.Status
		store := r.store
		archived := r.archived
		archivedLogs := r.archivedLogs
		var memBuf []byte
		logBase := r.logBase
		if store == nil && !archived {
			memBuf = append([]byte(nil), r.logBuf.Bytes()...)
		}
		r.mu.Unlock()

		if archived && archivedLogs == nil && runStatusDone(status) {
			loaded := reg.loadArchivedActivity(r)
			r.mu.Lock()
			if r.archivedLogs == nil {
				r.archivedLogs = loaded
			}
			archivedLogs = r.archivedLogs
			r.mu.Unlock()
		}

		var chunk []byte
		switch {
		case archived:
			if after < 0 {
				after = 0
			}
			if after > len(archivedLogs) {
				after = len(archivedLogs)
			}
			end := after + maxActivityChunkBytes
			if end > len(archivedLogs) {
				end = len(archivedLogs)
			}
			chunk = archivedLogs[after:end]
		case store != nil:
			data, _, err := store.readActivity(r, after)
			if err != nil {
				log.Printf("server runs: read activity %s: %v", r.ID, err)
			} else {
				chunk = data
			}
		default:
			if after < logBase {
				after = logBase
			}
			rel := activityOffset(after, logBase)
			if rel < 0 {
				rel = 0
			}
			if rel > len(memBuf) {
				rel = len(memBuf)
				after = logBase + rel
			}
			chunk = memBuf[rel:]
		}
		done := runStatusDone(status)

		emitLen := len(chunk)
		if !done {
			if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
				emitLen = i + 1
			} else {
				emitLen = 0
			}
		}
		var out []byte
		if emitLen > 0 {
			out = append([]byte(nil), chunk[:emitLen]...)
		}

		if len(out) > 0 {
			return after + len(out), splitLogLines(string(out)), done
		}
		if done {
			return after, nil, true
		}

		readLogsRecheckHook(r)
		r.mu.Lock()
		status = r.Status
		done = runStatusDone(status)
		var ch chan struct{}
		if !done {
			ch = make(chan struct{}, 1)
			r.waiters = append(r.waiters, ch)
		}
		r.mu.Unlock()

		if done {
			return after, nil, true
		}
		remain := time.Until(deadline)
		if remain <= 0 {
			return after, nil, false
		}
		timer := time.NewTimer(remain)
		select {
		case <-ch:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
			r.removeWaiter(ch)
			return after, nil, false
		}
	}
}

func splitLogLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := splitLines(s)
	if len(parts) > 0 && strings.HasSuffix(s, "\n") && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			lines = append(lines, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

func appendJobSignatureSummary(r *runRecord, counts map[string]int) {
	summary := fmt.Sprintf(
		"job signatures: signed=%d unsigned=%d invalid=%d",
		counts["signed"], counts["unsigned"], counts["invalid"],
	)
	r.appendAudit(summary)
	r.appendLogBytes([]byte(summary + "\n"))
}

func (reg *runRegistry) runBuild(ctx context.Context, bucketID string, deleteSecretsKV bool) (*runRecord, error) {
	return reg.startWorker(ctx, bucketID, WorkerOpBuild, WorkerOperationArgs{Build: &WorkerBuildArgs{
		DeleteSecretsKV: deleteSecretsKV,
	}})
}

func (reg *runRegistry) runDeploy(ctx context.Context, bucketID string, jobsCSV string, force, dryRun bool) (*runRecord, error) {
	return reg.startWorker(ctx, bucketID, WorkerOpDeploy, WorkerOperationArgs{Deploy: &WorkerDeployArgs{
		Jobs: jobsCSV, Force: force, DryRun: dryRun,
	}})
}

func (reg *runRegistry) runScheduledDeploy(ctx context.Context, bucketID string) (*runRecord, error) {
	return reg.startWorker(ctx, bucketID, WorkerOpScheduledDeploy, WorkerOperationArgs{
		ScheduledDeploy: &WorkerScheduledDeployArgs{},
	})
}

func (reg *runRegistry) runHealth(ctx context.Context, bucketID string, wait bool, jobsCSV string, verbose bool, kind string, scheduled bool) (*runRecord, error) {
	_ = wait // server samples are one-shot; CLI --wait is unchanged
	return reg.startPreparedMode(ctx, bucketID, WorkerOpHealthCheck, nil, &WorkerRequest{
		Version:  WorkerProtocolVersion,
		BucketID: bucketID,
		Op:       WorkerOpHealthCheck,
		Args: WorkerOperationArgs{HealthCheck: &WorkerHealthCheckArgs{
			Wait: false, Jobs: jobsCSV, Verbose: verbose, Kind: kind, Scheduled: scheduled,
		}},
	}, true)
}

type runCommandOpts struct {
	Command       string
	Script        string
	Workers       string
	Labels        string
	Concurrency   int
	HealthCheck   bool
	IgnoreFailure bool
	Rolling       bool
}

func (reg *runRegistry) runRunCommand(ctx context.Context, bucketID string, opts runCommandOpts) (*runRecord, error) {
	if opts.Rolling && (opts.HealthCheck || opts.IgnoreFailure) {
		return nil, fmt.Errorf("rolling cannot be combined with health_check or ignore_failure")
	}
	if !opts.Rolling || opts.Concurrency != 0 {
		opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	}
	if opts.Workers != "" && opts.Labels != "" {
		return nil, fmt.Errorf("workers and labels cannot be used together")
	}
	return reg.startWorker(ctx, bucketID, WorkerOpRunCommand, WorkerOperationArgs{RunCommand: &WorkerRunCommandArgs{
		Command: opts.Command, Script: opts.Script, Workers: opts.Workers, Labels: opts.Labels, Concurrency: opts.Concurrency,
		HealthCheck: opts.HealthCheck, IgnoreFailure: opts.IgnoreFailure, Rolling: opts.Rolling,
	}})
}

type hooksOpts struct {
	Hook       string
	Job        string
	Verbose    bool
	ScriptArgs []string
}

func (reg *runRegistry) runHooks(ctx context.Context, bucketID string, opts hooksOpts) (*runRecord, error) {
	if opts.Hook == "" {
		return nil, fmt.Errorf("hook is required")
	}
	verbose := opts.Verbose
	return reg.startWorker(ctx, bucketID, WorkerOpHooks, WorkerOperationArgs{Hooks: &WorkerHooksArgs{
		Hook: opts.Hook, Job: opts.Job, Verbose: &verbose, Args: opts.ScriptArgs,
	}})
}

func (reg *runRegistry) runWorkerFacts(ctx context.Context, bucketID string, opts collect.Options) (*runRecord, error) {
	opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	return reg.startWorker(ctx, bucketID, WorkerOpWorkerFacts, WorkerOperationArgs{WorkerFacts: collectWorkerArgs(opts)})
}

func (reg *runRegistry) runWorkerUptime(ctx context.Context, bucketID string, opts collect.Options) (*runRecord, error) {
	opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	return reg.startWorker(ctx, bucketID, WorkerOpWorkerUptime, WorkerOperationArgs{WorkerUptime: collectWorkerArgs(opts)})
}

func (reg *runRegistry) runWorkerSysstat(ctx context.Context, bucketID string, opts collect.Options) (*runRecord, error) {
	opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	return reg.startWorker(ctx, bucketID, WorkerOpWorkerSysstat, WorkerOperationArgs{WorkerSysstat: collectWorkerArgs(opts)})
}

func (reg *runRegistry) runWorkerSetup(ctx context.Context, bucketID string, opts collect.Options) (*runRecord, error) {
	opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	return reg.startWorker(ctx, bucketID, WorkerOpWorkerSetup, WorkerOperationArgs{WorkerSetup: collectWorkerArgs(opts)})
}

func (reg *runRegistry) runWorkerTrust(ctx context.Context, bucketID string, opts collect.Options, force bool) (*runRecord, error) {
	opts.Concurrency = clampAPIConcurrency(opts.Concurrency)
	return reg.startWorker(ctx, bucketID, WorkerOpWorkerTrust, WorkerOperationArgs{WorkerTrust: &WorkerTrustArgs{
		Workers: opts.WorkerCSV, Labels: opts.LabelCSV, Concurrency: opts.Concurrency, Force: force,
	}})
}

func collectWorkerArgs(opts collect.Options) *WorkerCollectArgs {
	return &WorkerCollectArgs{
		Workers: opts.WorkerCSV, Labels: opts.LabelCSV, Concurrency: opts.Concurrency,
		IgnoreFailure: opts.IgnoreFailure,
	}
}

func (reg *runRegistry) runJobAction(ctx context.Context, bucketID, job, action string, forget bool, allocationsCSV string) (*runRecord, error) {
	op := "job_" + action
	if forget {
		op = WorkerOpJobStopForget
	}
	return reg.startWorker(ctx, bucketID, op, WorkerOperationArgs{JobAction: &WorkerJobActionArgs{
		Job: job, Allocations: allocationsCSV,
	}})
}

// kickSourceMutate runs afterSourceMutate on one worker, coalescing bursts per bucket.
func (reg *runRegistry) kickSourceMutate(bucketID string) {
	if reg == nil || reg.afterSourceMutate == nil || bucketID == "" {
		return
	}
	reg.sourceMu.Lock()
	if reg.sourcePending == nil {
		reg.sourcePending = map[string]struct{}{}
	}
	reg.sourcePending[bucketID] = struct{}{}
	start := reg.sourceKick == nil
	if start {
		reg.sourceKick = make(chan struct{}, 1)
	}
	kick := reg.sourceKick
	reg.sourceMu.Unlock()
	if start {
		go reg.runSourceMutate()
	}
	select {
	case kick <- struct{}{}:
	default:
	}
}

func (reg *runRegistry) runSourceMutate() {
	for range reg.sourceKick {
		for {
			reg.sourceMu.Lock()
			if len(reg.sourcePending) == 0 {
				reg.sourceMu.Unlock()
				break
			}
			var bucketID string
			for bucketID = range reg.sourcePending {
				break
			}
			delete(reg.sourcePending, bucketID)
			fn := reg.afterSourceMutate
			reg.sourceMu.Unlock()
			if fn != nil {
				fn(bucketID)
			}
		}
	}
}

func (reg *runRegistry) runGC(ctx context.Context, bucketID string, retainDays int, sourceRevisionPins []string, force bool) (*runRecord, error) {
	if retainDays < 0 {
		retainDays = 0
	}
	return reg.startWorker(ctx, bucketID, WorkerOpGC, WorkerOperationArgs{GC: &WorkerGCArgs{
		RetainDays:         retainDays,
		SourceRevisionPins: sourceRevisionPins,
		Force:              force,
	}})
}

func (reg *runRegistry) runInit(ctx context.Context, bucketID string) (*runRecord, error) {
	return reg.startWorker(ctx, bucketID, WorkerOpInit, WorkerOperationArgs{Init: &WorkerInitArgs{}})
}

func (reg *runRegistry) runPromote(ctx context.Context, bucketID string, args WorkerPromoteArgs) (*runRecord, error) {
	return reg.startWorker(ctx, bucketID, WorkerOpPromote, WorkerOperationArgs{Promote: &args}, args.SourceBucketID)
}
