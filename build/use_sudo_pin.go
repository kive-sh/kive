// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"strconv"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
)

const bucketKVUseSudo = "use_sudo"

// checkUseSUDOPinned fails when generation > 0 and kive.conf ssh.use_sudo differs
// from the value stored by the last successful build.
func checkUseSUDOPinned(tx store.Tx) error {
	generation, err := data.GetBucketGeneration(tx)
	if err != nil {
		return err
	}
	if generation == 0 {
		return nil
	}

	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	want := conf.UseSUDO

	entry, err := kv.GetStore().Get(data.BucketKVNamespace, bucketKVUseSudo, 0)
	if err != nil {
		if err == kv.ErrNotFound {
			return nil
		}
		return err
	}
	have, err := strconv.ParseBool(entry.Value)
	if err != nil {
		return fmt.Errorf("build: kive/bucket %s has invalid value %q", bucketKVUseSudo, entry.Value)
	}
	if have == want {
		return nil
	}
	return fmt.Errorf(
		"build: ssh.use_sudo changed from %t to %t after deploy; "+
			"rootful and rootless Podman cannot be switched on a live bucket",
		have, want,
	)
}