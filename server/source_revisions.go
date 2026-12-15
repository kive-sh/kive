// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/gc"
	"kive/snapshot"
	"kive/sourcerevision"
	"kive/store"
)

const sourceKiveDir = sourcerevision.KiveDir

type sourceRevisionEntry = sourcerevision.Entry
type sourceRevisionState = sourcerevision.State

const (
	sourceRevisionsDirName      = sourcerevision.DirName
	sourceRevisionStateFile     = sourcerevision.StateFile
	sourceRevisionBundleTarName = sourcerevision.BundleTarName
	sourceRevisionTreeDirName   = sourcerevision.TreeDirName
	sourceRevisionMetaFile      = sourcerevision.MetaFile
	sourceRevisionKindBundle    = sourcerevision.KindBundle
	sourceRevisionKindTree      = sourcerevision.KindTree
)

func sourceRevisionsRoot(bucketDir string) string {
	return sourcerevision.Root(bucketDir)
}

func sourceRevisionStatePath(bucketDir string) string {
	return sourcerevision.StatePath(bucketDir)
}

func sourceRevisionDir(bucketDir, hash string) string {
	return sourcerevision.Dir(bucketDir, hash)
}

// loadRevisionStateFn reads revision state. Tests replace it to fail a load
// that follows a successful write of the same file.
var loadRevisionStateFn = func(bucketDir string) (sourceRevisionState, error) {
	return sourcerevision.LoadState(bucketDir)
}

// saveRevisionStateFn writes revision state. Tests replace it to fail a save
// that follows a successful write in the same directory.
var saveRevisionStateFn = func(bucketDir string, state sourceRevisionState) error {
	return sourcerevision.SaveState(bucketDir, state)
}

// revisionRel is filepath.Rel. On Linux a walk path under root does not fail Rel.
var revisionRel = filepath.Rel

// renameRevisionBundle renames a staged bundle into place. Tests replace it
// because a same-directory rename of a file we just created does not fail.
var renameRevisionBundle = os.Rename

// copyArchivedSourceTree copies a hashed backup into the revision store.
// Hash and copy walk the same tree, so tests replace this to fail the copy.
var copyArchivedSourceTree = copySourceTree

// hashFileLstat stats a path the walk already visited. Tests replace it
// because that second stat does not fail while the file is still there.
var hashFileLstat = os.Lstat

// hasAnySourceMarkers and retainedSourceHashes wrap marker and state reads
// that succeed whenever the earlier marker and prune steps succeeded.
var hasAnySourceMarkers = sourcerevision.HasAnyMarkers
var retainedSourceHashes = sourcerevision.RetainedHashes

func loadSourceRevisionState(bucketDir string) (sourceRevisionState, error) {
	return loadRevisionStateFn(bucketDir)
}

func saveSourceRevisionState(bucketDir string, state sourceRevisionState) error {
	return saveRevisionStateFn(bucketDir, state)
}

func persistPushRevision(bucketDir, bundlePath, hash, label string, meta data.BundleMeta) error {
	decoded, err := hex.DecodeString(hash)
	if err != nil || len(decoded) != 32 {
		return fmt.Errorf("invalid push revision hash")
	}
	label, err = resolvePushRevisionLabel(bucketDir, hash, label)
	if err != nil {
		return err
	}
	dir := sourceRevisionDir(bucketDir, hash)
	if _, err := os.Stat(filepath.Join(dir, sourceRevisionBundleTarName)); err == nil {
		// Re-push of byte-identical content (hash is content-derived). Preserve
		// the original CreatedAt (retention ordering) and BuildResult (do not
		// demote an already-succeeded revision to pending) — upsert keeps the
		// existing values when these fields are left empty.
		entry := sourceRevisionEntry{
			PushHash:          hash,
			ProducerBuildHash: meta.BuildGitHash,
			BundleVersion:     meta.BundleVersion,
			Label:             label,
			Kind:              sourceRevisionKindBundle,
		}
		if err := upsertRevisionEntry(bucketDir, entry); err != nil {
			return err
		}
		state, err := loadSourceRevisionState(bucketDir)
		if err != nil {
			return err
		}
		for _, rev := range state.Revisions {
			if rev.PushHash == hash {
				return writeRevisionMeta(dir, rev)
			}
		}
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, sourceRevisionBundleTarName)
	tmp := dst + ".tmp"
	if err := copyFileRegular(bundlePath, tmp); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	if err := renameRevisionBundle(tmp, dst); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	entry := sourceRevisionEntry{
		PushHash:          hash,
		ProducerBuildHash: meta.BuildGitHash,
		BundleVersion:     meta.BundleVersion,
		Label:             label,
		CreatedAt:         time.Now().UTC().Format(time.RFC3339),
		BuildResult:       "pending",
		Kind:              sourceRevisionKindBundle,
	}
	if err := writeRevisionMeta(dir, entry); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return upsertRevisionEntry(bucketDir, entry)
}

// resolvePushRevisionLabel normalizes, validates, and enforces uniqueness.
// On identical re-push with an empty request label, the existing label is kept.
// Once a label is set for a content hash, a different non-empty label is rejected.
func resolvePushRevisionLabel(bucketDir, hash, requested string) (string, error) {
	label := sourcerevision.NormalizeLabel(requested)
	if err := sourcerevision.ValidateLabel(label); err != nil {
		return "", err
	}
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return "", err
	}
	existing := sourcerevision.LabelForRevision(state, hash)
	if label == "" {
		return existing, nil
	}
	if existing != "" && label != existing {
		return "", fmt.Errorf(
			"revision label cannot be changed for existing content (have %q, requested %q)",
			existing, label,
		)
	}
	if sourcerevision.LabelInUse(state, label, hash) {
		return "", fmt.Errorf("revision label %q is already used by another retained revision", label)
	}
	return label, nil
}

// marshalRevisionMeta encodes revision meta. A plain struct cannot fail
// json.MarshalIndent, so tests replace this to cover the error return.
var marshalRevisionMeta = json.MarshalIndent

func writeRevisionMeta(dir string, entry sourceRevisionEntry) error {
	encoded, err := marshalRevisionMeta(entry, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, sourceRevisionMetaFile+".tmp")
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, sourceRevisionMetaFile))
}

func upsertRevisionEntry(bucketDir string, entry sourceRevisionEntry) error {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return err
	}
	found := false
	for i := range state.Revisions {
		if state.Revisions[i].PushHash == entry.PushHash {
			if entry.BuildResult == "" {
				entry.BuildResult = state.Revisions[i].BuildResult
			}
			if entry.CreatedAt == "" {
				entry.CreatedAt = state.Revisions[i].CreatedAt
			}
			if entry.Kind == "" {
				entry.Kind = state.Revisions[i].Kind
			}
			if entry.Label == "" {
				entry.Label = state.Revisions[i].Label
			}
			state.Revisions[i] = entry
			found = true
			break
		}
	}
	if !found {
		state.Revisions = append(state.Revisions, entry)
	}
	return saveSourceRevisionState(bucketDir, state)
}

func setSourceRevisionPointers(bucketDir, current, lastSuccessful string, buildResult string) error {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return err
	}
	if current != "" {
		state.Current = current
	}
	if lastSuccessful != "" {
		state.LastSuccessful = lastSuccessful
	}
	if current != "" && buildResult != "" {
		for i := range state.Revisions {
			if state.Revisions[i].PushHash == current {
				// Never downgrade an already-decided build result back to
				// pending (e.g. re-pushing byte-identical content that already
				// built); that would make the revision listing lie. Terminal
				// results from a build still overwrite normally.
				if buildResult == "pending" &&
					state.Revisions[i].BuildResult != "" &&
					state.Revisions[i].BuildResult != "pending" {
					break
				}
				state.Revisions[i].BuildResult = buildResult
				_ = writeRevisionMeta(sourceRevisionDir(bucketDir, current), state.Revisions[i])
				break
			}
		}
	}
	if err := saveSourceRevisionState(bucketDir, state); err != nil {
		return err
	}
	return pruneSourceRevisions(bucketDir)
}

func markSourceRevisionBuildResult(bucketDir, hash, buildResult string) error {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return err
	}
	for i := range state.Revisions {
		if state.Revisions[i].PushHash == hash {
			state.Revisions[i].BuildResult = buildResult
			_ = writeRevisionMeta(sourceRevisionDir(bucketDir, hash), state.Revisions[i])
			break
		}
	}
	if buildResult == "succeeded" {
		state.LastSuccessful = hash
	}
	if err := saveSourceRevisionState(bucketDir, state); err != nil {
		return err
	}
	return pruneSourceRevisions(bucketDir)
}

// markCurrentSourceRevisionBuildResult updates build_result for the current
// source revision pointer. No-op when no revisions are tracked yet.
func markCurrentSourceRevisionBuildResult(bucketDir, buildResult string) error {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(state.Current)
	if hash == "" {
		return nil
	}
	return markSourceRevisionBuildResult(bucketDir, hash, buildResult)
}

func revisionArtifactPresent(bucketDir, hash string) bool {
	return sourcerevision.ArtifactPresent(bucketDir, hash)
}

// retainPromotedSourceRevision copies the upstream source-revision artifact onto
// the target bucket (same content hash) and sets current/last_successful so this
// bucket's deploy_history rows carry a real source_revision. Without this,
// promotion chains (deploy → test → uat → prod) break after the first hop because
// intermediate tiers never become holders of the revision they run.
func retainPromotedSourceRevision(targetBucketDir, sourceBucketDir, hash string) error {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return fmt.Errorf("promoted source revision hash is required")
	}
	if err := copySourceRevisionArtifact(sourceBucketDir, targetBucketDir, hash); err != nil {
		return err
	}
	entry, err := sourceRevisionEntryFromDir(sourceRevisionDir(sourceBucketDir, hash), hash)
	if err != nil {
		return err
	}
	entry.BuildResult = "succeeded"
	if err := upsertRevisionEntry(targetBucketDir, entry); err != nil {
		return err
	}
	return setSourceRevisionPointers(targetBucketDir, hash, hash, "succeeded")
}

func copySourceRevisionArtifact(sourceBucketDir, targetBucketDir, hash string) error {
	if revisionArtifactPresent(targetBucketDir, hash) {
		return nil
	}
	if !revisionArtifactPresent(sourceBucketDir, hash) {
		return fmt.Errorf("source revision %s not found on source bucket", hash)
	}
	src := sourceRevisionDir(sourceBucketDir, hash)
	dst := sourceRevisionDir(targetBucketDir, hash)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return copyDirRegular(src, dst)
}

func sourceRevisionEntryFromDir(revDir, hash string) (sourceRevisionEntry, error) {
	entry := sourceRevisionEntry{PushHash: hash}
	metaPath := filepath.Join(revDir, sourceRevisionMetaFile)
	if encoded, err := os.ReadFile(metaPath); err == nil {
		if err := json.Unmarshal(encoded, &entry); err != nil {
			return sourceRevisionEntry{}, fmt.Errorf("parse source revision meta: %w", err)
		}
		entry.PushHash = hash
		return entry, nil
	}
	if _, err := os.Stat(filepath.Join(revDir, sourceRevisionBundleTarName)); err == nil {
		entry.Kind = sourceRevisionKindBundle
	} else if info, err := os.Stat(filepath.Join(revDir, sourceRevisionTreeDirName)); err == nil && info.IsDir() {
		entry.Kind = sourceRevisionKindTree
	} else {
		return sourceRevisionEntry{}, fmt.Errorf("source revision %s has no artifact", hash)
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return entry, nil
}

func archivePushBackupIntoRevisions(bucketDir, backupDir string) (string, error) {
	state, err := loadSourceRevisionState(bucketDir)
	if err != nil {
		return "", err
	}
	if state.Current != "" && revisionArtifactPresent(bucketDir, state.Current) {
		return state.Current, nil
	}
	hasSource := false
	for _, name := range []string{"kive.conf", "workspace", "templates"} {
		if _, err := os.Stat(filepath.Join(backupDir, name)); err == nil {
			hasSource = true
			break
		}
	}
	if !hasSource {
		return "", nil
	}
	hash, err := hashSourceTree(backupDir)
	if err != nil {
		return "", err
	}
	if revisionArtifactPresent(bucketDir, hash) {
		return hash, upsertRevisionEntry(bucketDir, sourceRevisionEntry{
			PushHash:    hash,
			CreatedAt:   time.Now().UTC().Format(time.RFC3339),
			BuildResult: "succeeded",
			Kind:        sourceRevisionKindTree,
		})
	}
	dir := sourceRevisionDir(bucketDir, hash)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	treeDst := filepath.Join(dir, sourceRevisionTreeDirName)
	if err := copyArchivedSourceTree(backupDir, treeDst); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	entry := sourceRevisionEntry{
		PushHash:    hash,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
		BuildResult: "succeeded",
		Kind:        sourceRevisionKindTree,
	}
	if err := writeRevisionMeta(dir, entry); err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	if err := upsertRevisionEntry(bucketDir, entry); err != nil {
		return "", err
	}
	state, err = loadSourceRevisionState(bucketDir)
	if err != nil {
		return "", err
	}
	if state.LastSuccessful == "" {
		state.LastSuccessful = hash
		if err := saveSourceRevisionState(bucketDir, state); err != nil {
			return "", err
		}
	}
	return hash, nil
}

func hashSourceTree(root string) (string, error) {
	h := sha256.New()
	var paths []string
	for _, name := range []string{"kive.conf", "workspace", "templates"} {
		base := filepath.Join(root, name)
		if _, err := os.Lstat(base); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if err := filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			rel, err := revisionRel(root, path)
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			paths = append(paths, rel)
			return nil
		}); err != nil {
			return "", err
		}
	}
	sort.Strings(paths)
	for _, rel := range paths {
		info, err := hashFileLstat(filepath.Join(root, rel))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\n%d\n", filepath.ToSlash(rel), info.Size())
		f, err := os.Open(filepath.Join(root, rel))
		if err != nil {
			return "", err
		}
		_, copyErr := io.Copy(h, f)
		_ = f.Close()
		if copyErr != nil {
			return "", copyErr
		}
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func copySourceTree(srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"kive.conf", "workspace", "templates"} {
		src := filepath.Join(srcRoot, name)
		info, err := os.Lstat(src)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		dst := filepath.Join(dstRoot, name)
		if info.IsDir() {
			if err := copyDirRegular(src, dst); err != nil {
				return err
			}
			continue
		}
		if err := copyFileRegular(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func copyDirRegular(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := revisionRel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported source entry %s", path)
		}
		return copyFileRegular(path, target)
	})
}

// statCopiedFile stats an opened source file. Tests replace it because a
// successful Open almost never fails Stat.
var statCopiedFile = func(f *os.File) (os.FileInfo, error) { return f.Stat() }

// openPruneStore opens the catalog for revision GC. Tests replace it because
// a readable bucket database does not fail Open with a non-initialization error.
var openPruneStore = data.OpenBucketStoreAt

// beginPruneTx starts the prune transaction. Tests replace it because a
// healthy sqlite connection does not fail Begin.
var beginPruneTx = func(db store.DB) (store.Tx, error) {
	return db.Begin(context.Background())
}

func copyFileRegular(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := statCopiedFile(in)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// pruneSourceRevisions runs push/build/rollback-time source-revision pruning.
// It uses the same pin collection + history reconciliation as GC.
func pruneSourceRevisions(bucketDir string) error {
	peerPins, err := sourceRevisionPeerPins(bucketDir)
	if err != nil {
		return err
	}
	db, err := openPruneStore(bucketDir, true)
	if err == nil {
		defer func() { _ = db.Close() }()
		tx, err := beginPruneTx(db)
		if err != nil {
			return err
		}
		err = gc.PruneSourceRevisionsAndHistory(tx, bucketDir, peerPins)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	}
	if !errors.Is(err, bucket.ErrNotInitialized) {
		return err
	}
	return pruneSourceRevisionsWithoutCatalog(bucketDir, peerPins)
}

func pruneSourceRevisionsWithoutCatalog(bucketDir string, peerPins []string) error {
	state, err := data.LoadPromotionState(bucketDir)
	if err != nil {
		return err
	}
	markerPins, err := sourcerevision.MarkerSourceRevisions(bucketDir)
	if err != nil {
		return err
	}
	pins := gc.MergeSourceRevisionPins(data.PromotionHistorySourceRevisions(state), nil, peerPins, markerPins)
	hasMarkers, err := hasAnySourceMarkers(bucketDir)
	if err != nil {
		return err
	}
	keepNewest := 0
	if !hasMarkers {
		keepNewest = sourcerevision.RetentionCount
	}
	if err := sourcerevision.Prune(bucketDir, sourcerevision.PruneOptions{
		ExtraPins:  pins,
		KeepNewest: keepNewest,
	}); err != nil {
		return err
	}
	kept, err := retainedSourceHashes(bucketDir)
	if err != nil {
		return err
	}
	_, err = data.PrunePromotionStateKeepingRevisions(bucketDir, kept)
	return err
}

func sourceRevisionPeerPins(bucketDir string) ([]string, error) {
	selfID := filepath.Base(bucketDir)
	peers, err := peerBucketDirs(filepath.Dir(bucketDir), selfID)
	if err != nil {
		return nil, err
	}
	return data.SourceRevisionPinsFromPeerPromotion(peers, selfID)
}

// peerBucketDirs lists sibling bucket directories under storeRoot, excluding self.
func peerBucketDirs(storeRoot, selfID string) ([]string, error) {
	entries, err := os.ReadDir(storeRoot)
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || e.Name() == selfID {
			continue
		}
		dirs = append(dirs, filepath.Join(storeRoot, e.Name()))
	}
	return dirs, nil
}

func materializeSourceRevision(bucketDir, hash, stage string) error {
	dir := sourceRevisionDir(bucketDir, hash)
	tarPath := filepath.Join(dir, sourceRevisionBundleTarName)
	if _, err := os.Stat(tarPath); err == nil {
		extractDir, err := os.MkdirTemp(filepath.Dir(stage), "bundle-extract-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(extractDir) }()
		if err := snapshot.UnpackPushBundle(tarPath, extractDir, snapshot.MaxPushBundleBytes); err != nil {
			return err
		}
		if err := snapshot.CopyPushTarSourceFiles(extractDir, stage); err != nil {
			return err
		}
		return nil
	}
	tree := filepath.Join(dir, sourceRevisionTreeDirName)
	if info, err := os.Stat(tree); err == nil && info.IsDir() {
		return copySourceTree(tree, stage)
	}
	return fmt.Errorf("source revision %s not found", hash)
}

func resolveRollbackRevision(state sourceRevisionState, requested string) (string, error) {
	target := strings.TrimSpace(requested)
	if target == "" {
		target = state.LastSuccessful
	}
	if target == "" {
		return "", fmt.Errorf("no last successful source revision to roll back to")
	}
	if target == state.Current {
		return "", fmt.Errorf("source revision %s is already current", target)
	}
	found := false
	for _, entry := range state.Revisions {
		if entry.PushHash == target {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("source revision %s is not retained", target)
	}
	return target, nil
}

func sourceRevisionPublicView(state sourceRevisionState) map[string]any {
	revisions := make([]map[string]any, 0, len(state.Revisions))
	for i := len(state.Revisions) - 1; i >= 0; i-- {
		entry := state.Revisions[i]
		row := map[string]any{
			"push_hash":           entry.PushHash,
			"producer_build_hash": entry.ProducerBuildHash,
			"bundle_version":      entry.BundleVersion,
			"created_at":          entry.CreatedAt,
			"build_result":        entry.BuildResult,
			"kind":                entry.Kind,
		}
		if label := sourcerevision.NormalizeLabel(entry.Label); label != "" {
			row["label"] = label
		}
		revisions = append(revisions, row)
	}
	return map[string]any{
		"current":         state.Current,
		"last_successful": state.LastSuccessful,
		"revisions":       revisions,
	}
}
