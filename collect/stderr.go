// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package collect

import (
	"io"
	"os"
)

var stderrWriter io.Writer = os.Stderr

func stderr() io.Writer {
	return stderrWriter
}
