// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"context"

	"kive/bucket"
	"kive/hooks"
	"kive/kv"
	"kive/store"
)

// catalogSession coordinates catalog transactions during deploy. When db is nil,
// CommitRenew is a no-op and tests keep a single open transaction.
type catalogSession struct {
	db       store.DB
	tx       store.Tx
	durable  bool
	renewing bool
}

func newCatalogSession(db store.DB, tx store.Tx, durable bool) *catalogSession {
	return &catalogSession{db: db, tx: tx, durable: durable}
}

// catalogForTx wraps an open transaction without durable commits (CLI utilities).
func catalogForTx(tx store.Tx) *catalogSession {
	return newCatalogSession(nil, tx, false)
}

func (c *catalogSession) Tx() store.Tx {
	if c == nil {
		return nil
	}
	return c.tx
}

func (c *catalogSession) clearTx() {
	if c != nil {
		c.tx = nil
	}
}

func (c *catalogSession) CommitRenew(ctx context.Context) error {
	if c == nil || !c.durable || c.db == nil {
		return nil
	}
	if err := c.tx.Commit(); err != nil {
		return bucket.DatabaseError(err)
	}
	tx, err := c.db.Begin(ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	c.tx = tx
	hooks.SwapActiveRuntimeTx(tx)
	if err := kv.Initialize(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return nil
}

func (c *catalogSession) CommitOnly() error {
	if c == nil || !c.durable || c.db == nil {
		return nil
	}
	if c.tx == nil {
		return nil
	}
	if err := c.tx.Commit(); err != nil {
		return bucket.DatabaseError(err)
	}
	return nil
}

func (c *catalogSession) beginAfterCommit(ctx context.Context) error {
	tx, err := c.db.Begin(ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	if err := kv.Initialize(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	c.tx = tx
	hooks.SwapActiveRuntimeTx(tx)
	return nil
}

// commitRenew performs commit, begin, and KV reload without the durable guard (caller checks).
func (c *catalogSession) commitRenew(ctx context.Context) error {
	if c.renewing {
		return nil
	}
	c.renewing = true
	defer func() { c.renewing = false }()
	if err := c.CommitOnly(); err != nil {
		return err
	}
	return c.beginAfterCommit(ctx)
}