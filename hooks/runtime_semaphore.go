// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package hooks

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	defaultSemaphoreCapacity = 1
	maxSemaphoreCapacity     = 64
	maxAcquireTimeout        = 3600 * time.Second
	defaultAcquireTimeout    = 600 * time.Second
)

// semaphoreCoordinator tracks allocation semaphores for one command-runtime API session.
type semaphoreCoordinator struct {
	mu         sync.Mutex
	semaphores map[string]*jobSemaphore
}

func newSemaphoreCoordinator() *semaphoreCoordinator {
	return &semaphoreCoordinator{
		semaphores: make(map[string]*jobSemaphore),
	}
}

type jobSemaphore struct {
	capacity int
	holders  map[string]struct{}
	waiters  []*semaphoreWaiter
	// pending holds one waiter per allocation until every concurrent acquire
	// for it has either claimed the grant or given up.
	pending map[string]*semaphoreWaiter
}

type semaphoreWaiter struct {
	allocationID string
	notify       chan struct{}
	refs         int
	granted      bool
	claimed      bool
}

func (c *semaphoreCoordinator) acquire(
	ctx context.Context,
	scopeKey, allocationID string,
	capacity int,
) error {
	if capacity < 1 {
		capacity = defaultSemaphoreCapacity
	}
	if capacity > maxSemaphoreCapacity {
		return fmt.Errorf("capacity %d exceeds maximum %d", capacity, maxSemaphoreCapacity)
	}

	notifyCh, err := c.registerWait(scopeKey, allocationID, capacity)
	if err != nil {
		return err
	}
	if notifyCh == nil {
		return nil
	}

	select {
	case <-notifyCh:
		c.claimWait(scopeKey, notifyCh)
		return nil
	case <-ctx.Done():
		c.cancelWait(scopeKey, notifyCh)
		return ctx.Err()
	}
}

func (c *semaphoreCoordinator) claimWait(scopeKey string, notifyCh chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sem, waiter := c.findWaiterLocked(scopeKey, notifyCh)
	if waiter == nil {
		return
	}
	waiter.claimed = true
	waiter.refs--
	if waiter.refs <= 0 {
		delete(sem.pending, waiter.allocationID)
	}
}

func (c *semaphoreCoordinator) findWaiterLocked(scopeKey string, notifyCh chan struct{}) (*jobSemaphore, *semaphoreWaiter) {
	sem := c.semaphores[scopeKey]
	if sem == nil {
		return nil, nil
	}
	for _, waiter := range sem.pending {
		if waiter.notify == notifyCh {
			return sem, waiter
		}
	}
	return sem, nil
}

func (c *semaphoreCoordinator) registerWait(scopeKey, allocationID string, capacity int) (chan struct{}, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sem := c.semaphores[scopeKey]
	if sem == nil {
		sem = &jobSemaphore{
			capacity: capacity,
			holders:  make(map[string]struct{}),
			pending:  make(map[string]*semaphoreWaiter),
		}
		c.semaphores[scopeKey] = sem
	} else if sem.capacity != capacity {
		return nil, fmt.Errorf("semaphore capacity is %d, requested %d", sem.capacity, capacity)
	}

	if _, held := sem.holders[allocationID]; held {
		if waiter := sem.pending[allocationID]; waiter != nil {
			waiter.claimed = true
		}
		return nil, nil
	}
	if waiter := sem.pending[allocationID]; waiter != nil {
		waiter.refs++
		return waiter.notify, nil
	}
	if len(sem.holders) < sem.capacity {
		sem.holders[allocationID] = struct{}{}
		return nil, nil
	}

	waiter := &semaphoreWaiter{
		allocationID: allocationID,
		notify:       make(chan struct{}),
		refs:         1,
	}
	sem.waiters = append(sem.waiters, waiter)
	sem.pending[allocationID] = waiter
	return waiter.notify, nil
}

// cancelWait drops one acquire's interest in a wait. When the grant raced the
// cancel and no acquire claimed it, the slot is released to the next waiter.
func (c *semaphoreCoordinator) cancelWait(scopeKey string, notifyCh chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sem, waiter := c.findWaiterLocked(scopeKey, notifyCh)
	if waiter == nil {
		return
	}
	waiter.refs--
	if waiter.refs > 0 {
		return
	}
	delete(sem.pending, waiter.allocationID)
	if !waiter.granted {
		remaining := sem.waiters[:0]
		for _, w := range sem.waiters {
			if w != waiter {
				remaining = append(remaining, w)
			}
		}
		sem.waiters = remaining
		return
	}
	if !waiter.claimed {
		delete(sem.holders, waiter.allocationID)
		c.grantNextWaiterLocked(sem)
	}
}

func (c *semaphoreCoordinator) release(scopeKey, allocationID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	sem := c.semaphores[scopeKey]
	if sem == nil {
		return fmt.Errorf("semaphore %q not held", scopeKey)
	}

	if _, held := sem.holders[allocationID]; !held {
		return fmt.Errorf("allocation %s does not hold semaphore %q", allocationID, scopeKey)
	}

	delete(sem.holders, allocationID)
	delete(sem.pending, allocationID)
	c.grantNextWaiterLocked(sem)
	return nil
}

func (c *semaphoreCoordinator) grantNextWaiterLocked(sem *jobSemaphore) {
	for len(sem.holders) < sem.capacity && len(sem.waiters) > 0 {
		next := sem.waiters[0]
		sem.waiters = sem.waiters[1:]
		sem.holders[next.allocationID] = struct{}{}
		next.granted = true
		close(next.notify)
	}
}

func (c *semaphoreCoordinator) status(scopeKey string) (semaphoreStatusPayload, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sem := c.semaphores[scopeKey]
	if sem == nil {
		return semaphoreStatusPayload{Name: scopeKey}, false
	}

	holders := make([]string, 0, len(sem.holders))
	for allocationID := range sem.holders {
		holders = append(holders, allocationID)
	}

	return semaphoreStatusPayload{
		Name:      scopeKey,
		Capacity:  sem.capacity,
		Holders:   holders,
		Waiting:   len(sem.waiters),
		Available: sem.capacity - len(sem.holders),
	}, true
}

func semaphoreScopeKey(jobName, event, semaphoreName string) string {
	return fmt.Sprintf("%s/%s/%s", jobName, event, semaphoreName)
}

func normalizeAcquireTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultAcquireTimeout
	}
	timeout := time.Duration(seconds) * time.Second
	if timeout > maxAcquireTimeout {
		return maxAcquireTimeout
	}
	return timeout
}
