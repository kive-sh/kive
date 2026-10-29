// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package edit

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/workspace"
)

const maxImportBytes = 64 << 20

// copyImportBody copies an uploaded zip to a temp file.
var copyImportBody = io.Copy

// closeImportTemp closes the temp upload. Tests replace it to force a close error.
var closeImportTemp = (*os.File).Close

// zipTargetEscapes reports whether target is outside dest. The second half of
// the check is defense in depth after filepath.Clean; tests call it directly.
var zipTargetEscapes = func(dest, target string) bool {
	clean := filepath.Clean(dest)
	return !strings.HasPrefix(target, clean+string(os.PathSeparator)) && target != clean
}

// copyRel, copyEntryInfo, and copyMkdir are the walk helpers whose error
// returns cannot be forced on Linux while WalkDir is in progress.
var (
	copyRel       = filepath.Rel
	copyEntryInfo = os.DirEntry.Info
	copyMkdir     = os.MkdirAll
)

func (s *Server) handleImportJob(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		s.handleImportMultipart(w, r)
		return
	}
	var body struct {
		Path    string `json:"path"`
		Name    string `json:"name"`
		Replace bool   `json:"replace"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeError(w, 400, "name is required")
		return
	}
	err := s.withLock(func() error {
		return importLocalPath(body.Path, name, body.Replace)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"status": "ok", "name": name})
}

func (s *Server) handleImportMultipart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(maxImportBytes); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		writeError(w, 400, "name is required")
		return
	}
	if err := workspace.ValidateJobName(name); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	replace := r.FormValue("replace") == "true" || r.FormValue("replace") == "1"
	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, 400, "file is required")
		return
	}
	defer func() { _ = file.Close() }()
	tmp, err := os.CreateTemp("", "kive-edit-import-*.zip")
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := copyImportBody(tmp, io.LimitReader(file, maxImportBytes)); err != nil {
		_ = tmp.Close()
		writeError(w, 400, err.Error())
		return
	}
	if err := closeImportTemp(tmp); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	err = s.withLock(func() error {
		return importZipAsJob(tmpName, name, replace)
	})
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"status": "ok", "name": name})
}

func importLocalPath(src, name string, replace bool) error {
	src = filepath.Clean(src)
	if !filepath.IsAbs(src) {
		return fmt.Errorf("path must be absolute")
	}
	if err := workspace.ValidateJobName(name); err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		kit, err := findSingleKitRoot(src)
		if err != nil {
			return err
		}
		return installJobTree(kit, name, replace)
	}
	if strings.HasSuffix(strings.ToLower(src), ".zip") {
		return importZipAsJob(src, name, replace)
	}
	return fmt.Errorf("path must be a directory or .zip file")
}

func importZipAsJob(zipPath, name string, replace bool) error {
	if err := workspace.ValidateJobName(name); err != nil {
		return err
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()

	tmpDir, err := os.MkdirTemp("", "kive-edit-unzip-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	for _, f := range zr.File {
		if err := extractZipEntry(tmpDir, f); err != nil {
			return err
		}
	}
	kit, err := findSingleKitRoot(tmpDir)
	if err != nil {
		return err
	}
	return installJobTree(kit, name, replace)
}

// findSingleKitRoot returns the directory that contains job.conf / job.conf.bt.
// Unwraps a single top-level folder when needed. Rejects multi-kit packs.
func findSingleKitRoot(root string) (string, error) {
	if hasJobConf(root) {
		return root, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	var kits []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		child := path.Join(root, e.Name())
		if hasJobConf(child) {
			kits = append(kits, child)
		}
	}
	switch len(kits) {
	case 0:
		return "", fmt.Errorf("no job.conf or job.conf.bt found (zip must contain a single kit)")
	case 1:
		return kits[0], nil
	default:
		return "", fmt.Errorf("zip must contain a single kit (found %d)", len(kits))
	}
}

func extractZipEntry(dest string, f *zip.File) error {
	name := filepath.Clean(f.Name)
	if strings.HasPrefix(name, "..") || filepath.IsAbs(name) {
		return fmt.Errorf("zip-slip: invalid path %q", f.Name)
	}
	target := filepath.Join(dest, name)
	if zipTargetEscapes(dest, target) {
		return fmt.Errorf("zip-slip: invalid path %q", f.Name)
	}
	if f.FileInfo().IsDir() {
		return os.MkdirAll(target, 0o755)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, io.LimitReader(rc, maxImportBytes))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// validateImportedManifest parses the kit before anything is copied, so a kit
// that needs a newer kive fails without leaving a partial job directory.
func validateImportedManifest(src, name string) error {
	data, err := workspace.LoadJobConfBytesAt(src, name)
	if err != nil {
		return err
	}
	manifestName := workspace.JobConfName
	if _, err := os.Stat(path.Join(src, workspace.JobConfBTName)); err == nil {
		if _, confErr := os.Stat(path.Join(src, workspace.JobConfName)); os.IsNotExist(confErr) {
			manifestName = workspace.JobConfBTName
		}
	}
	_, err = workspace.ParseJobConf(path.Join(name, manifestName), data)
	return err
}

func hasJobConf(dir string) bool {
	for _, name := range []string{workspace.JobConfName, workspace.JobConfBTName} {
		if _, err := os.Stat(path.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func installJobTree(src, name string, replace bool) error {
	if err := workspace.ValidateJobName(name); err != nil {
		return err
	}
	if err := validateImportedManifest(src, name); err != nil {
		return err
	}
	destDir := path.Join(bucket.WorkspaceLocation, "jobs", name)
	if _, err := os.Stat(destDir); err == nil {
		if !replace {
			return fmt.Errorf("%s already exists (set replace to overwrite)", name)
		}
		if err := os.RemoveAll(destDir); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := copyTree(src, destDir); err != nil {
		_ = os.RemoveAll(destDir)
		return err
	}
	if err := seedJobOverrides(name); err != nil {
		return err
	}
	return nil
}

func copyTree(src, dest string) error {
	return filepath.WalkDir(src, func(absPath string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := copyRel(src, absPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dest, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed: %s", rel)
		}
		target := path.Join(dest, filepath.ToSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := copyEntryInfo(d)
		if err != nil {
			return err
		}
		return copyTreeFile(absPath, target, info.Mode())
	})
}

func copyTreeFile(src, dest string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := copyMkdir(path.Dir(dest), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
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
