// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

//go:build !wasip1

package kivewasm

import "fmt"

func doHost(method, path string, body []byte) (int, []byte, error) {
	return 0, nil, fmt.Errorf("kivewasm: kive.call is only available in a wasip1 hook (GOOS=wasip1 GOARCH=wasm)")
}
