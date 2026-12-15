<!--
This is free and unencumbered software released into the public domain.
Anyone is free to copy, modify, publish, use, compile, sell, or distribute
this software for any purpose. See the LICENSE file (The Unlicense).
-->

# kivewasm

Go client SDK for kive hooks compiled to WebAssembly (wasip1). It provides
allocation environment accessors plus a client for the hook
runtime HTTP API (KV store, secrets, demands, semaphores, HTTP proxy).

WASI preview 1 has no TCP. Kive runs the module with wazero and satisfies
`kive.call`, which dispatches the request to the in-process runtime handler.
The package has **zero third-party dependencies**.

## Option 1: copy the files

Copy `kivewasm.go`, `call_wasip1.go`, and `call_host.go` into your hook's
own package (rename the package if you need to). `call_wasip1.go` is built
only for `GOOS=wasip1`.

## Option 2: import as a module

```go
// go.mod
module myhook

go 1.23.1

require kivewasm v0.0.0
replace kivewasm => ../../../path/to/kive/hooks/sdk/go/kivewasm
```

```go
// main.go
package main

import (
	"fmt"
	"os"

	"kivewasm"
)

func main() {
	client := kivewasm.NewClient()
	if err := client.PutJobVariable("last_deploy_by", kivewasm.AllocationID()); err != nil {
		fmt.Fprintln(os.Stderr, "kivewasm: put failed:", err)
		os.Exit(1)
	}
}
```

## Building a hook

Compile to `hook.wasm` inside `workspace/jobs/<job>/_hooks/<hook_name>/`,
next to the source:

```bash
cd workspace/jobs/api/_hooks/hook_smoke_test
GOOS=wasip1 GOARCH=wasm go build -o hook.wasm .
```

The module is portable across the CLI host's OS and CPU. `kive build` checks
that `_hooks/<hook_name>/hook.wasm` exists — it does not invoke `go build` for you.
A flat `_hooks/<hook_name>.wasm` is not a hook.

## API surface

- Allocation context: `AllocationID`, `AllocationIP`, `AllocationIndex`,
  `IsAllocationDisabled`, `IsOneShot`, `HookEvent`, `HookName`, `JobName`.
- `Client` (via `NewClient()`): `GetStoreValue(namespace, key, version)`, `PutJobVariable`,
  `PutJobSecret`, `DeleteJobVariable`, `DeleteJobSecret`, `ListJobKeys`,
  `PutRolloutOrder`, `GetRolloutOrder`, `ListHookDemands`,
  `AcquireSemaphore`, `ReleaseSemaphore`, `SemaphoreStatus`, `HTTPRequest`.

Hook command flags are documented at [kive.sh](https://kive.sh/). Documentation source is not included in the public snapshot.
