// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"fmt"

	"kive/bucket"
	"kive/workspace"
)

func validateHostRootRequirements(ws *workspace.DefaultWorkspace, manifests map[string]workspace.Manifest) error {
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return err
	}
	if conf.UseSUDO {
		return nil
	}
	for jobName, manifest := range manifests {
		h := manifest.HostRoot
		settings, err := ws.MergedJobSettings(jobName)
		if err != nil {
			return err
		}
		if !workspace.HostRootApplies(h, settings) {
			continue
		}
		if h.Unconditional {
			return fmt.Errorf("%w: job %s requires host root; ssh.use_sudo is false. Remove the job, or set ssh.use_sudo(true) in kive.conf", bucket.ErrInvalidManifest, jobName)
		}
		reason := h.Nonempty
		if reason == "" && h.When != nil {
			reason = h.When.Setting
		}
		return fmt.Errorf("%w: job %s requires host root because %s is set; ssh.use_sudo is false. Clear %s, or set ssh.use_sudo(true) in kive.conf",
			bucket.ErrInvalidManifest, jobName, reason, reason)
	}
	return nil
}