// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"kive/store"
	"sync"
)

// txGate serializes all use of a shared store.Tx. database/sql transactions are
// not safe for concurrent use; hook worker setup and the in-process runtime must
// go through Do (or hold Lock for a multi-statement section such as Query+Scan).
type txGate struct {
	mu sync.Mutex
	tx store.Tx
}

func newTxGate(tx store.Tx) *txGate {
	return &txGate{tx: tx}
}

// Do runs fn with exclusive access to the gated transaction.
func (g *txGate) Do(fn func(store.Tx) error) error {
	if g == nil {
		return fn(nil)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return fn(g.tx)
}

// Swap replaces the gated transaction (e.g. after deploy commits and begins anew).
func (g *txGate) Swap(tx store.Tx) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.tx = tx
	g.mu.Unlock()
}
