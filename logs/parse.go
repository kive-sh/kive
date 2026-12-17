// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package logs

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Entry is one parsed structured log line.
type Entry struct {
	Raw    string
	Fields map[string]string
}

// ParseLine parses a bucket log line (kv, json, or payload-only stream).
func ParseLine(line string) Entry {
	line = strings.TrimSpace(line)
	if line == "" {
		return Entry{Raw: line, Fields: map[string]string{}}
	}
	if strings.HasPrefix(line, "{") {
		return parseJSONLine(line)
	}
	if strings.HasPrefix(line, "| ") || strings.HasPrefix(line, "! ") {
		stream := "stdout"
		msg := strings.TrimPrefix(line, "| ")
		if strings.HasPrefix(line, "! ") {
			stream = "stderr"
			msg = strings.TrimPrefix(line, "! ")
		}
		return Entry{
			Raw: line,
			Fields: map[string]string{
				"stream": stream,
				"msg":    msg,
			},
		}
	}
	return Entry{Raw: line, Fields: parseKVLine(line)}
}

func parseJSONLine(line string) Entry {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var payload map[string]any
	if err := dec.Decode(&payload); err != nil {
		return Entry{Raw: line, Fields: parseKVLine(line)}
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		// Trailing junk is not a single JSON log line. Fall back to kv parsing.
		return Entry{Raw: line, Fields: parseKVLine(line)}
	}
	fields := make(map[string]string, len(payload))
	for key, value := range payload {
		switch v := value.(type) {
		case string:
			fields[key] = v
		case json.Number:
			fields[key] = v.String()
		case bool:
			fields[key] = strconv.FormatBool(v)
		case nil:
			continue
		default:
			fields[key] = fmt.Sprint(v)
		}
	}
	return Entry{Raw: line, Fields: fields}
}

func parseKVLine(line string) map[string]string {
	fields := make(map[string]string)
	for len(line) > 0 {
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			break
		}
		key := line[:eq]
		line = line[eq+1:]
		value, rest := readKVValue(line)
		fields[key] = value
		line = strings.TrimSpace(rest)
	}
	return fields
}

func readKVValue(line string) (value, rest string) {
	if line == "" {
		return "", ""
	}
	if line[0] == '"' {
		var b strings.Builder
		escaped := false
		for i := 1; i < len(line); i++ {
			ch := line[i]
			if escaped {
				// Writers escape \\ and \". Older lines left other backslashes
				// literal inside quotes (for example Windows paths); keep those.
				if ch != '\\' && ch != '"' {
					b.WriteByte('\\')
				}
				b.WriteByte(ch)
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				return b.String(), strings.TrimSpace(line[i+1:])
			}
			b.WriteByte(ch)
		}
		return b.String(), ""
	}
	if space := strings.IndexByte(line, ' '); space >= 0 {
		return line[:space], line[space+1:]
	}
	return line, ""
}

func field(entry Entry, key string) string {
	if entry.Fields == nil {
		return ""
	}
	return entry.Fields[key]
}

func shortRunID(runID string) string {
	if len(runID) <= 8 {
		return runID
	}
	return runID[:8]
}
