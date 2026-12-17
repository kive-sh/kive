// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"fmt"
	"os"
	"sync"
)

var (
	liveOverrideMu sync.RWMutex
	liveOverride   string
)

// LiveLocation is the workspace snapshot runtime reads. During catalog it is
// the edit tree so rebuilds see current workspace files rather than the last
// snapshot. After a successful build it is data/kive. When no snapshot has
// been published, it falls back to the edit tree so unit tests and first-run
// internals can still load files; CLI runtime calls RequireRelease first.
func LiveLocation() string {
	liveOverrideMu.RLock()
	defer liveOverrideMu.RUnlock()
	if liveOverride != "" {
		return liveOverride
	}
	if ReleasePresent() {
		return ReleaseLocation
	}
	return EditLocation
}

// SetLiveOverride points LiveLocation at dir (the edit tree during catalog).
// Pass empty to clear.
func SetLiveOverride(dir string) {
	liveOverrideMu.Lock()
	defer liveOverrideMu.Unlock()
	liveOverride = dir
}

// ClearLiveOverride restores LiveLocation to ReleaseLocation.
func ClearLiveOverride() {
	SetLiveOverride("")
}

// ReleasePresent reports whether data/kive exists as a directory.
func ReleasePresent() bool {
	info, err := os.Lstat(ReleaseLocation)
	return err == nil && info.IsDir()
}

// RequireRelease fails when kive build has not published data/kive.
func RequireRelease() error {
	info, err := os.Lstat(ReleaseLocation)
	if err != nil {
		if os.IsNotExist(err) {
			return ErrReleaseMissing
		}
		return UnexpectedError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: data/kive is not a directory", ErrReleaseMissing)
	}
	return nil
}
