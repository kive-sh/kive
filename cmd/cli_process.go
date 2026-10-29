// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package cmd

import (
	"log"
	"os"
	"os/signal"
	"runtime"
)

// cliExit, cliFatal, and cliFatalln end the process. Defaults match os.Exit,
// log.Fatal, and log.Fatalln so command behavior is unchanged.
var (
	cliExit    = os.Exit
	cliFatal   = log.Fatal
	cliFatalln = log.Fatalln
)

// notifyContext installs signal cancellation for long-running commands.
var notifyContext = signal.NotifyContext

// runtimeGOOS selects the system browser opener.
var runtimeGOOS = runtime.GOOS
