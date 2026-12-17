// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package utils

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var (
	memorySizePattern = regexp.MustCompile(`(?i)^([\d.]+)\s*([a-z]*)$`)
	cpuFreqPattern    = regexp.MustCompile(`(?i)^([\d.]+)\s*([a-z]+)$`)
	parseMemoryAmount = strconv.ParseFloat
)

var memoryUnitToMB = map[string]float64{
	"":   1, // size with no unit suffix defaults to MB
	"MB": 1,
	"GB": 1024,
	"TB": 1024 * 1024,
}

// Keys are the uppercased unit. MHz, mhz, and MHZ all match MHZ.
var cpuUnitToMHz = map[string]float64{
	"MHZ": 1,
	"GHZ": 1000,
	"THZ": 1000000,
}

// ParseMemoryMB parses strings like "512MB", "1 GB", or plain megabyte numbers.
func ParseMemoryMB(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}

	if value, err := strconv.ParseFloat(raw, 64); err == nil {
		return value, nil
	}

	matches := memorySizePattern.FindStringSubmatch(raw)
	if matches == nil {
		return 0, fmt.Errorf("invalid memory size %q", raw)
	}

	size, err := parseMemoryAmount(matches[1], 64)
	if err != nil {
		return 0, err
	}

	unit := strings.ToUpper(strings.TrimSpace(matches[2]))
	multiplier, ok := memoryUnitToMB[unit]
	if !ok {
		return 0, fmt.Errorf("unsupported memory unit %q", unit)
	}
	return size * multiplier, nil
}

// ParseCPUMHz parses strings like "2400MHz", "3.2 GHz", or plain MHz numbers.
func ParseCPUMHz(raw string) (float64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}

	if value, err := strconv.ParseFloat(raw, 64); err == nil {
		return value, nil
	}

	matches := cpuFreqPattern.FindStringSubmatch(raw)
	if matches == nil {
		return 0, fmt.Errorf("invalid cpu frequency %q", raw)
	}

	frequency, err := strconv.ParseFloat(matches[1], 64)
	if err != nil {
		return 0, err
	}

	unit := strings.ToUpper(matches[2])
	multiplier, ok := cpuUnitToMHz[unit]
	if !ok {
		return 0, fmt.Errorf("unsupported cpu unit %q", unit)
	}
	return frequency * multiplier, nil
}
