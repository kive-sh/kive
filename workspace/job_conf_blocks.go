// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"

	"kive/conf"
)

// manifestBlock is one job.conf block. once rejects a second block with
// "duplicate <name>". emit is nil when EmitJobConf does not write the block
// (connect) or writes it outside manifestEmitOrder (min_allocations_count).
type manifestBlock struct {
	name  string
	once  bool
	parse func(m *Manifest, path string, b *conf.Block) error
	emit  func(m Manifest) []conf.Stmt
}

// manifestBlocks is the "known blocks" hint order.
var manifestBlocks = []manifestBlock{
	{name: "resources", parse: applyManifestResourcesBlock, emit: emitResourcesStmts},
	{name: "health_check", parse: applyManifestHealthCheckBlock, emit: emitHealthCheckStmts},
	{name: "certs", parse: applyManifestCertsBlock, emit: emitCertsStmts},
	{name: "files", parse: applyManifestFilesBlock, emit: emitFilesStmts},
	{name: "metrics_acl", once: true, parse: parseMetricsACLInto, emit: emitMetricsACLStmts},
	{name: "host_acl", parse: parseHostACLInto, emit: emitHostACLStmts},
	{name: "host_profile", once: true, parse: parseHostProfileInto, emit: emitHostProfileStmts},
	{name: "backup", once: true, parse: parseBackupInto, emit: emitBackupStmts},
	{name: "kube", once: true, parse: parseKubeInto, emit: emitKubeStmts},
	{name: "scrape", once: true, parse: parseScrapeInto, emit: emitScrapeStmts},
	{name: "constraints", once: true, parse: parseConstraintsInto, emit: emitConstraintsStmts},
	{name: "secrets", once: true, parse: parseSecretsInto, emit: emitSecretsStmts},
	{name: "connect", once: true, parse: parseConnectInto},
	{name: "hook", parse: applyManifestHook, emit: emitHookBlocks},
	{name: "upgrade_after", once: true, parse: applyUpgradeAfterBlock, emit: emitUpgradeAfterStmts},
	{name: "host_root", once: true, parse: parseHostRootBlock, emit: emitHostRootStmts},
	{name: "min_allocations_count", parse: applyManifestMinAllocationsBlock},
}

// manifestEmitOrder is EmitJobConf block order. min_allocations_count is
// written with the scalar calls, before these blocks. connect is not emitted.
var manifestEmitOrder = []string{
	"resources", "health_check", "certs", "files", "metrics_acl", "host_acl",
	"backup", "host_profile", "kube", "scrape", "constraints", "secrets", "hook",
	"upgrade_after", "host_root",
}

var manifestValidators = []func(*Manifest) error{
	validateMetricsACLPorts,
	validateHostACLPorts,
	validateScrapePorts,
}

var (
	manifestBlockFields []string
	manifestBlockIndex  map[string]*manifestBlock
)

func init() {
	manifestBlockFields = make([]string, len(manifestBlocks))
	manifestBlockIndex = make(map[string]*manifestBlock, len(manifestBlocks))
	for i := range manifestBlocks {
		block := &manifestBlocks[i]
		manifestBlockFields[i] = block.name
		manifestBlockIndex[block.name] = block
	}
}

func applyRegisteredBlock(m *Manifest, path string, b *conf.Block, seen map[string]bool) error {
	block, ok := manifestBlockIndex[b.Name]
	if !ok {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			fmt.Sprintf("unexpected block %q in manifest", b.Name)).
			WithHint("known blocks: " + joinKnown(manifestBlockFields))
	}
	if block.once && seen[block.name] {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "duplicate "+block.name)
	}
	if err := block.parse(m, path, b); err != nil {
		return err
	}
	seen[block.name] = true
	return nil
}

func appendEmittedBlocks(f *conf.File, m Manifest) {
	for _, name := range manifestEmitOrder {
		f.Stmts = append(f.Stmts, manifestBlockIndex[name].emit(m)...)
	}
}

func stmtIf(b *conf.Block) []conf.Stmt {
	if b == nil {
		return nil
	}
	return []conf.Stmt{b}
}

func emitResourcesStmts(m Manifest) []conf.Stmt { return stmtIf(emitResourcesBlock(m)) }

func emitHealthCheckStmts(m Manifest) []conf.Stmt {
	if m.HealthCheck == nil {
		return nil
	}
	return []conf.Stmt{emitHealthCheckBlock(m.HealthCheck)}
}

func emitCertsStmts(m Manifest) []conf.Stmt { return stmtIf(emitCertsBlock(m)) }

func emitFilesStmts(m Manifest) []conf.Stmt { return stmtIf(emitFilesBlock(m)) }

func emitMetricsACLStmts(m Manifest) []conf.Stmt {
	if m.MetricsACL == nil {
		return nil
	}
	return []conf.Stmt{emitMetricsACLBlock(m.MetricsACL)}
}

func emitHostACLStmts(m Manifest) []conf.Stmt {
	if len(m.HostACLs) == 0 {
		return nil
	}
	out := make([]conf.Stmt, len(m.HostACLs))
	for i := range m.HostACLs {
		out[i] = emitHostACLBlock(&m.HostACLs[i])
	}
	return out
}

func emitBackupStmts(m Manifest) []conf.Stmt {
	if m.Backup == nil {
		return nil
	}
	return []conf.Stmt{emitBackupBlock(m.Backup)}
}

func emitHostProfileStmts(m Manifest) []conf.Stmt {
	if m.HostProfile == nil {
		return nil
	}
	return []conf.Stmt{emitHostProfileBlock(m.HostProfile)}
}

func emitKubeStmts(m Manifest) []conf.Stmt {
	if m.Kube == nil {
		return nil
	}
	return []conf.Stmt{emitKubeBlock(m.Kube)}
}

func emitScrapeStmts(m Manifest) []conf.Stmt {
	if m.Scrape == nil {
		return nil
	}
	return []conf.Stmt{emitScrapeBlock(m.Scrape)}
}

func emitConstraintsStmts(m Manifest) []conf.Stmt {
	if m.Constraints == nil {
		return nil
	}
	return []conf.Stmt{emitConstraintsBlock(m.Constraints)}
}

func emitSecretsStmts(m Manifest) []conf.Stmt {
	if len(m.Secrets) == 0 {
		return nil
	}
	return []conf.Stmt{emitSecretsBlock(m.Secrets)}
}

func parseMetricsACLInto(m *Manifest, path string, b *conf.Block) error {
	acl, err := parseMetricsACLBlock(path, b)
	if err != nil {
		return err
	}
	m.MetricsACL = acl
	return nil
}

func parseHostACLInto(m *Manifest, path string, b *conf.Block) error {
	acl, err := parseHostACLBlock(path, b)
	if err != nil {
		return err
	}
	for _, existing := range m.HostACLs {
		if existing.Name == acl.Name {
			return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
				fmt.Sprintf("duplicate host_acl %q", acl.Name))
		}
	}
	m.HostACLs = append(m.HostACLs, *acl)
	return nil
}

func parseHostProfileInto(m *Manifest, path string, b *conf.Block) error {
	host, err := parseHostProfileBlock(path, b)
	if err != nil {
		return err
	}
	m.HostProfile = host
	return nil
}

func parseBackupInto(m *Manifest, path string, b *conf.Block) error {
	backup, err := parseBackupBlock(path, b)
	if err != nil {
		return err
	}
	m.Backup = backup
	return nil
}

func parseKubeInto(m *Manifest, path string, b *conf.Block) error {
	kube, err := parseKubeBlock(path, b)
	if err != nil {
		return err
	}
	m.Kube = kube
	return nil
}

func parseScrapeInto(m *Manifest, path string, b *conf.Block) error {
	scrape, err := parseScrapeBlock(path, b)
	if err != nil {
		return err
	}
	m.Scrape = scrape
	return nil
}

func parseConstraintsInto(m *Manifest, path string, b *conf.Block) error {
	constraints, err := parseConstraintsBlock(path, b)
	if err != nil {
		return err
	}
	m.Constraints = constraints
	return nil
}

func parseSecretsInto(m *Manifest, path string, b *conf.Block) error {
	secrets, err := parseSecretsBlock(path, b)
	if err != nil {
		return err
	}
	m.Secrets = secrets
	return nil
}

func parseConnectInto(m *Manifest, path string, b *conf.Block) error {
	connect, err := parseConnectBlock(path, b)
	if err != nil {
		return err
	}
	m.Connect = connect
	return nil
}
