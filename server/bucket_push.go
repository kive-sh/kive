// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"kive/buildinfo"
	"kive/data"
	"kive/snapshot"
	"kive/sourcerevision"
	"kive/store"

	"golang.org/x/sys/unix"
)

const (
	pushContentType       = "application/vnd.kive.bundle+tar"
	maxPushExpandedBytes  = int64(1 << 30)
	maxPushEntries        = int64(100_000)
	pushUploadPrefix      = ".kive-push-upload-"
	pushRollbackPrefix    = ".kive-push-rollback-"
	pushRollbackStateFile = ".state.json"
)

// maxPushBytes caps an uploaded bundle. Tests lower it; the default stays the
// snapshot limit, which is too large to exceed in a unit test.
var maxPushBytes = snapshot.MaxPushBundleBytes

// openPushBundleFile creates the upload tar. Tests substitute a failure the
// temp directory created just above cannot be made to produce.
var openPushBundleFile = os.OpenFile

// ErrPushRevisionCapacity is returned when consumer markers exist and the
// promotable (succeeded+changed) revision set is already at RetentionCount.
var ErrPushRevisionCapacity = errors.New("push rejected: consumer markers exist and promotable revisions are at capacity (50); promote, delete markers, or run gc before pushing again")

func (s *Server) checkPushRevisionCapacity(bucketID string) error {
	root := s.store.path(bucketID)
	hasMarkers, err := sourcerevision.HasAnyMarkers(root)
	if err != nil {
		return err
	}
	if !hasMarkers {
		return nil
	}
	var count int
	err = s.store.withDB(bucketID, func(tx store.Tx) error {
		n, err := data.CountPromotableSourceRevisions(tx)
		if err != nil {
			return err
		}
		count = n
		return nil
	})
	if err != nil {
		return err
	}
	if count >= sourcerevision.RetentionCount {
		return ErrPushRevisionCapacity
	}
	return nil
}

type pushRollbackState struct {
	BucketID string `json:"bucket_id"`
	State    string `json:"state"`
}

func (s *Server) handlePush(w http.ResponseWriter, r *http.Request) {
	mediaType := strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])
	if mediaType != pushContentType {
		writeError(w, http.StatusUnsupportedMediaType, "content type must be "+pushContentType)
		return
	}
	if r.ContentLength > maxPushBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "push bundle exceeds maximum size")
		return
	}
	bucketID := r.PathValue("bucketId")
	if _, err := s.store.get(bucketID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err := s.checkPushRevisionCapacity(bucketID); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	uploadDir, err := os.MkdirTemp(s.store.root, pushUploadPrefix)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	tarPath := filepath.Join(uploadDir, sourcerevision.BundleTarName)
	file, err := openPushBundleFile(tarPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	limited := io.LimitReader(r.Body, maxPushBytes+1)
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), limited)
	closeErr := file.Close()
	_ = r.Body.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusBadRequest, "read push bundle failed")
		return
	}
	if written > maxPushBytes {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusRequestEntityTooLarge, "push bundle exceeds maximum size")
		return
	}
	if available, err := availableDiskBytesFn(s.store.root); err == nil && available < written*3 {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusInsufficientStorage, "insufficient disk space for push staging and rollback")
		return
	}
	pushHash := fmt.Sprintf("%x", hasher.Sum(nil))
	q := r.URL.Query()
	runBuild := q.Get("build") == "1" || strings.EqualFold(q.Get("build"), "true")
	runDeploy := q.Get("deploy") == "1" || strings.EqualFold(q.Get("deploy"), "true")
	if runDeploy {
		runBuild = true
	}
	label := sourcerevision.NormalizeLabel(q.Get("label"))
	if err := sourcerevision.ValidateLabel(label); err != nil {
		_ = os.RemoveAll(uploadDir)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.startWorker(r.Context(), bucketID, WorkerOpPush, WorkerOperationArgs{Push: &WorkerPushArgs{
		BundlePath: tarPath,
		UploadDir:  uploadDir,
		Hash:       pushHash,
		Label:      label,
		Build:      runBuild,
		Deploy:     runDeploy,
	}})
	if err != nil {
		_ = os.RemoveAll(uploadDir)
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleListSourceRevisions(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")
	if _, err := s.store.get(bucketID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	state, err := loadSourceRevisionState(s.store.path(bucketID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sourceRevisionPublicView(state))
}

func (s *Server) handleSourceRollback(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")
	if _, err := s.store.get(bucketID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	var body struct {
		Revision string `json:"revision"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.startSourceRollback(r.Context(), bucketID, body.Revision)
	if err != nil {
		var httpErr *rollbackHTTPError
		if errors.As(err, &httpErr) {
			writeError(w, httpErr.status, err.Error())
			return
		}
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

type rollbackHTTPError struct {
	status int
	err    error
}

func (e *rollbackHTTPError) Error() string { return e.err.Error() }
func (e *rollbackHTTPError) Unwrap() error { return e.err }

func rollbackErr(status int, err error) error {
	return &rollbackHTTPError{status: status, err: err}
}

func (s *Server) startSourceRollback(ctx context.Context, bucketID, revision string) (*runRecord, error) {
	state, err := loadSourceRevisionState(s.store.path(bucketID))
	if err != nil {
		return nil, rollbackErr(http.StatusInternalServerError, err)
	}
	target, err := resolveRollbackRevision(state, revision)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "already current") {
			status = http.StatusConflict
		}
		return nil, rollbackErr(status, err)
	}
	if !revisionArtifactPresent(s.store.path(bucketID), target) {
		return nil, rollbackErr(http.StatusBadRequest, fmt.Errorf("source revision %s artifact missing", target))
	}
	if available, err := availableDiskBytesFn(s.store.root); err == nil {
		revDir := sourceRevisionDir(s.store.path(bucketID), target)
		var artifactSize int64
		if info, statErr := os.Stat(filepath.Join(revDir, sourceRevisionBundleTarName)); statErr == nil {
			artifactSize = info.Size()
		}
		if artifactSize > 0 && available < artifactSize*2 {
			return nil, rollbackErr(http.StatusInsufficientStorage, errors.New("insufficient disk space for source rollback"))
		}
	}
	return s.runs.startWorker(ctx, bucketID, WorkerOpSourceRollback, WorkerOperationArgs{
		SourceRollback: &WorkerSourceRollbackArgs{RevisionHash: target},
	})
}

func validatePushBundle(metaPath string) (data.BundleMeta, error) {
	meta, err := snapshot.ReadPushBundleMeta(metaPath)
	if err != nil {
		return data.BundleMeta{}, fmt.Errorf("validate source bundle: %w", err)
	}
	if meta.BundleVersion != data.CurrentBundleVersion {
		return data.BundleMeta{}, fmt.Errorf(
			"unsupported bundle version %d (server supports %d; producer %s; server %s)",
			meta.BundleVersion, data.CurrentBundleVersion, meta.BuildGitHash, buildinfo.Hash(),
		)
	}
	if meta.BuildGitHash == "" {
		return data.BundleMeta{}, fmt.Errorf("source bundle is missing producer build hash")
	}
	return meta, nil
}

func checkPushBundleLimits(entries, expanded int64) error {
	if entries > maxPushEntries {
		return fmt.Errorf("source bundle contains %d entries; maximum is %d", entries, maxPushEntries)
	}
	if expanded > maxPushExpandedBytes {
		return fmt.Errorf("source bundle expands to %d bytes; maximum is %d", expanded, maxPushExpandedBytes)
	}
	return nil
}

// commitPushedSource atomically replaces live source. On success it returns the
// crash-recovery backup directory containing the previous source tree; the caller
// must archive it into the revision store (when needed) and remove it.
func commitPushedSource(root, bucketID, stage string) (backup string, err error) {
	bucketDir := filepath.Join(root, bucketID)
	backup, err = os.MkdirTemp(root, pushRollbackPrefix+bucketID+"-")
	if err != nil {
		return "", err
	}
	state := pushRollbackState{BucketID: bucketID, State: "moving"}
	if err := writePushRollbackState(backup, state); err != nil {
		_ = os.RemoveAll(backup)
		return "", err
	}
	rollback := func() {
		_ = restorePushRollback(backup, state)
	}

	preserved := map[string]bool{
		"data": true, "logs": true, "secrets": true, "bucket.json": true,
		promotionConfName: true,
		webhookJSONName:   true,
		observeConfName:   true,
		sourceKiveDir:     true,
	}
	entries, err := os.ReadDir(bucketDir)
	if err != nil {
		rollback()
		return "", err
	}
	for _, entry := range entries {
		if preserved[entry.Name()] {
			continue
		}
		if err := os.Rename(filepath.Join(bucketDir, entry.Name()), filepath.Join(backup, entry.Name())); err != nil {
			rollback()
			return "", fmt.Errorf("stage old source %s: %w", entry.Name(), err)
		}
	}
	for _, name := range []string{"kive.conf", "workspace"} {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(bucketDir, name)); err != nil {
			rollback()
			return "", fmt.Errorf("install pushed %s: %w", name, err)
		}
	}
	// templates/ is optional, so a source bundle without templates stages none.
	if err := renamePushedTemplates(
		filepath.Join(stage, "templates"),
		filepath.Join(bucketDir, "templates"),
	); err != nil && !os.IsNotExist(err) {
		rollback()
		return "", fmt.Errorf("install pushed templates: %w", err)
	}
	if err := installStagedPromotion(root, bucketID, stage); err != nil {
		rollback()
		return "", err
	}
	if err := installStagedWebhook(bucketDir, stage); err != nil {
		rollback()
		return "", err
	}
	if err := installStagedObserve(bucketDir, stage); err != nil {
		rollback()
		return "", err
	}
	// When the push omitted observe.conf (and none was preserved), try Wave1
	// auto-provision once both observe jobs are deployed. Best-effort: never fail the push.
	if err := (bucketStore{root: root}).ensureAutoObserveConf(bucketID); err != nil {
		log.Printf("auto observe.conf for bucket %s after push: %v", bucketID, err)
	}
	state.State = "committed"
	if err := writePushRollbackState(backup, state); err != nil {
		rollback()
		return "", err
	}
	return backup, nil
}

// installStagedPromotion replaces live promotion.conf when the push stage includes one.
// When the stage has no promotion.conf, the preserved live file is left unchanged.
func installStagedPromotion(root, bucketID, stage string) error {
	staged := filepath.Join(stage, promotionConfName)
	raw, err := os.ReadFile(staged)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read staged promotion.conf: %w", err)
	}
	cfg, err := ParsePromotionConf(staged, raw)
	if err != nil {
		return fmt.Errorf("promotion.conf: %w", err)
	}
	store := bucketStore{root: root}
	if err := store.writePromotion(bucketID, &cfg); err != nil {
		return err
	}
	return nil
}

// installStagedWebhook replaces live webhook.conf when the push stage includes one.
// When the stage has no webhook.conf, the preserved live file is left unchanged.
func installStagedWebhook(bucketDir, stage string) error {
	cfg, present, err := loadBucketWebhookConf(stage)
	if err != nil {
		return fmt.Errorf("webhook.conf: %w", err)
	}
	if !present {
		return nil
	}
	if err := writeBucketWebhook(bucketDir, cfg); err != nil {
		return fmt.Errorf("webhook.conf: %w", err)
	}
	return nil
}

// installStagedObserve replaces live observe.conf when the push stage includes one.
// When the stage has no observe.conf, the preserved live file is left unchanged.
func installStagedObserve(bucketDir, stage string) error {
	cfg, err := loadBucketObserveConf(stage)
	if err != nil {
		return fmt.Errorf("observe.conf: %w", err)
	}
	if !cfg.FilePresent {
		return nil
	}
	if err := writeBucketObserve(bucketDir, cfg); err != nil {
		return fmt.Errorf("observe.conf: %w", err)
	}
	return nil
}

// renamePushedTemplates moves staged templates into the bucket. Tests replace
// it because a missing templates directory is IsNotExist, and a present one
// renames inside a writable tree.
var renamePushedTemplates = os.Rename

// marshalRollbackState encodes rollback state. A plain struct cannot fail
// json.Marshal, so tests replace this to cover the error return.
var marshalRollbackState = json.Marshal

func writePushRollbackState(dir string, state pushRollbackState) error {
	encoded, err := marshalRollbackState(state)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, pushRollbackStateFile+".tmp")
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, pushRollbackStateFile))
}

func restorePushRollback(backup string, state pushRollbackState) error {
	bucketDir := filepath.Join(filepath.Dir(backup), state.BucketID)
	entries, err := os.ReadDir(backup)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == pushRollbackStateFile || entry.Name() == pushRollbackStateFile+".tmp" {
			continue
		}
		live := filepath.Join(bucketDir, entry.Name())
		_ = os.RemoveAll(live)
		if err := os.Rename(filepath.Join(backup, entry.Name()), live); err != nil {
			return err
		}
	}
	return os.RemoveAll(backup)
}

func recoverPushArtifacts(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(root, entry.Name())
		if strings.HasPrefix(entry.Name(), pushUploadPrefix) {
			if err := os.RemoveAll(full); err != nil {
				return err
			}
			continue
		}
		if !strings.HasPrefix(entry.Name(), pushRollbackPrefix) {
			continue
		}
		encoded, err := os.ReadFile(filepath.Join(full, pushRollbackStateFile))
		if err != nil {
			return fmt.Errorf("recover push rollback %s: %w", entry.Name(), err)
		}
		var state pushRollbackState
		if err := json.Unmarshal(encoded, &state); err != nil {
			return err
		}
		if state.State == "committed" {
			bucketDir := filepath.Join(root, state.BucketID)
			if _, err := os.Stat(bucketDir); err == nil {
				_, _ = archivePushBackupIntoRevisions(bucketDir, full)
			}
			if err := os.RemoveAll(full); err != nil {
				return err
			}
			continue
		}
		if err := restorePushRollback(full, state); err != nil {
			return err
		}
	}
	return nil
}

// availableDiskBytesFn reports free bytes. Tests replace it to reach the
// insufficient-storage branches without filling the disk.
var availableDiskBytesFn = availableDiskBytes

func availableDiskBytes(root string) (int64, error) {
	var stat unix.Statfs_t
	if err := unix.Statfs(root, &stat); err != nil {
		return 0, err
	}
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
