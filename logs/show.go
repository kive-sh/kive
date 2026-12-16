// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package logs

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"kive/bucket"
)

const (
	FormatRaw   = "raw"
	FormatHuman = "human"
)

// ShowOptions filters structured log lines.
type ShowOptions struct {
	Worker  string
	RunID   string
	Job     string
	Phase   string
	Event   string
	KiveCmd string
	Tail    int
	RunDir  bool
	Format  string
}

// Show prints matching log lines from bucket logs.
func Show(opts ShowOptions) error {
	paths, err := logPaths(opts)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("no log files matched")
	}

	switch strings.ToLower(strings.TrimSpace(opts.Format)) {
	case FormatHuman, "h":
		return showHuman(paths, opts)
	default:
		return showRaw(paths, opts)
	}
}

func showRaw(paths []string, opts ShowOptions) error {
	var lines []string
	for _, path := range paths {
		fileLines, err := readMatchingLines(path, opts)
		if err != nil {
			return err
		}
		lines = append(lines, fileLines...)
	}

	if opts.Tail > 0 && len(lines) > opts.Tail {
		lines = lines[len(lines)-opts.Tail:]
	}

	for _, line := range lines {
		fmt.Println(line)
	}
	return nil
}

func showHuman(paths []string, opts ShowOptions) error {
	var allBlocks []CommandBlock
	var allEvents []Entry
	for _, path := range paths {
		fileEntries, err := readAllEntries(path)
		if err != nil {
			return err
		}
		blocks, events := groupEntries(fileEntries)
		for _, block := range blocks {
			if blockMatchesFilters(block, opts) {
				allBlocks = append(allBlocks, block)
			}
		}
		for _, event := range events {
			if entryMatchesFilters(event, opts) {
				allEvents = append(allEvents, event)
			}
		}
	}

	items := humanTimeline(allBlocks, allEvents)
	if opts.Tail > 0 && len(items) > opts.Tail {
		items = items[len(items)-opts.Tail:]
	}

	out := renderHumanItems(items)
	if out != "" {
		fmt.Println(out)
	}
	return nil
}

func listLogFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	sort.Strings(paths)
	return paths, nil
}

func logPaths(opts ShowOptions) ([]string, error) {
	if opts.RunDir {
		if strings.TrimSpace(opts.RunID) == "" {
			return nil, fmt.Errorf("--run-dir requires --run")
		}
		runDir, err := resolveRunDir(opts.RunID)
		if err != nil {
			return nil, err
		}
		if opts.Worker != "" {
			file, err := workerLogPath(runDir, opts.Worker)
			if err != nil {
				return nil, err
			}
			return []string{file}, nil
		}
		return listLogFiles(runDir)
	}

	// --run filters aggregate logs by the run field. Per-run directories are
	// pruned; the aggregate files are the durable copy. --run-dir selects them.
	if opts.Worker != "" {
		file, err := workerLogPath(bucket.LogLocation, opts.Worker)
		if err != nil {
			return nil, err
		}
		return []string{file}, nil
	}
	return listLogFiles(bucket.LogLocation)
}

func resolveRunDir(runID string) (string, error) {
	runID = strings.TrimSpace(runID)
	if !validLogPathSegment(runID) {
		return "", fmt.Errorf("no log files matched")
	}
	entries, err := os.ReadDir(bucket.RunLogLocation)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("no log files matched")
		}
		return "", err
	}
	exact := ""
	prefixes := make([]string, 0, 1)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !validLogPathSegment(name) {
			continue
		}
		if name == runID {
			exact = name
			continue
		}
		if strings.HasPrefix(name, runID) {
			prefixes = append(prefixes, name)
		}
	}
	if exact != "" {
		return filepath.Join(bucket.RunLogLocation, exact), nil
	}
	switch len(prefixes) {
	case 0:
		return "", fmt.Errorf("no log files matched")
	case 1:
		return filepath.Join(bucket.RunLogLocation, prefixes[0]), nil
	default:
		sort.Strings(prefixes)
		return "", fmt.Errorf("run id %q matches multiple runs: %s", runID, strings.Join(prefixes, ", "))
	}
}

func validLogPathSegment(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.Contains(name, "/") || strings.Contains(name, `\`) {
		return false
	}
	return filepath.Base(name) == name
}

func workerLogPath(dir, worker string) (string, error) {
	worker = strings.TrimSpace(worker)
	if !validLogPathSegment(worker) {
		return "", fmt.Errorf("invalid worker %q", worker)
	}
	return filepath.Join(dir, worker+".log"), nil
}

func readAllEntries(path string) ([]Entry, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		_ = file.Close()
	}()

	entries := make([]Entry, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		entries = append(entries, ParseLine(line))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func readMatchingLines(path string, opts ShowOptions) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		_ = file.Close()
	}()

	lines := make([]string, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var open *Entry
	inCommand := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		entry := ParseLine(line)
		if isPayloadOnly(entry) {
			if open != nil && opts.Event == "" {
				lines = append(lines, line)
			} else if !inCommand && payloadLineMatchesOpenContext(line, opts) {
				lines = append(lines, line)
			}
			continue
		}
		event := field(entry, "event")
		switch event {
		case "command_begin":
			if entryMatchesFilters(entry, opts) {
				copied := entry
				open = &copied
				lines = append(lines, line)
			} else {
				open = nil
			}
			inCommand = true
		case "command_end":
			if entryMatchesFilters(entry, opts) || (open != nil && opts.Event == "") {
				lines = append(lines, line)
			}
			open = nil
			inCommand = false
		default:
			if event != "" {
				open = nil
				inCommand = false
			}
			if entryMatchesFilters(entry, opts) {
				lines = append(lines, line)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func isPayloadOnly(entry Entry) bool {
	return field(entry, "stream") != "" && field(entry, "event") == "" && field(entry, "ts") == ""
}

func matchesLine(line string, opts ShowOptions) bool {
	entry := ParseLine(line)
	if isPayloadOnly(entry) {
		return payloadLineMatchesOpenContext(line, opts)
	}
	return entryMatchesFilters(entry, opts)
}

func payloadLineMatchesOpenContext(line string, opts ShowOptions) bool {
	if opts.Event != "" {
		return false
	}
	if opts.RunID != "" || opts.Worker != "" || opts.Job != "" || opts.Phase != "" || opts.KiveCmd != "" {
		return false
	}
	_ = line
	return true
}

func containsField(line, key, want string) bool {
	entry := ParseLine(line)
	return fieldMatches(field(entry, key), want)
}

// TailRunFile returns the last n lines from a per-run worker log file.
func TailRunFile(runID, workerIP string, n int, w io.Writer) error {
	if !validLogPathSegment(runID) {
		return fmt.Errorf("invalid run id %q", runID)
	}
	path, err := workerLogPath(filepath.Join(bucket.RunLogLocation, runID), workerIP)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	lines := make([]string, 0)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for _, line := range lines {
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	return nil
}
