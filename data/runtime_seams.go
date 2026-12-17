// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package data

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"strconv"
)

// Function variables below are the real implementations. Tests replace one
// only when that statement cannot be executed against SQLite or the filesystem.

var readPublicIDEntropy = rand.Read

var acceptPublicID = IsPublicID

var closeSQLRows = func(rows *sql.Rows) error {
	return rows.Close()
}

var marshalPromotionState = func(state PromotionState) ([]byte, error) {
	return json.MarshalIndent(state, "", "  ")
}

var healthColorMixed = func(healthy, unhealthy int) bool {
	return healthy > 0 && unhealthy > 0
}

var parsePortNumber = strconv.Atoi

var validateScriptName = ValidateCommandScriptName

var entryInfo = func(entry fs.DirEntry) (fs.FileInfo, error) {
	return entry.Info()
}

var pathRel = filepath.Rel

var absPath = filepath.Abs

var prometheusCandidates = prometheusRelPathCandidates
