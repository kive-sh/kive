// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"context"
	"net/http"
	"sync"

	"kive/store"
)

// runtimeSession is the in-process hook runtime for one command.
// Parallel allocations share its handler, tx gate, and semaphore coordinator.
type runtimeSession struct {
	apiCtx  *runtimeAPIContext
	handler http.Handler
}

var (
	runtimeSessionMu sync.Mutex
	runtimeSessions  []*runtimeSession
)

func newRuntimeSession(tx store.Tx) *runtimeSession {
	apiCtx := &runtimeAPIContext{
		gate:       newTxGate(tx),
		semaphores: newSemaphoreCoordinator(),
	}
	return &runtimeSession{apiCtx: apiCtx, handler: newRuntimeAPIMux(apiCtx)}
}

// SwapActiveRuntimeTx points the in-process hook runtime at a new catalog transaction.
func SwapActiveRuntimeTx(tx store.Tx) {
	session := activeRuntimeSession()
	if session == nil || session.apiCtx == nil || session.apiCtx.gate == nil {
		return
	}
	session.apiCtx.gate.Swap(tx)
}

// StartRuntimeAPI installs the in-process hook runtime for the surrounding command.
// kive.call dispatches to this session. Call the returned stop when the command finishes.
// Nested starts stack so an inner stop restores the outer session.
func StartRuntimeAPI(tx store.Tx) context.CancelFunc {
	session := newRuntimeSession(tx)
	pushRuntimeSession(session)
	return func() {
		popRuntimeSession(session)
	}
}

func pushRuntimeSession(session *runtimeSession) {
	runtimeSessionMu.Lock()
	defer runtimeSessionMu.Unlock()
	runtimeSessions = append(runtimeSessions, session)
}

// popRuntimeSession removes session. Prefer LIFO (nested StartRuntimeAPI); if
// cancel order is wrong, remove the matching entry so an outer session stays.
func popRuntimeSession(session *runtimeSession) {
	runtimeSessionMu.Lock()
	defer runtimeSessionMu.Unlock()
	for i := len(runtimeSessions) - 1; i >= 0; i-- {
		if runtimeSessions[i] == session {
			runtimeSessions = append(runtimeSessions[:i], runtimeSessions[i+1:]...)
			return
		}
	}
}

func activeRuntimeSession() *runtimeSession {
	runtimeSessionMu.Lock()
	defer runtimeSessionMu.Unlock()
	if len(runtimeSessions) == 0 {
		return nil
	}
	return runtimeSessions[len(runtimeSessions)-1]
}

func clearRuntimeSessionsForTest() {
	runtimeSessionMu.Lock()
	defer runtimeSessionMu.Unlock()
	runtimeSessions = nil
}
