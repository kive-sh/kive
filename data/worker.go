// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"fmt"
	"kive/store"
	"math"
	"sort"
	"strconv"
	"strings"

	"kive/bucket"
	"kive/utils"
	"kive/workspace"
)

func GetWorkers(tx store.Tx, labels []string) ([]string, error) {
	_ = tx
	workers, err := workspace.Live().GetWorkers()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(workers))
	want := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		want[strings.ToLower(strings.TrimSpace(label))] = struct{}{}
	}
	for _, w := range workers {
		if len(want) > 0 {
			hit := false
			for _, label := range w.Labels {
				if _, ok := want[label]; ok {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		out = append(out, w.Host)
	}
	return out, nil
}

func GetWorkerID(tx store.Tx, workerIP string) (string, error) {
	workers, err := workspace.Live().GetWorkers()
	if err != nil {
		return "", err
	}
	var live bool
	for _, w := range workers {
		if w.Host == workerIP {
			live = true
			break
		}
	}
	if live {
		bucketID, err := GetBucketID(tx)
		if err != nil {
			return "", err
		}
		return EnsurePublicID(tx, PublicIDKindWorker, workerIP, WorkerPublicIDSeed(bucketID, workerIP))
	}
	id, err := LookupPublicID(tx, PublicIDKindWorker, workerIP)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", missingRow(nil)
	}
	return id, nil
}

func workerByPublicID(tx store.Tx, workerID string) (workspace.Worker, bool, error) {
	host, err := LookupNaturalKey(tx, PublicIDKindWorker, workerID)
	if err != nil {
		return workspace.Worker{}, false, err
	}
	if host == "" {
		return workspace.Worker{}, false, nil
	}
	workers, err := workspace.Live().GetWorkers()
	if err != nil {
		return workspace.Worker{}, false, err
	}
	for _, w := range workers {
		if w.Host == host {
			return w, true, nil
		}
	}
	return workspace.Worker{}, false, nil
}

func GetWorkerLabels(tx store.Tx, workerID string) ([]string, error) {
	w, ok, err := workerByPublicID(tx, workerID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []string{}, nil
	}
	labels := append([]string(nil), w.Labels...)
	sort.Strings(labels)
	return labels, nil
}

func GetLabels(tx store.Tx) ([]string, error) {
	_ = tx
	workers, err := workspace.Live().GetWorkers()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	for _, w := range workers {
		for _, label := range w.Labels {
			seen[label] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for label := range seen {
		out = append(out, label)
	}
	sort.Strings(out)
	return out, nil
}

func GetWorkerTags(tx store.Tx, workerID string) (map[string]string, error) {
	w, ok, err := workerByPublicID(tx, workerID)
	if err != nil {
		return nil, err
	}
	if !ok || w.Tags == nil {
		return map[string]string{}, nil
	}
	return w.Tags, nil
}

func GetAllWorkers(tx store.Tx) ([]string, error) {
	return GetWorkers(tx, nil)
}

func GetWorkerCPU(tx store.Tx, workerIP string) (string, error) {
	_ = tx
	w, ok, err := workspaceWorker(workerIP)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", missingRow(nil)
	}
	mhz, err := utils.ParseCPUMHz(w.CPU)
	if err != nil {
		return "", fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, workerIP, err)
	}
	return formatResourceQuantity(mhz), nil
}

func GetWorkerMemory(tx store.Tx, workerIP string) (string, error) {
	_ = tx
	w, ok, err := workspaceWorker(workerIP)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", missingRow(nil)
	}
	mb, err := utils.ParseMemoryMB(w.Memory)
	if err != nil {
		return "", fmt.Errorf("%w: worker %s %w", bucket.ErrInvalidWorkersConf, workerIP, err)
	}
	return formatResourceQuantity(mb), nil
}

func GetWorkerPosition(tx store.Tx, workerIP string) (int, error) {
	_ = tx
	w, ok, err := workspaceWorker(workerIP)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, missingRow(nil)
	}
	return w.Position, nil
}

func workspaceWorker(workerIP string) (workspace.Worker, bool, error) {
	workers, err := workspace.Live().GetWorkers()
	if err != nil {
		return workspace.Worker{}, false, err
	}
	for _, w := range workers {
		if w.Host == workerIP {
			return w, true, nil
		}
	}
	return workspace.Worker{}, false, nil
}

func formatResourceQuantity(v float64) string {
	return strconv.FormatInt(int64(math.Round(v)), 10)
}
