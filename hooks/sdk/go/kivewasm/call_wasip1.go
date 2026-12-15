// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

//go:build wasip1

package kivewasm

import (
	"bytes"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"unsafe"
)

// kiveCall is the host import implemented by kive's wazero runner.
// The host writes "<status>\n<body>" into out and returns the byte count.
// A negative return is the negated size the guest must allocate before retrying.
//
//go:wasmimport kive call
func kiveCall(
	methodPtr unsafe.Pointer, methodLen uint32,
	pathPtr unsafe.Pointer, pathLen uint32,
	bodyPtr unsafe.Pointer, bodyLen uint32,
	outPtr unsafe.Pointer, outCap uint32,
) int32

func doHost(method, path string, body []byte) (int, []byte, error) {
	methodPtr := stringPtr(method)
	pathPtr := stringPtr(path)
	var bodyPtr unsafe.Pointer
	if len(body) > 0 {
		bodyPtr = unsafe.Pointer(unsafe.SliceData(body))
	}
	out := make([]byte, wasmGuestInitialBuffer)
	for attempt := 0; attempt < 4; attempt++ {
		n := kiveCall(
			methodPtr, uint32(len(method)),
			pathPtr, uint32(len(path)),
			bodyPtr, uint32(len(body)),
			unsafe.Pointer(unsafe.SliceData(out)), uint32(len(out)),
		)
		runtime.KeepAlive(method)
		runtime.KeepAlive(path)
		runtime.KeepAlive(body)
		runtime.KeepAlive(out)
		if n >= 0 {
			if int(n) > len(out) {
				return 0, nil, fmt.Errorf("kivewasm: host wrote %d bytes into %d byte buffer", n, len(out))
			}
			status, body, err := parseHostResult(out[:n])
			if err != nil {
				return 0, nil, err
			}
			if status == 0 {
				return 0, nil, fmt.Errorf("kivewasm: %s", strings.TrimSpace(string(body)))
			}
			return status, body, nil
		}
		need := int(-n)
		if need <= len(out) || need > wasmGuestMaxResponse {
			return 0, nil, fmt.Errorf("kivewasm: invalid response size %d", n)
		}
		out = make([]byte, need)
	}
	return 0, nil, fmt.Errorf("kivewasm: host response did not fit")
}

func stringPtr(s string) unsafe.Pointer {
	if s == "" {
		return nil
	}
	return unsafe.Pointer(unsafe.StringData(s))
}

func parseHostResult(raw []byte) (int, []byte, error) {
	line, body, ok := bytes.Cut(raw, []byte("\n"))
	if !ok {
		return 0, nil, fmt.Errorf("kivewasm: malformed host response")
	}
	status, err := strconv.Atoi(string(line))
	if err != nil {
		return 0, nil, fmt.Errorf("kivewasm: malformed host status: %w", err)
	}
	return status, body, nil
}
