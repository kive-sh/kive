// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"strings"

	"kive/conf"
)

// HostRoot declares that a job needs a rootful bucket (ssh.use_sudo true).
// Nil means the job is valid on a rootless bucket.
type HostRoot struct {
	Unconditional bool             `json:"unconditional,omitempty"`
	When          *HealthCheckWhen   `json:"when,omitempty"`
	Nonempty      string             `json:"nonempty,omitempty"`
}

// HostRootApplies reports whether the host_root requirement is active for
// the given merged job settings (vars.conf plus jobs profile).
func HostRootApplies(h *HostRoot, settings map[string]string) bool {
	if h == nil {
		return false
	}
	if h.Unconditional {
		return true
	}
	if h.Nonempty != "" {
		return strings.TrimSpace(settings[h.Nonempty]) != ""
	}
	if h.When != nil {
		value := ""
		if settings != nil {
			value = settings[h.When.Setting]
		}
		return h.When.Matches(value)
	}
	return false
}

func applyHostRootCall(m *Manifest, path string, c *conf.Call) error {
	if m.HostRoot != nil {
		return conf.Err(path, c.NamePos.Line, c.NamePos.Column, "duplicate host_root")
	}
	v, err := conf.SingleBoolArg(c, path)
	if err != nil {
		return err
	}
	if !v {
		return conf.Err(path, c.NamePos.Line, c.NamePos.Column, "host_root(false) is not allowed; omit host_root for rootless jobs")
	}
	m.HostRoot = &HostRoot{Unconditional: true}
	return nil
}

func parseHostRootBlock(m *Manifest, path string, b *conf.Block) error {
	if m.HostRoot != nil {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "duplicate host_root")
	}
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "host_root block must not have an identifier")
	}
	var whenBlock *conf.Block
	for _, stmt := range b.Body {
		wb, ok := stmt.(*conf.Block)
		if !ok {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column, "host_root allows only when { ... }")
		}
		if wb.Name != "when" {
			return conf.Err(path, wb.NamePos.Line, wb.NamePos.Column, "host_root allows only when { ... }")
		}
		if whenBlock != nil {
			return conf.Err(path, wb.NamePos.Line, wb.NamePos.Column, "host_root allows one when block")
		}
		whenBlock = wb
	}
	if whenBlock == nil {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column, "host_root requires when { ... } or use host_root(true)")
	}
	when, nonempty, err := parseRequiredWhenBlock(path, whenBlock)
	if err != nil {
		return err
	}
	m.HostRoot = &HostRoot{When: when, Nonempty: nonempty}
	return nil
}

func emitHostRootStmts(m Manifest) []conf.Stmt {
	h := m.HostRoot
	if h == nil || h.Unconditional {
		return nil
	}
	block := &conf.Block{Name: "host_root"}
	when := &conf.Block{Name: "when"}
	if h.Nonempty != "" {
		when.Body = append(when.Body, conf.CallStmt("nonempty", h.Nonempty))
	} else if h.When != nil {
		args := append([]string{h.When.Setting}, h.When.Values...)
		when.Body = append(when.Body, conf.CallStmt("setting", args...))
	}
	block.Body = append(block.Body, when)
	return []conf.Stmt{block}
}