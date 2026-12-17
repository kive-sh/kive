// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"strconv"
	"strings"

	"kive/conf"
)

func applyManifestMinAllocationsBlock(m *Manifest, path string, b *conf.Block) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"min_allocations_count block must not have an identifier")
	}
	if len(b.Body) == 0 {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"min_allocations_count block requires at least one role(...)").
			WithHint(`role("data") or count(1, 3, 5) { role("leader") }`)
	}
	seen := map[string]struct{}{}
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			if s.Name != "role" {
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					"min_allocations_count block only allows role(...) and count(...) { ... }").
					WithHint(`role("data") or count(1, 3, 5) { role("leader") }`)
			}
			rule, err := parseMinAllocationRole(s, path)
			if err != nil {
				return err
			}
			if err := appendMinAllocationRole(path, s.NamePos, seen, &m.MinAllocationRoles, rule); err != nil {
				return err
			}
		case *conf.Block:
			if s.Name != "count" {
				return conf.Err(path, s.NamePos.Line, s.NamePos.Column,
					"min_allocations_count block only allows role(...) and count(...) { ... }").
					WithHint(`role("data") or count(1, 3, 5) { role("leader") }`)
			}
			if err := parseMinAllocationCountBlock(path, s, seen, &m.MinAllocationRoles); err != nil {
				return err
			}
		default:
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"min_allocations_count block only allows role(...) and count(...) { ... }").
				WithHint(`role("data") or count(1, 3, 5) { role("leader") }`)
		}
	}
	return nil
}

func appendMinAllocationRole(path string, pos conf.Pos, seen map[string]struct{}, roles *[]MinAllocationRole, rule MinAllocationRole) error {
	key := strings.ToLower(rule.Role)
	if _, ok := seen[key]; ok {
		return conf.Err(path, pos.Line, pos.Column, fmt.Sprintf("duplicate role %q", rule.Role))
	}
	seen[key] = struct{}{}
	*roles = append(*roles, rule)
	return nil
}

func parseMinAllocationRole(c *conf.Call, path string) (MinAllocationRole, error) {
	if len(c.Args) < 1 || len(c.Args) > 2 {
		return MinAllocationRole{}, conf.Err(path, c.NamePos.Line, c.NamePos.Column,
			"role expects a name and an optional count list").
			WithHint(`role("data") or role("leader", [1, 3, 5])`)
	}
	name, err := conf.AsString(c.Args[0].Value, path)
	if err != nil {
		return MinAllocationRole{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return MinAllocationRole{}, conf.Err(path, c.NamePos.Line, c.NamePos.Column,
			"role name is empty")
	}
	rule := MinAllocationRole{Role: name}
	if len(c.Args) == 1 {
		return rule, nil
	}
	list, ok := c.Args[1].Value.(*conf.ListLit)
	if !ok {
		return MinAllocationRole{}, conf.Err(path, c.Args[1].Value.Pos().Line, c.Args[1].Value.Pos().Column,
			"role counts must be a list").
			WithHint(`role("leader", [1, 3, 5])`)
	}
	counts, err := parseMinAllocationCounts(path, list.Elems)
	if err != nil {
		return MinAllocationRole{}, err
	}
	rule.Counts = counts
	return rule, nil
}

func parseMinAllocationCountBlock(path string, b *conf.Block, seen map[string]struct{}, roles *[]MinAllocationRole) error {
	if b.ID != "" {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"count block must not have an identifier").
			WithHint(`count(1, 3, 5) { role("leader") }`)
	}
	if len(b.Args) == 0 {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"count expects 1, 3, 5 or another list").
			WithHint(`count(1, 3, 5) { role("leader") }`)
	}
	values := make([]conf.Value, len(b.Args))
	for i, arg := range b.Args {
		values[i] = arg.Value
	}
	counts, err := parseMinAllocationCounts(path, values)
	if err != nil {
		return err
	}
	if len(b.Body) == 0 {
		return conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			"count requires a role(...)").
			WithHint(`count(1, 3, 5) { role("leader") }`)
	}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok || c.Name != "role" {
			return conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				"count block only allows role(...)")
		}
		if len(c.Args) != 1 {
			return conf.Err(path, c.NamePos.Line, c.NamePos.Column,
				"role inside count takes only a name").
				WithHint(`role("leader")`)
		}
		name, err := conf.AsString(c.Args[0].Value, path)
		if err != nil {
			return err
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return conf.Err(path, c.NamePos.Line, c.NamePos.Column, "role name is empty")
		}
		rule := MinAllocationRole{Role: name, Counts: append([]int(nil), counts...)}
		if err := appendMinAllocationRole(path, c.NamePos, seen, roles, rule); err != nil {
			return err
		}
	}
	return nil
}

func parseMinAllocationCounts(path string, values []conf.Value) ([]int, error) {
	seen := map[int]struct{}{}
	counts := make([]int, 0, len(values))
	for _, el := range values {
		num, ok := el.(*conf.NumberLit)
		if !ok || num.IsFloat {
			return nil, conf.Err(path, el.Pos().Line, el.Pos().Column, "count must be an integer")
		}
		if num.Int < 1 || num.Int > int64(^uint(0)>>1) {
			return nil, conf.Err(path, el.Pos().Line, el.Pos().Column, "count must be >= 1")
		}
		n := int(num.Int)
		if _, ok := seen[n]; ok {
			return nil, conf.Err(path, el.Pos().Line, el.Pos().Column, fmt.Sprintf("duplicate count %d", n))
		}
		seen[n] = struct{}{}
		counts = append(counts, n)
	}
	return counts, nil
}

func emitMinAllocationsBlock(m Manifest) *conf.Block {
	if len(m.MinAllocationRoles) == 0 {
		return nil
	}
	type roleGroup struct {
		counts []int
		roles  []string
	}
	var groups []roleGroup
	groupAt := map[string]int{}
	for _, rule := range m.MinAllocationRoles {
		if len(rule.Counts) == 0 {
			continue
		}
		key := minAllocationCountsKey(rule.Counts)
		if i, ok := groupAt[key]; ok {
			groups[i].roles = append(groups[i].roles, rule.Role)
			continue
		}
		groupAt[key] = len(groups)
		groups = append(groups, roleGroup{counts: append([]int(nil), rule.Counts...), roles: []string{rule.Role}})
	}

	b := &conf.Block{Name: "min_allocations_count"}
	emitted := map[string]struct{}{}
	for _, rule := range m.MinAllocationRoles {
		if len(rule.Counts) == 0 {
			b.Body = append(b.Body, conf.CallStmt("role", rule.Role))
			continue
		}
		key := minAllocationCountsKey(rule.Counts)
		if _, ok := emitted[key]; ok {
			continue
		}
		emitted[key] = struct{}{}
		group := groups[groupAt[key]]
		if len(group.roles) == 1 {
			b.Body = append(b.Body, minAllocationRoleCall(group.roles[0], group.counts))
			continue
		}
		cb := &conf.Block{Name: "count"}
		for _, n := range group.counts {
			cb.Args = append(cb.Args, conf.Arg{Value: conf.Int(n)})
		}
		for _, role := range group.roles {
			cb.Body = append(cb.Body, conf.CallStmt("role", role))
		}
		b.Body = append(b.Body, cb)
	}
	return b
}

func minAllocationRoleCall(role string, counts []int) *conf.Call {
	call := &conf.Call{Name: "role", Args: []conf.Arg{{Value: conf.Str(role)}}}
	if len(counts) == 0 {
		return call
	}
	elems := make([]conf.Value, len(counts))
	for i, n := range counts {
		elems[i] = conf.Int(n)
	}
	call.Args = append(call.Args, conf.Arg{Value: conf.List(elems...)})
	return call
}

func minAllocationCountsKey(counts []int) string {
	parts := make([]string, len(counts))
	for i, n := range counts {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}
