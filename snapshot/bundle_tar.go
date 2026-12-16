// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package snapshot

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kive/data"
	"kive/workspace"
)

const (
	// PushBundleMetaName is the sidecar member in a push tar.
	PushBundleMetaName = "bundle.json"
	// PushKiveConfName is the kive.conf member in a push tar.
	PushKiveConfName = "kive.conf"
	// PushWorkersConfName is the workspace/workers.conf member.
	PushWorkersConfName = "workspace/workers.conf"
	// PushBucketConfName is the optional workspace/bucket.conf member.
	PushBucketConfName = "workspace/bucket.conf"
	// PushAppsConfName is the optional workspace/apps.conf member.
	PushAppsConfName = "workspace/apps.conf"
	// PushDisabledConfName is the optional workspace/disabled.conf member.
	PushDisabledConfName = "workspace/disabled.conf"
	// PushPromotionConfName is the optional promotion.conf member.
	PushPromotionConfName = "promotion.conf"
	// PushWebhookConfName is the optional webhook.conf member.
	PushWebhookConfName = "webhook.conf"
	// PushObserveConfName is the optional observe.conf member.
	PushObserveConfName = "observe.conf"
	// MaxPushBundleBytes is the maximum size of a push tar and of each member.
	MaxPushBundleBytes int64 = 512 << 20
)

var (
	osReadFileFn           = os.ReadFile
	osOpenFn               = os.Open
	osOpenFileFn           = os.OpenFile
	osMkdirAllFn           = os.MkdirAll
	osRenameFn             = os.Rename
	osReadDirFn            = os.ReadDir
	osStatFn               = os.Stat
	osRemoveFn             = os.Remove
	filepathWalkDirFn      = filepath.WalkDir
	encodePushBundleMetaFn = EncodePushBundleMeta
	// maxPushBundleBytes is the member cap. Tests lower it because a 512MiB
	// fixture OOMs the race detector.
	maxPushBundleBytes      = MaxPushBundleBytes
	pushWriteTarBytesFn     = writeTarBytes
	pushWriteTarFileFn      = writeTarFile
	pushIOCopyFn            = io.Copy
	pushFileStatFn          = func(f *os.File) (os.FileInfo, error) { return f.Stat() }
	pushFileCloseFn         = func(c io.Closer) error { return c.Close() }
	pushTarWriterCloseFn    = func(tw *tar.Writer) error { return tw.Close() }
	pushValidateTarHeaderFn = validatePushTarHeader
	pushFilepathRelFn       = filepath.Rel
)

type pushTarFiles struct {
	KiveConf      string
	WorkersConf   string
	BucketConf    string
	AppsConf      string
	DisabledConf  string
	JobsConfs     map[string]string
	PromotionConf string
	WebhookConf   string
	ObserveConf   string
}

type pushTreeMember struct {
	name string
	path string
}

type pushBundleSidecar struct {
	BundleVersion int    `json:"bundle_version"`
	BuildGitHash  string `json:"build_git_hash"`
}

// EncodePushBundleMeta serializes the push sidecar (bundle version + producer hash).
func EncodePushBundleMeta(meta data.BundleMeta) ([]byte, error) {
	return json.Marshal(pushBundleSidecar{
		BundleVersion: meta.BundleVersion,
		BuildGitHash:  strings.TrimSpace(meta.BuildGitHash),
	})
}

// ParsePushBundleMeta decodes a push sidecar. Unknown JSON keys are ignored.
func ParsePushBundleMeta(raw []byte) (data.BundleMeta, error) {
	var sidecar pushBundleSidecar
	if err := json.Unmarshal(raw, &sidecar); err != nil {
		return data.BundleMeta{}, fmt.Errorf("push bundle: %s: %w", PushBundleMetaName, err)
	}
	return data.BundleMeta{
		BundleVersion: sidecar.BundleVersion,
		BuildGitHash:  strings.TrimSpace(sidecar.BuildGitHash),
	}, nil
}

// ReadPushBundleMeta reads and parses bundle.json from disk.
func ReadPushBundleMeta(path string) (data.BundleMeta, error) {
	raw, err := osReadFileFn(path)
	if err != nil {
		return data.BundleMeta{}, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return data.BundleMeta{}, fmt.Errorf("push bundle: %s is empty", PushBundleMetaName)
	}
	return ParsePushBundleMeta(raw)
}

// PackPushBundle writes an uncompressed ustar at tarPath. Source files come
// from bucketRoot. meta is written as bundle.json (no SQLite snapshot).
func PackPushBundle(bucketRoot, tarPath string, meta data.BundleMeta) error {
	files, err := readPushTarFiles(bucketRoot)
	if err != nil {
		return err
	}
	metaJSON, err := encodePushBundleMetaFn(meta)
	if err != nil {
		return err
	}
	if int64(len(metaJSON)) > maxPushBundleBytes {
		return fmt.Errorf("push bundle: %s exceeds maximum size", PushBundleMetaName)
	}
	trees, err := collectPushTreeMembers(bucketRoot)
	if err != nil {
		return err
	}
	if err := osMkdirAllFn(filepath.Dir(tarPath), 0o755); err != nil {
		return err
	}
	tmp := tarPath + ".tmp"
	file, err := osOpenFileFn(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(file)
	writeErr := writePushTarMembers(tw, metaJSON, files, trees)
	closeWriterErr := pushTarWriterCloseFn(tw)
	closeFileErr := pushFileCloseFn(file)
	if writeErr != nil {
		_ = osRemoveFn(tmp)
		return writeErr
	}
	if closeWriterErr != nil {
		_ = osRemoveFn(tmp)
		return closeWriterErr
	}
	if closeFileErr != nil {
		_ = osRemoveFn(tmp)
		return closeFileErr
	}
	if err := osRenameFn(tmp, tarPath); err != nil {
		_ = osRemoveFn(tmp)
		return err
	}
	return nil
}

func writePushTarMembers(tw *tar.Writer, metaJSON []byte, files pushTarFiles, trees []pushTreeMember) error {
	if err := pushWriteTarBytesFn(tw, PushBundleMetaName, metaJSON); err != nil {
		return err
	}
	if err := pushWriteTarBytesFn(tw, PushKiveConfName, []byte(files.KiveConf)); err != nil {
		return err
	}
	if err := pushWriteTarBytesFn(tw, PushWorkersConfName, []byte(files.WorkersConf)); err != nil {
		return err
	}
	if files.BucketConf != "" {
		if err := pushWriteTarBytesFn(tw, PushBucketConfName, []byte(files.BucketConf)); err != nil {
			return err
		}
	}
	if files.AppsConf != "" {
		if err := pushWriteTarBytesFn(tw, PushAppsConfName, []byte(files.AppsConf)); err != nil {
			return err
		}
	}
	if files.DisabledConf != "" {
		if err := pushWriteTarBytesFn(tw, PushDisabledConfName, []byte(files.DisabledConf)); err != nil {
			return err
		}
	}
	jobNames := make([]string, 0, len(files.JobsConfs))
	for name := range files.JobsConfs {
		jobNames = append(jobNames, name)
	}
	sort.Strings(jobNames)
	for _, name := range jobNames {
		if err := pushWriteTarBytesFn(tw, path.Join("workspace", name), []byte(files.JobsConfs[name])); err != nil {
			return err
		}
	}
	if files.PromotionConf != "" {
		if err := pushWriteTarBytesFn(tw, PushPromotionConfName, []byte(files.PromotionConf)); err != nil {
			return err
		}
	}
	if files.WebhookConf != "" {
		if err := pushWriteTarBytesFn(tw, PushWebhookConfName, []byte(files.WebhookConf)); err != nil {
			return err
		}
	}
	if files.ObserveConf != "" {
		if err := pushWriteTarBytesFn(tw, PushObserveConfName, []byte(files.ObserveConf)); err != nil {
			return err
		}
	}
	for _, member := range trees {
		if err := pushWriteTarFileFn(tw, member.name, member.path); err != nil {
			return err
		}
	}
	return nil
}

// UnpackPushBundle extracts the push tar members into destDir.
func UnpackPushBundle(tarPath, destDir string, maxMemberBytes int64) error {
	if maxMemberBytes <= 0 {
		maxMemberBytes = MaxPushBundleBytes
	}
	if err := osMkdirAllFn(destDir, 0o755); err != nil {
		return err
	}
	file, err := osOpenFn(tarPath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	tr := tar.NewReader(file)
	lastRank := -1
	lastName := ""
	sawMeta, sawKive, sawWorkers := false, false, false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read push bundle: %w", err)
		}
		if err := pushValidateTarHeaderFn(hdr, maxMemberBytes); err != nil {
			return err
		}
		rank, ok := pushTarMemberRank(hdr.Name)
		if !ok {
			return fmt.Errorf("push bundle: unexpected member %q", hdr.Name)
		}
		if rank < lastRank {
			return fmt.Errorf("push bundle: member %q is out of order", hdr.Name)
		}
		if rank == lastRank && (!pushTarSortedRank(rank) || hdr.Name <= lastName) {
			return fmt.Errorf("push bundle: member %q is out of order", hdr.Name)
		}
		lastRank = rank
		lastName = hdr.Name
		switch hdr.Name {
		case PushBundleMetaName:
			if hdr.Size == 0 {
				return fmt.Errorf("push bundle: %s is empty", PushBundleMetaName)
			}
			sawMeta = true
		case PushKiveConfName:
			if hdr.Size == 0 {
				return fmt.Errorf("push bundle: %s is empty", PushKiveConfName)
			}
			sawKive = true
		case PushWorkersConfName:
			if hdr.Size == 0 {
				return fmt.Errorf("push bundle: %s is empty", PushWorkersConfName)
			}
			sawWorkers = true
		}
		dest := filepath.Join(destDir, filepath.FromSlash(hdr.Name))
		if err := writeTarMember(dest, tr, hdr.Size, pushTarFileMode(hdr.Name)); err != nil {
			return err
		}
	}
	if !sawMeta || !sawKive || !sawWorkers {
		return fmt.Errorf("push bundle: missing required members %s, %s, and %s", PushBundleMetaName, PushKiveConfName, PushWorkersConfName)
	}
	kiveConf, err := osReadFileFn(filepath.Join(destDir, PushKiveConfName))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(kiveConf)) == "" {
		return fmt.Errorf("push bundle: %s is empty", PushKiveConfName)
	}
	workers, err := osReadFileFn(filepath.Join(destDir, filepath.FromSlash(PushWorkersConfName)))
	if err != nil {
		return err
	}
	if string(workers) == "" {
		return fmt.Errorf("push bundle: %s is empty", PushWorkersConfName)
	}
	return nil
}

// CopyPushTarSourceFiles copies extracted tar source files into stage.
func CopyPushTarSourceFiles(extractDir, stage string) error {
	required := []string{PushKiveConfName, PushWorkersConfName}
	for _, name := range required {
		if err := copyPushTarFile(extractDir, stage, name, true); err != nil {
			return err
		}
	}
	optional := []string{
		PushBucketConfName, PushAppsConfName, PushDisabledConfName,
		PushPromotionConfName, PushWebhookConfName, PushObserveConfName,
	}
	for _, name := range optional {
		if err := copyPushTarFile(extractDir, stage, name, false); err != nil {
			return err
		}
	}
	ws := filepath.Join(extractDir, "workspace")
	entries, err := osReadDirFn(ws)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !validBucketJobsConfBase(entry.Name()) {
			continue
		}
		name := path.Join("workspace", entry.Name())
		if err := copyPushTarFile(extractDir, stage, name, false); err != nil {
			return err
		}
	}
	for _, tree := range []string{"workspace/jobs", "templates", "workspace/commands"} {
		if err := copyPushTarTree(extractDir, stage, tree); err != nil {
			return err
		}
	}
	return nil
}

func copyPushTarTree(extractDir, stage, rel string) error {
	src := filepath.Join(extractDir, filepath.FromSlash(rel))
	info, err := osStatFn(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return copyPushTarFile(extractDir, stage, rel, false)
	}
	return filepathWalkDirFn(src, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		entryRel, relErr := pushFilepathRelFn(src, filePath)
		if relErr != nil {
			return relErr
		}
		entryRel = filepath.ToSlash(entryRel)
		if entryRel == "." {
			return nil
		}
		if err := data.ValidateBundlePath(entryRel); err != nil {
			return fmt.Errorf("push bundle: %s/%s: %w", rel, entryRel, err)
		}
		dest := filepath.Join(stage, filepath.FromSlash(rel), filepath.FromSlash(entryRel))
		if d.IsDir() {
			return osMkdirAllFn(dest, 0o755)
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("push bundle: %s/%s is not a regular file", rel, entryRel)
		}
		if err := osMkdirAllFn(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return copyPushRegularFile(filePath, dest, info.Mode().Perm())
	})
}

func copyPushRegularFile(src, dest string, mode os.FileMode) error {
	in, err := osOpenFn(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := osOpenFileFn(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := pushIOCopyFn(out, in)
	closeErr := pushFileCloseFn(out)
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func copyPushTarFile(extractDir, stage, name string, required bool) error {
	src := filepath.Join(extractDir, filepath.FromSlash(name))
	info, err := osStatFn(src)
	if err != nil {
		if os.IsNotExist(err) && !required {
			return nil
		}
		return err
	}
	dst := filepath.Join(stage, filepath.FromSlash(name))
	if err := osMkdirAllFn(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := osOpenFn(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := osOpenFileFn(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := pushIOCopyFn(out, in)
	closeErr := pushFileCloseFn(out)
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func readPushTarFiles(root string) (pushTarFiles, error) {
	kiveConf, err := readRequiredPushFile(filepath.Join(root, PushKiveConfName), PushKiveConfName)
	if err != nil {
		return pushTarFiles{}, err
	}
	if strings.TrimSpace(kiveConf) == "" {
		return pushTarFiles{}, fmt.Errorf("push bundle: %s is empty", PushKiveConfName)
	}
	workers, err := readRequiredPushFile(filepath.Join(root, filepath.FromSlash(PushWorkersConfName)), PushWorkersConfName)
	if err != nil {
		return pushTarFiles{}, err
	}
	if workers == "" {
		return pushTarFiles{}, fmt.Errorf("push bundle: %s is empty", PushWorkersConfName)
	}
	bucketConf, err := readOptionalPushFile(filepath.Join(root, filepath.FromSlash(PushBucketConfName)))
	if err != nil {
		return pushTarFiles{}, err
	}
	appsConf, err := readOptionalPushFile(filepath.Join(root, filepath.FromSlash(PushAppsConfName)))
	if err != nil {
		return pushTarFiles{}, err
	}
	disabled, err := readOptionalPushFile(filepath.Join(root, filepath.FromSlash(PushDisabledConfName)))
	if err != nil {
		return pushTarFiles{}, err
	}
	jobs, err := readBucketJobsConfs(filepath.Join(root, "workspace"))
	if err != nil {
		return pushTarFiles{}, err
	}
	promotion, err := readOptionalPushFile(filepath.Join(root, PushPromotionConfName))
	if err != nil {
		return pushTarFiles{}, err
	}
	webhook, err := readOptionalPushFile(filepath.Join(root, PushWebhookConfName))
	if err != nil {
		return pushTarFiles{}, err
	}
	observe, err := readOptionalPushFile(filepath.Join(root, PushObserveConfName))
	if err != nil {
		return pushTarFiles{}, err
	}
	out := pushTarFiles{
		KiveConf:      kiveConf,
		WorkersConf:   workers,
		BucketConf:    bucketConf,
		AppsConf:      appsConf,
		DisabledConf:  disabled,
		JobsConfs:     jobs,
		PromotionConf: promotion,
		WebhookConf:   webhook,
		ObserveConf:   observe,
	}
	for _, item := range out.memberBytes() {
		if int64(len(item.body)) > maxPushBundleBytes {
			return pushTarFiles{}, fmt.Errorf("push bundle: %s exceeds maximum size", item.name)
		}
	}
	return out, nil
}

func readRequiredPushFile(filePath, name string) (string, error) {
	raw, err := osReadFileFn(filePath)
	if err != nil {
		return "", fmt.Errorf("push bundle: %s: %w", name, err)
	}
	return string(raw), nil
}

func readOptionalPushFile(filePath string) (string, error) {
	raw, err := osReadFileFn(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(raw), nil
}

func validBucketJobsConfBase(name string) bool {
	base := path.Base(name)
	if base != name {
		return false
	}
	return base == "bucket.jobs.conf" || (strings.HasPrefix(base, "bucket.jobs.") && strings.HasSuffix(base, ".conf"))
}

func readBucketJobsConfs(workspaceDir string) (map[string]string, error) {
	entries, err := osReadDirFn(workspaceDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !validBucketJobsConfBase(entry.Name()) {
			continue
		}
		raw, err := osReadFileFn(filepath.Join(workspaceDir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("push bundle: workspace/%s: %w", entry.Name(), err)
		}
		if len(raw) == 0 {
			continue
		}
		out[entry.Name()] = string(raw)
	}
	return out, nil
}

func (f pushTarFiles) memberBytes() []struct {
	name string
	body string
} {
	out := []struct {
		name string
		body string
	}{
		{PushKiveConfName, f.KiveConf},
		{PushWorkersConfName, f.WorkersConf},
		{PushBucketConfName, f.BucketConf},
		{PushAppsConfName, f.AppsConf},
		{PushDisabledConfName, f.DisabledConf},
		{PushPromotionConfName, f.PromotionConf},
		{PushWebhookConfName, f.WebhookConf},
		{PushObserveConfName, f.ObserveConf},
	}
	names := make([]string, 0, len(f.JobsConfs))
	for name := range f.JobsConfs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		out = append(out, struct {
			name string
			body string
		}{path.Join("workspace", name), f.JobsConfs[name]})
	}
	return out
}

func writeTarFile(tw *tar.Writer, name, filePath string) error {
	in, err := osOpenFn(filePath)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := pushFileStatFn(in)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(pushTarHeader(name, info.Size())); err != nil {
		return err
	}
	_, err = pushIOCopyFn(tw, in)
	return err
}

func writeTarBytes(tw *tar.Writer, name string, body []byte) error {
	if err := tw.WriteHeader(pushTarHeader(name, int64(len(body)))); err != nil {
		return err
	}
	_, err := tw.Write(body)
	return err
}

func pushTarHeader(name string, size int64) *tar.Header {
	return &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     name,
		Size:     size,
		Mode:     int64(pushTarFileMode(name)),
		ModTime:  time.Unix(0, 0).UTC(),
		Format:   tar.FormatUSTAR,
	}
}

func pushTarFileMode(name string) os.FileMode {
	switch name {
	case PushKiveConfName, PushWebhookConfName, PushObserveConfName:
		return 0o600
	default:
		return 0o644
	}
}

func pushTarMemberRank(name string) (int, bool) {
	switch name {
	case PushBundleMetaName:
		return 0, true
	case PushKiveConfName:
		return 1, true
	case PushWorkersConfName:
		return 2, true
	case PushBucketConfName:
		return 3, true
	case PushAppsConfName:
		return 4, true
	case PushDisabledConfName:
		return 5, true
	case PushPromotionConfName:
		return 7, true
	case PushWebhookConfName:
		return 8, true
	case PushObserveConfName:
		return 9, true
	}
	if strings.HasPrefix(name, "workspace/") && validBucketJobsConfBase(path.Base(name)) && path.Base(name) == strings.TrimPrefix(name, "workspace/") {
		return 6, true
	}
	if strings.HasPrefix(name, "workspace/jobs/") {
		rel := strings.TrimPrefix(name, "workspace/jobs/")
		if data.ValidateBundlePath(rel) == nil {
			return 10, true
		}
	}
	if strings.HasPrefix(name, "templates/") {
		rel := strings.TrimPrefix(name, "templates/")
		if data.ValidateBundlePath(rel) == nil {
			return 11, true
		}
	}
	if strings.HasPrefix(name, "workspace/commands/") {
		base := path.Base(name)
		if path.Dir(name) == "workspace/commands" && strings.HasSuffix(base, ".sh") &&
			data.ValidateCommandScriptName(strings.TrimSuffix(base, ".sh")) == nil {
			return 12, true
		}
	}
	return 0, false
}

func pushTarSortedRank(rank int) bool {
	switch rank {
	case 6, 10, 11, 12:
		return true
	default:
		return false
	}
}

func collectPushTreeMembers(bucketRoot string) ([]pushTreeMember, error) {
	jobs, err := collectJobSourceMembers(bucketRoot)
	if err != nil {
		return nil, err
	}
	templates, err := collectTemplateSourceMembers(bucketRoot)
	if err != nil {
		return nil, err
	}
	commands, err := collectCommandSourceMembers(bucketRoot)
	if err != nil {
		return nil, err
	}
	out := make([]pushTreeMember, 0, len(jobs)+len(templates)+len(commands))
	out = append(out, jobs...)
	out = append(out, templates...)
	out = append(out, commands...)
	return out, nil
}

func collectJobSourceMembers(bucketRoot string) ([]pushTreeMember, error) {
	jobsRoot := filepath.Join(bucketRoot, "workspace", "jobs")
	info, err := osStatFn(jobsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("push bundle: workspace/jobs is not a directory")
	}
	var out []pushTreeMember
	err = filepathWalkDirFn(jobsRoot, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := pushFilepathRelFn(jobsRoot, filePath)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		jobRel := "."
		if i := strings.Index(rel, "/"); i >= 0 {
			jobRel = rel[i+1:]
		}
		if jobRel != "." && workspace.ShouldSkipJobWalk(jobRel, d) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("push bundle: workspace/jobs/%s is not a regular file", rel)
		}
		if err := data.ValidateBundlePath(rel); err != nil {
			return fmt.Errorf("push bundle: workspace/jobs/%s: %w", rel, err)
		}
		if info.Size() > maxPushBundleBytes {
			return fmt.Errorf("push bundle: workspace/jobs/%s exceeds maximum size", rel)
		}
		out = append(out, pushTreeMember{
			name: path.Join("workspace", "jobs", rel),
			path: filePath,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func collectTemplateSourceMembers(bucketRoot string) ([]pushTreeMember, error) {
	root := filepath.Join(bucketRoot, "templates")
	info, err := osStatFn(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("push bundle: templates is not a directory")
	}
	var out []pushTreeMember
	err = filepathWalkDirFn(root, func(filePath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if filePath == root {
			return nil
		}
		rel, relErr := pushFilepathRelFn(root, filePath)
		if relErr != nil {
			return relErr
		}
		rel = filepath.ToSlash(rel)
		if err := data.ValidateBundlePath(rel); err != nil {
			return fmt.Errorf("push bundle: templates/%s: %w", rel, err)
		}
		if d.IsDir() {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("push bundle: templates/%s is not a regular file", rel)
		}
		if info.Size() > maxPushBundleBytes {
			return fmt.Errorf("push bundle: templates/%s exceeds maximum size", rel)
		}
		out = append(out, pushTreeMember{
			name: path.Join("templates", rel),
			path: filePath,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func collectCommandSourceMembers(bucketRoot string) ([]pushTreeMember, error) {
	root := filepath.Join(bucketRoot, "workspace", "commands")
	info, err := osStatFn(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("push bundle: workspace/commands is not a directory")
	}
	entries, err := osReadDirFn(root)
	if err != nil {
		return nil, err
	}
	var out []pushTreeMember
	for _, entry := range entries {
		name := entry.Name()
		display := path.Join("workspace", "commands", name)
		if entry.IsDir() {
			return nil, fmt.Errorf("push bundle: %s: nested directories are not supported", display)
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("push bundle: %s is not a regular file", display)
		}
		if !strings.HasSuffix(name, ".sh") {
			return nil, fmt.Errorf("push bundle: %s: only *.sh files are supported", display)
		}
		if err := data.ValidateCommandScriptName(strings.TrimSuffix(name, ".sh")); err != nil {
			return nil, fmt.Errorf("push bundle: %s: %w", display, err)
		}
		if info.Size() > maxPushBundleBytes {
			return nil, fmt.Errorf("push bundle: %s exceeds maximum size", display)
		}
		out = append(out, pushTreeMember{name: display, path: filepath.Join(root, name)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out, nil
}

func validatePushTarHeader(hdr *tar.Header, maxMemberBytes int64) error {
	if hdr.Typeflag != tar.TypeReg {
		return fmt.Errorf("push bundle: member %q is not a regular file", hdr.Name)
	}
	name := hdr.Name
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return fmt.Errorf("push bundle: invalid member name %q", hdr.Name)
	}
	if _, ok := pushTarMemberRank(name); !ok {
		return fmt.Errorf("push bundle: unexpected member %q", hdr.Name)
	}
	if hdr.Size < 0 || hdr.Size > maxMemberBytes {
		return fmt.Errorf("push bundle: member %q exceeds maximum size", hdr.Name)
	}
	return nil
}

func writeTarMember(dest string, r io.Reader, size int64, mode os.FileMode) error {
	if err := osMkdirAllFn(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	file, err := osOpenFileFn(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	n, copyErr := pushIOCopyFn(file, io.LimitReader(r, size))
	closeErr := pushFileCloseFn(file)
	if copyErr != nil {
		_ = osRemoveFn(dest)
		return copyErr
	}
	if closeErr != nil {
		_ = osRemoveFn(dest)
		return closeErr
	}
	if n != size {
		_ = osRemoveFn(dest)
		return fmt.Errorf("push bundle: short member %s", filepath.Base(dest))
	}
	return nil
}
