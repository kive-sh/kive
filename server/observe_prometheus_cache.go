// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PromQL response cache + single-flight. Repeated identical queries (multiple
// tabs, live ticks, several charts sharing an expr) collapse onto one upstream
// call, and recent successful responses are reused for a few seconds. This
// protects the bucket's Prometheus and speeds up the UI at the same time.

const promCacheMaxEntries = 2048

// Overridable in tests.
var (
	observePromCacheInstantTTL  = 5 * time.Second
	observePromCacheRangeTTLMax = 10 * time.Second
)

type promCacheEntry struct {
	resp    prometheusQueryAPIResponse
	expires time.Time
}

// promCacheCall tracks one in-flight upstream fetch so identical concurrent
// queries can share its result instead of each hitting Prometheus.
type promCacheCall struct {
	done chan struct{}
	resp prometheusQueryAPIResponse
	err  error
}

type promResponseCache struct {
	mu      sync.Mutex
	entries map[string]promCacheEntry
	calls   map[string]*promCacheCall
	now     func() time.Time
}

func newPromResponseCache() *promResponseCache {
	return &promResponseCache{
		entries: make(map[string]promCacheEntry),
		calls:   make(map[string]*promCacheCall),
		now:     time.Now,
	}
}

func (c *promResponseCache) getLocked(key string) (prometheusQueryAPIResponse, bool) {
	e, ok := c.entries[key]
	if !ok {
		return prometheusQueryAPIResponse{}, false
	}
	if !c.now().Before(e.expires) {
		delete(c.entries, key)
		return prometheusQueryAPIResponse{}, false
	}
	return e.resp, true
}

func (c *promResponseCache) storeLocked(key string, resp prometheusQueryAPIResponse, ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	if len(c.entries) >= promCacheMaxEntries {
		c.sweepLocked()
		for len(c.entries) >= promCacheMaxEntries {
			for k := range c.entries {
				delete(c.entries, k)
				break
			}
		}
	}
	c.entries[key] = promCacheEntry{resp: resp, expires: c.now().Add(ttl)}
}

func (c *promResponseCache) forgetBucket(bucketID string) {
	if c == nil || bucketID == "" {
		return
	}
	prefix := bucketID + "\x00"
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
}

func (c *promResponseCache) sweepLocked() {
	now := c.now()
	for k, e := range c.entries {
		if !now.Before(e.expires) {
			delete(c.entries, k)
		}
	}
}

// do returns a cached response, joins an identical in-flight fetch, or runs fn
// as the single leader for key. Only successful (nil error) responses are
// cached. The second return value reports whether the response was served
// without invoking fn (cache hit or joined an in-flight call).
func (c *promResponseCache) do(ctx context.Context, key string, ttl time.Duration, fn func() (prometheusQueryAPIResponse, error)) (resp prometheusQueryAPIResponse, joined bool, err error) {
	if c == nil {
		resp, err := fn()
		return resp, false, err
	}

	c.mu.Lock()
	if resp, ok := c.getLocked(key); ok {
		c.mu.Unlock()
		return resp, true, nil
	}
	if call, ok := c.calls[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return call.resp, true, call.err
		case <-ctx.Done():
			return prometheusQueryAPIResponse{}, true, ctx.Err()
		}
	}
	call := &promCacheCall{done: make(chan struct{})}
	c.calls[key] = call
	c.mu.Unlock()

	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("prometheus cache: %v", recovered)
			call.err = err
		}
		close(call.done)
		c.mu.Lock()
		delete(c.calls, key)
		if err == nil {
			c.storeLocked(key, resp, ttl)
		}
		c.mu.Unlock()
	}()

	resp, err = fn()
	call.resp = resp
	call.err = err
	return resp, false, err
}

// promCacheKey identifies a query for caching. Range bounds are floored to the
// step so that near-in-time re-queries (live refresh, revisiting a preset,
// separate tabs) collapse onto the same entry.
func promCacheKey(bucketID, promPath string, params url.Values) string {
	norm := url.Values{}
	for k, v := range params {
		vals := make([]string, len(v))
		copy(vals, v)
		norm[k] = vals
	}
	if step := params.Get("step"); step != "" {
		if stepF, err := strconv.ParseFloat(step, 64); err == nil && stepF > 0 {
			norm.Set("start", floorToStep(params.Get("start"), stepF))
			norm.Set("end", floorToStep(params.Get("end"), stepF))
		}
	}
	return bucketID + "\x00" + promPath + "\x00" + norm.Encode()
}

func floorToStep(v string, step float64) string {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || step <= 0 {
		return v
	}
	return strconv.FormatFloat(float64(int64(f/step))*step, 'f', -1, 64)
}

// promCacheTTL is the freshness window for a cached response: instant queries
// use a small fixed TTL; range queries use their step, capped, so charts with
// coarse steps are not re-fetched more often than they change.
func promCacheTTL(promPath string, params url.Values) time.Duration {
	if promPath != observePrometheusPathRange {
		return observePromCacheInstantTTL
	}
	step := params.Get("step")
	if step == "" {
		return observePromCacheRangeTTLMax
	}
	stepF, err := strconv.ParseFloat(step, 64)
	if err != nil || stepF <= 0 {
		return observePromCacheRangeTTLMax
	}
	ttl := time.Duration(stepF * float64(time.Second))
	if ttl > observePromCacheRangeTTLMax {
		ttl = observePromCacheRangeTTLMax
	}
	if ttl < time.Second {
		ttl = time.Second
	}
	return ttl
}
