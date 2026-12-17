// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"kive/conf"
)

var hostProfileSysctlKeyRe = regexp.MustCompile(`^[a-z0-9_.]+$`)

// HostProfileSysctl is one sysctl requirement or preference on the worker.
type HostProfileSysctl struct {
	Key   string `json:"key"`
	Op    string `json:"op"` // >=, <=, =
	Value int    `json:"value"`
}

// HostProfile is the job.conf host_profile block: checks, not writes.
// A non-nil value, including an empty block, means the job needs the kive
// host profile applied on the worker.
type HostProfile struct {
	Sysctls       []HostProfileSysctl `json:"sysctls,omitempty"`
	PreferSysctls []HostProfileSysctl `json:"prefer_sysctls,omitempty"`
	Overcommit    []int               `json:"overcommit,omitempty"`
}

func parseHostProfileBlock(filePath string, b *conf.Block) (*HostProfile, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "host_profile block must not have an identifier")
	}
	host := &HostProfile{}
	known := []string{"sysctl", "prefer_sysctl", "overcommit"}
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "host_profile body only allows calls")
		}
		if !containsString(known, c.Name) {
			return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, fmt.Sprintf("unknown host_profile call %q", c.Name)).
				WithHint("known: " + strings.Join(known, ", "))
		}
		switch c.Name {
		case "overcommit":
			if len(c.Args) == 0 {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "overcommit requires at least one mode")
			}
			var vals []int
			for _, arg := range c.Args {
				v, err := conf.AsInt(arg.Value, filePath)
				if err != nil {
					return nil, err
				}
				vals = append(vals, v)
			}
			for _, v := range vals {
				switch v {
				case 0, 1, 2:
				default:
					return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "overcommit modes must be 0, 1, or 2")
				}
			}
			host.Overcommit = vals
		case "sysctl", "prefer_sysctl":
			rule, err := parseHostProfileSysctlCall(c, filePath)
			if err != nil {
				return nil, err
			}
			if c.Name == "sysctl" {
				host.Sysctls = append(host.Sysctls, rule)
			} else {
				host.PreferSysctls = append(host.PreferSysctls, rule)
			}
		}
	}
	return host, nil
}

func parseHostProfileSysctlCall(c *conf.Call, filePath string) (HostProfileSysctl, error) {
	if len(c.Args) != 3 {
		return HostProfileSysctl{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, c.Name+" requires (key, op, value)")
	}
	key, err := conf.AsString(c.Args[0].Value, filePath)
	if err != nil {
		return HostProfileSysctl{}, err
	}
	if !hostProfileSysctlKeyRe.MatchString(key) {
		return HostProfileSysctl{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "sysctl key must match [a-z0-9_.]+")
	}
	op, err := conf.AsString(c.Args[1].Value, filePath)
	if err != nil {
		return HostProfileSysctl{}, err
	}
	switch op {
	case ">=", "<=", "=":
	default:
		return HostProfileSysctl{}, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "sysctl op must be >=, <=, or =")
	}
	val, err := conf.AsInt(c.Args[2].Value, filePath)
	if err != nil {
		return HostProfileSysctl{}, err
	}
	return HostProfileSysctl{Key: key, Op: op, Value: val}, nil
}

func emitHostProfileBlock(host *HostProfile) *conf.Block {
	if host == nil {
		return nil
	}
	b := &conf.Block{Name: "host_profile"}
	for _, rule := range host.Sysctls {
		b.Body = append(b.Body, emitHostProfileSysctlCall("sysctl", rule))
	}
	for _, rule := range host.PreferSysctls {
		b.Body = append(b.Body, emitHostProfileSysctlCall("prefer_sysctl", rule))
	}
	if len(host.Overcommit) > 0 {
		c := &conf.Call{Name: "overcommit"}
		for _, v := range host.Overcommit {
			c.Args = append(c.Args, conf.Arg{Value: &conf.NumberLit{
				Text: strconv.Itoa(v), Int: int64(v), Float: float64(v),
			}})
		}
		b.Body = append(b.Body, c)
	}
	return b
}

func emitHostProfileSysctlCall(name string, rule HostProfileSysctl) *conf.Call {
	return &conf.Call{
		Name: name,
		Args: []conf.Arg{
			{Value: &conf.StringLit{Value: rule.Key}},
			{Value: &conf.StringLit{Value: rule.Op}},
			{Value: &conf.NumberLit{
				Text: strconv.Itoa(rule.Value), Int: int64(rule.Value), Float: float64(rule.Value),
			}},
		},
	}
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// EvalHostProfileSysctl reports whether the worker value satisfies the rule.
func EvalHostProfileSysctl(rule HostProfileSysctl, have int) bool {
	switch rule.Op {
	case ">=":
		return have >= rule.Value
	case "<=":
		return have <= rule.Value
	case "=":
		return have == rule.Value
	default:
		return false
	}
}
