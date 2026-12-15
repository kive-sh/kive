// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"time"
)

// EnvProbeSourceIPs overrides auto-detected probe source addresses for metrics_acl.
// Use a comma-separated IPv4 list or "off" to disable computed sources.
const EnvProbeSourceIPs = "KIVE_PROBE_SOURCE_IPS"

// ProbeDialTimeout dials a worker host to learn the route-local source IP. Tests may replace it.
var ProbeDialTimeout = net.DialTimeout

// ProbeSourceIPv4s returns sorted, deduped non-loopback IPv4 addresses the host would
// use when reaching each worker host (UDP dial per host). No interface fallback.
func ProbeSourceIPv4s(workerHosts []string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(ip net.IP) {
		ip4 := ip.To4()
		if ip4 == nil || ip4.IsLoopback() || ip4.IsUnspecified() || ip4.IsMulticast() || ip4.IsLinkLocalUnicast() {
			return
		}
		s := ip4.String()
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	seenHost := map[string]struct{}{}
	for _, host := range workerHosts {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if _, dup := seenHost[host]; dup {
			continue
		}
		seenHost[host] = struct{}{}
		conn, err := ProbeDialTimeout("udp", net.JoinHostPort(host, "9"), time.Second)
		if err != nil {
			continue
		}
		if ua, ok := conn.LocalAddr().(*net.UDPAddr); ok {
			add(ua.IP)
		}
		_ = conn.Close()
	}
	sort.Strings(out)
	return out
}

// ResolveProbeSourceIPs returns IPv4 source addresses for metrics_acl allow lists.
// When KIVE_PROBE_SOURCE_IPS is unset, auto-detect via ProbeSourceIPv4s.
func ResolveProbeSourceIPs(workerHosts []string) ([]string, error) {
	raw := strings.TrimSpace(os.Getenv(EnvProbeSourceIPs))
	if raw == "" {
		return ProbeSourceIPv4s(workerHosts), nil
	}
	if strings.EqualFold(raw, "off") {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	seen := map[string]struct{}{}
	var out []string
	for _, part := range parts {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			return nil, fmt.Errorf("%s: %q must be a plain IPv4 address, not a CIDR", EnvProbeSourceIPs, s)
		}
		ip := net.ParseIP(s)
		if ip == nil || ip.To4() == nil {
			return nil, fmt.Errorf("%s: %q is not a valid IPv4 address", EnvProbeSourceIPs, s)
		}
		s = ip.To4().String()
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}