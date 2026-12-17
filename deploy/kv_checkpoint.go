// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"
	"fmt"

	"kive/hooks"
	"kive/kv"
	"kive/store"
)

// pauseHookRuntime stops the in-process hook API so fn can use the catalog
// transaction without overlapping handlers, then starts a new session on
// currentTx(). fn may commit and begin a new transaction, so currentTx must be
// read after fn returns.
func pauseHookRuntime(stop *context.CancelFunc, currentTx func() store.Tx, fn func() error) error {
	if stop != nil && *stop != nil {
		(*stop)()
	}
	err := fn()
	if stop != nil && *stop != nil {
		*stop = startHookRuntime(currentTx())
	}
	return err
}

var startHookRuntime = hooks.StartRuntimeAPI

// stopHookRuntime removes the hook runtime. A second call is a no-op.
func stopHookRuntime(stop *context.CancelFunc) {
	if stop == nil || *stop == nil {
		return
	}
	(*stop)()
	*stop = func() {}
}

// persistHookKV flushes in-memory KV changes from hooks into the deploy transaction.
// Called after each job's pre_deploy and post_deploy hooks; durable deploy commits after flush.
func persistHookKV(tx store.Tx, job string) error {
	if err := kv.PersistToSessionTransaction(tx); err != nil {
		return &JobError{Job: job, Err: fmt.Errorf("persist hook kv: %w", err)}
	}
	return nil
}

func pauseHookRuntimePersist(stop *context.CancelFunc, cat *catalogSession, ctx context.Context, job string) error {
	return pauseHookRuntime(stop, cat.Tx, func() error {
		if err := persistHookKV(cat.Tx(), job); err != nil {
			return err
		}
		return cat.commitRenew(ctx)
	})
}
