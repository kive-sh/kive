// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"kive/bucket"
	"kive/prereq"
)

// HostProfileFromKiveConf reads host_profile from kive.conf.
// An omitted block is mode 2 and ratio 80. overcommit_memory("unmanaged")
// leaves the live overcommit sysctls unchanged.
func HostProfileFromKiveConf() (prereq.HostProfileOptions, error) {
	conf, err := bucket.GetKiveConf()
	if err != nil {
		return prereq.HostProfileOptions{}, err
	}
	return HostProfileOptions(conf)
}

// HostProfileOptions maps a loaded kive.conf onto the setup script options.
func HostProfileOptions(conf bucket.KiveConf) (prereq.HostProfileOptions, error) {
	hp := conf.HostProfile
	if !hp.Configured {
		return prereq.NormalizeHostProfileOptions(prereq.DefaultHostProfileOptions())
	}
	if hp.Unmanaged {
		return prereq.HostProfileOptions{}, nil
	}
	return prereq.NormalizeHostProfileOptions(prereq.HostProfileOptions{
		OvercommitManaged: true,
		OvercommitMemory:  hp.OvercommitMemory,
		OvercommitRatio:   hp.OvercommitRatio,
	})
}
