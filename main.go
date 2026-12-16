// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package main

import (
	"kive/cmd"
	"log"
)

var execute = cmd.Execute

func main() {
	log.Default().SetFlags(log.Lmsgprefix)
	execute()
}
