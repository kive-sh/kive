// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package rollout resolves allocation order for batched job operations.
package rollout

import (
	"fmt"
	"log"
	"strings"

	"kive/data"
	"kive/kv"
	"kive/store"
)

const (
	OrderSourceKV      = "kv"
	OrderSourceDefault = "default"
)

// ResolvedOrder is the allocation order used for a rollout phase.
type ResolvedOrder struct {
	Ordered   []string
	FullOrder string
	Source    string
}

func jobKVNamespace(job string) string {
	return kv.JobCatalogNamespace(job)
}

func readRolloutOrderKV(job string) (string, bool) {
	store := kv.GetStore()
	if store == nil {
		return "", false
	}
	item, err := store.Get(jobKVNamespace(job), kv.RolloutOrderKey, 0)
	if err != nil || strings.TrimSpace(item.Value) == "" {
		return "", false
	}
	return strings.TrimSpace(item.Value), true
}

func parseOrderList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

func validateRolloutOrderList(job string, orderList []string, activeSet map[string]struct{}) (bool, string) {
	if len(orderList) == 0 && len(activeSet) > 0 {
		return false, "rollout_order is empty"
	}
	seen := make(map[string]struct{}, len(orderList))
	var unknown string
	for _, ip := range orderList {
		if _, dup := seen[ip]; dup {
			return false, fmt.Sprintf("rollout_order duplicate %s", ip)
		}
		seen[ip] = struct{}{}
		if _, ok := activeSet[ip]; !ok && unknown == "" {
			unknown = ip
		}
	}
	missing := ""
	for ip := range activeSet {
		if _, ok := seen[ip]; !ok {
			missing = ip
			break
		}
	}
	// A one-node retry is a subset of the saved catalog order. Extra addresses
	// are ignored. An address that is not in this batch and does not cover
	// every candidate is a stale order.
	if unknown != "" && missing != "" {
		return false, fmt.Sprintf("rollout_order unknown allocation %s", unknown)
	}
	if missing != "" {
		return false, fmt.Sprintf("rollout_order missing allocation %s", missing)
	}
	return true, ""
}

// nonRemovedAllocationsOrdered is overridden in tests to simulate catalog load failures.
var nonRemovedAllocationsOrdered = data.GetNonRemovedAllocationsOrdered

func defaultCatalogOrder(tx store.Tx, job string, candidates []string) ([]string, error) {
	catalog, err := nonRemovedAllocationsOrdered(tx, job)
	if err != nil {
		return nil, err
	}
	candidateSet := make(map[string]struct{}, len(candidates))
	for _, ip := range candidates {
		candidateSet[ip] = struct{}{}
	}
	ordered := make([]string, 0, len(candidates))
	for _, ip := range catalog {
		if _, ok := candidateSet[ip]; ok {
			ordered = append(ordered, ip)
		}
	}
	for _, ip := range candidates {
		found := false
		for _, existing := range ordered {
			if existing == ip {
				found = true
				break
			}
		}
		if !found {
			ordered = append(ordered, ip)
		}
	}
	return ordered, nil
}

func orderByList(candidates []string, orderList []string) []string {
	candidateSet := make(map[string]struct{}, len(candidates))
	for _, ip := range candidates {
		candidateSet[ip] = struct{}{}
	}
	ordered := make([]string, 0, len(candidates))
	for _, ip := range orderList {
		if _, ok := candidateSet[ip]; ok {
			ordered = append(ordered, ip)
		}
	}
	return ordered
}

// ResolveOrder picks rollout order for candidates using rollout_order KV when valid.
func ResolveOrder(tx store.Tx, job string, candidates []string) (ResolvedOrder, error) {
	if len(candidates) == 0 {
		return ResolvedOrder{}, nil
	}

	activeSet := make(map[string]struct{}, len(candidates))
	for _, ip := range candidates {
		activeSet[ip] = struct{}{}
	}

	defaultOrdered, err := defaultCatalogOrder(tx, job, candidates)
	if err != nil {
		return ResolvedOrder{}, err
	}

	rawOrder, ok := readRolloutOrderKV(job)
	if !ok {
		return ResolvedOrder{
			Ordered:   defaultOrdered,
			FullOrder: strings.Join(defaultOrdered, ","),
			Source:    OrderSourceDefault,
		}, nil
	}

	orderList := parseOrderList(rawOrder)
	valid, reason := validateRolloutOrderList(job, orderList, activeSet)
	if !valid {
		log.Printf("rollout: job %q: %s; using default catalog order", job, reason)
		return ResolvedOrder{
			Ordered:   defaultOrdered,
			FullOrder: strings.Join(defaultOrdered, ","),
			Source:    OrderSourceDefault,
		}, nil
	}

	ordered := orderByList(candidates, orderList)
	return ResolvedOrder{
		Ordered:   ordered,
		FullOrder: rawOrder,
		Source:    OrderSourceKV,
	}, nil
}
