// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"
	"os"

	"kive/bucket"
	"kive/certs"
)

func checkCAExpiry() error {
	warning, err := certs.CheckCAExpiryFromConf()
	if err != nil {
		return err
	}
	if warning != "" && !bucket.QuietCLIOutput() {
		fmt.Fprintln(os.Stderr, warning)
	}
	return nil
}
