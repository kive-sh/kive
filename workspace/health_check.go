// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"strings"

	"kive/bucket"
)

const (
	HealthKindLiveness  = "liveness"
	HealthKindReadiness = "readiness"

	DefaultHealthCheckWaitAttempts        = 60
	DefaultHealthCheckWaitIntervalSeconds = 2
)

// HealthCheckKind is one probe channel (liveness or readiness) with optional wait override.
type HealthCheckKind struct {
	Checks []HealthCheckProbe `json:"checks"`
	Wait   *HealthCheckWait   `json:"wait,omitempty"`
}

// ManifestHealthCheck is the job.conf health_check section.
type ManifestHealthCheck struct {
	Liveness       *HealthCheckKind `json:"liveness,omitempty"`
	Readiness      *HealthCheckKind `json:"readiness,omitempty"`
	TimeoutSeconds int              `json:"timeout_seconds"`
	Wait           *HealthCheckWait `json:"wait,omitempty"` // default for kinds without local wait; Normalize fills 60/2s when omitted
}

// HealthCheckProbe is one built-in probe (tcp, http, ssh, or unit).
type HealthCheckProbe struct {
	Type         string `json:"type"`
	Port         string `json:"port,omitempty"`
	Command      string `json:"command,omitempty"`
	Path         string `json:"path,omitempty"`
	ExpectStatus int    `json:"expect_status,omitempty"`
	Scheme       string `json:"scheme,omitempty"`
	// Send writes this payload after dial (tcp). Expect requires the reply /
	// HTTP body to contain that substring; ExpectRe requires a regexp match.
	// ClientCert names a job cert for TLS client auth (tcp scheme tls|https,
	// or http scheme https).
	Send       string `json:"send,omitempty"`
	Expect     string `json:"expect,omitempty"`
	ExpectRe   string `json:"expect_re,omitempty"`
	ClientCert string `json:"client_cert,omitempty"`
	// BasicUser is the literal HTTP basic username. BasicUserSecret, when set
	// and non-empty, wins. BasicSecret is the secrets/job/<job> key for the password.
	BasicUser       string `json:"basic_user,omitempty"`
	BasicUserSecret string `json:"basic_user_secret,omitempty"`
	BasicSecret     string `json:"basic_secret,omitempty"`
	// When, if set, runs this probe only when the job setting equals one of Values.
	// Comparison is case-insensitive. An unset key matches the empty value.
	When *HealthCheckWhen `json:"when,omitempty"`
}

// HealthCheckWhen selects a probe from vars/bucket/job/<job>.
type HealthCheckWhen struct {
	Setting string   `json:"setting,omitempty"`
	Values  []string `json:"values,omitempty"`
}

// Matches reports whether value is one of Values. Comparison is case-insensitive.
// A nil when, or a when with no setting, matches everything. An empty value
// matches an allowed "".
func (w *HealthCheckWhen) Matches(value string) bool {
	if w == nil || strings.TrimSpace(w.Setting) == "" {
		return true
	}
	value = strings.ToLower(strings.TrimSpace(value))
	for _, allowed := range w.Values {
		if strings.ToLower(strings.TrimSpace(allowed)) == value {
			return true
		}
	}
	return false
}

// HealthCheckWait overrides retry behavior for this job's health checks.
type HealthCheckWait struct {
	Attempts        int `json:"attempts"`
	IntervalSeconds int `json:"interval_seconds"`
}

// HasLivenessProbes reports whether built-in liveness probes are configured.
func (hc *ManifestHealthCheck) HasLivenessProbes() bool {
	return hc != nil && hc.Liveness != nil && len(hc.Liveness.Checks) > 0
}

// HasReadinessProbes reports whether built-in readiness probes are configured.
func (hc *ManifestHealthCheck) HasReadinessProbes() bool {
	return hc != nil && hc.Readiness != nil && len(hc.Readiness.Checks) > 0
}

// HasAnyProbes reports whether any built-in probes are configured.
func (hc *ManifestHealthCheck) HasAnyProbes() bool {
	return hc.HasLivenessProbes() || hc.HasReadinessProbes()
}

// LivenessChecks returns liveness probes (nil if none).
func (hc *ManifestHealthCheck) LivenessChecks() []HealthCheckProbe {
	if !hc.HasLivenessProbes() {
		return nil
	}
	return hc.Liveness.Checks
}

// ReadinessChecks returns readiness probes (nil if none).
func (hc *ManifestHealthCheck) ReadinessChecks() []HealthCheckProbe {
	if !hc.HasReadinessProbes() {
		return nil
	}
	return hc.Readiness.Checks
}

// WaitFor returns the wait override for kind (liveness/readiness): kind-local, else outer.
// Returns nil when neither is set (caller uses bucket health.wait_seconds).
// After Normalize, outer wait is the built-in 60/2s default when job.conf omitted it.
func (hc *ManifestHealthCheck) WaitFor(kind string) *HealthCheckWait {
	if hc == nil {
		return nil
	}
	switch kind {
	case HealthKindLiveness:
		if hc.Liveness != nil && hc.Liveness.Wait != nil {
			return hc.Liveness.Wait
		}
	case HealthKindReadiness:
		if hc.Readiness != nil && hc.Readiness.Wait != nil {
			return hc.Readiness.Wait
		}
	}
	return hc.Wait
}

// Normalize sets the built-in 60 attempts at 2s when outer wait is omitted.
// Does not set timeout_seconds.
func (hc *ManifestHealthCheck) Normalize() {
	if hc == nil {
		return
	}
	if hc.Wait == nil {
		hc.Wait = &HealthCheckWait{
			Attempts:        DefaultHealthCheckWaitAttempts,
			IntervalSeconds: DefaultHealthCheckWaitIntervalSeconds,
		}
	}
}

func hasManifestHealthChecks(manifest Manifest) bool {
	return manifest.HealthCheck != nil && manifest.HealthCheck.HasAnyProbes()
}

// ValidateHealthCheck ensures manifest probes reference declared ports and known types.
// Jobs may also define liveness/readiness hooks; those run after probes at check time.
func ValidateHealthCheck(jobName string, manifest Manifest) error {
	if !hasManifestHealthChecks(manifest) {
		return nil
	}

	declaredPorts := manifest.Resources.Ports.Names()
	declared := make(map[string]struct{}, len(declaredPorts))
	for _, name := range declaredPorts {
		declared[name] = struct{}{}
	}
	declaredCerts := make(map[string]struct{}, len(manifest.Certs))
	for name := range manifest.Certs {
		declaredCerts[name] = struct{}{}
	}

	hc := manifest.HealthCheck
	if err := validateProbeList(jobName, "liveness", hc.LivenessChecks(), declared, declaredCerts); err != nil {
		return err
	}
	if err := validateProbeList(jobName, "readiness", hc.ReadinessChecks(), declared, declaredCerts); err != nil {
		return err
	}
	return nil
}

func validateProbeList(jobName, kind string, probes []HealthCheckProbe, declared, declaredCerts map[string]struct{}) error {
	prefix := "health_check"
	if kind != "" {
		prefix = "health_check." + kind
	}
	for idx, probe := range probes {
		probeType := strings.ToLower(strings.TrimSpace(probe.Type))
		switch probeType {
		case "tcp", "http", "ssh", "unit":
		default:
			return fmt.Errorf("%w: job %s %s.checks[%d] type %q (want tcp, http, ssh, or unit)",
				bucket.ErrInvalidManifest, jobName, prefix, idx, probe.Type)
		}

		switch probeType {
		case "unit":
			if strings.TrimSpace(probe.Command) != "" || strings.TrimSpace(probe.Port) != "" {
				return fmt.Errorf("%w: job %s %s.checks[%d] unit probe takes no command or port",
					bucket.ErrInvalidManifest, jobName, prefix, idx)
			}
		case "ssh":
			if strings.TrimSpace(probe.Command) == "" {
				return fmt.Errorf("%w: job %s %s.checks[%d] ssh probe requires command",
					bucket.ErrInvalidManifest, jobName, prefix, idx)
			}
		default:
			portName := strings.TrimSpace(probe.Port)
			if portName == "" {
				return fmt.Errorf("%w: job %s %s.checks[%d] missing port",
					bucket.ErrInvalidManifest, jobName, prefix, idx)
			}
			if _, ok := declared[portName]; !ok {
				return fmt.Errorf("%w: job %s %s.checks[%d] port %q not in resources.ports",
					bucket.ErrInvalidManifest, jobName, prefix, idx, portName)
			}
			if probeType == "http" {
				path := probe.Path
				if path == "" {
					path = "/"
				}
				if !strings.HasPrefix(path, "/") {
					return fmt.Errorf("%w: job %s %s.checks[%d] path must start with /",
						bucket.ErrInvalidManifest, jobName, prefix, idx)
				}
			}
			if probeType == "tcp" || probeType == "http" {
				if name := strings.TrimSpace(probe.ClientCert); name != "" {
					if _, ok := declaredCerts[name]; !ok {
						return fmt.Errorf("%w: job %s %s.checks[%d] client_cert %q not in certs",
							bucket.ErrInvalidManifest, jobName, prefix, idx, name)
					}
				}
			}
		}
	}
	return nil
}
