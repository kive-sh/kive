// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"

	"kive/data"
	"kive/push"
	"kive/store"
)

// checkBucketIDMatchesPushConf ensures the catalog bucket_id matches push.conf when that file exists.
func checkBucketIDMatchesPushConf(tx store.Tx) error {
	want, err := push.PreferredBucketID()
	if err != nil || want == "" {
		return err
	}
	have, err := data.GetBucketID(tx)
	if err != nil {
		return err
	}
	if have == want {
		return nil
	}
	return fmt.Errorf(
		"build: catalog bucket_id is %q but push.conf bucket_id is %q; "+
			"fix push.conf to match the catalog bucket_id, or remove data/ "+
			"(catalog and SSH host pins — secrets/ and logs/ are kept), run kive init, kive worker trust, then kive build again",
		have, want,
	)
}
