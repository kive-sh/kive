// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package edit

import (
	"net/http"
	"os"
	"path/filepath"

	"kive/bucket"
	"kive/push"
	"kive/workspace"
)

func (s *Server) handleGuide(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID    string `json:"id"`
		OK    bool   `json:"ok"`
		Label string `json:"label"`
		Href  string `json:"href,omitempty"`
		CTA   string `json:"cta,omitempty"`
	}

	kc, _ := bucket.GetKiveConf()
	keyName := kc.SSHKeyFile
	if keyName == "" {
		keyName = "worker.key"
	}
	_, sshErr := os.Stat(filepath.Join(bucket.SecretLocation, keyName))
	sshOK := sshErr == nil

	workers, _ := workspace.ReadWorkersFile()
	hostOK := false
	for _, wr := range workers {
		if wr.Host != "" && wr.Memory != "" && wr.CPU != "" {
			hostOK = true
			break
		}
	}

	jobs, _ := workspace.Default().GetJobs()
	jobOK := len(jobs) > 0

	coverageOK := true
	if jobOK {
		for _, name := range jobs {
			m, err := workspace.Default().GetJobManifest(name)
			if err != nil {
				coverageOK = false
				break
			}
			sels := workspace.PlacementSelectors(name, m)
			if len(matchingHosts(sels, workers)) == 0 {
				coverageOK = false
				break
			}
		}
	} else {
		coverageOK = false
	}

	pushCfg, pushPresent, _ := push.LoadConfigOptional()
	pushOK := pushPresent && pushCfg.ServerURL != "" && pushCfg.BucketID != ""

	items := []item{
		{ID: "ssh", OK: sshOK, Label: "SSH private key uploaded", Href: "#/kive", CTA: "Connect"},
		{ID: "hosts", OK: hostOK, Label: "At least one worker with memory and CPU", Href: "#/workers", CTA: "Add a worker"},
		{ID: "jobs", OK: jobOK, Label: "At least one job installed", Href: "#/jobs", CTA: "Import"},
		{ID: "placement", OK: coverageOK, Label: "Every job can land on a worker (labels match selectors)", Href: "#/workers", CTA: "Fix labels"},
		{ID: "push", OK: pushOK, Label: "Push target set (server URL + bucket id)", Href: "#/kive", CTA: "Set target"},
	}

	var next *item
	for i := range items {
		if !items[i].OK {
			next = &items[i]
			break
		}
	}

	writeJSON(w, 200, map[string]any{
		"items":       items,
		"next_action": next,
		"ssh_key":     sshOK,
		"push": map[string]any{
			"present":   pushPresent,
			"server":    pushCfg.ServerURL,
			"bucket_id": pushCfg.BucketID,
		},
	})
}
