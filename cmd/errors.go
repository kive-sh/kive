// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import "fmt"

func formatCommandError(command string, err error) string {
	return fmt.Sprintf("kive %s failed: %v", command, err)
}
