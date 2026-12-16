// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import "time"

// CertNeedsRenewal reports whether a leaf certificate should be regenerated.
// When renewalBufferDays > 0, renewal starts when now reaches NotAfter minus that
// many days (early renewal window). When renewalBufferDays is 0, renewal starts
// only after NotAfter has passed.
func CertNeedsRenewal(notAfter time.Time, renewalBufferDays int, now time.Time) bool {
	notAfter = notAfter.UTC()
	now = now.UTC()
	if !now.Before(notAfter) {
		return true
	}
	if renewalBufferDays <= 0 {
		return false
	}
	renewalStart := notAfter.Add(-time.Duration(renewalBufferDays) * 24 * time.Hour)
	return !now.Before(renewalStart)
}
