// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kive/conf"
)

// ServerConfFileName is the config file at the server root.
const ServerConfFileName = "kive.server.conf"

// ErrInvalidServerConf is returned when kive.server.conf cannot be parsed or
// contains invalid values.
var ErrInvalidServerConf = errors.New("invalid kive.server.conf")

// DefaultMaxConcurrentOps is the CLI/conf default when max_concurrent_ops is unset.
const DefaultMaxConcurrentOps = 2

// ServerConf is the durable, non-secret process config for kive server.
// Token stays CLI/env-only. Root is not stored here (it locates this file).
type ServerConf struct {
	Addr              string
	TLSCert           string
	TLSKey            string
	MaxConcurrentOps  *int
	WebhookFile       string
	ClickHouseDSNFile string
	TrustedProxy      *bool
	MCPActions        *bool
}

// ServerConfPath returns <root>/kive.server.conf.
func ServerConfPath(root string) string {
	return filepath.Join(root, ServerConfFileName)
}

// LoadServerConf reads kive.server.conf from root. Missing file yields empty defaults.
func LoadServerConf(root string) (ServerConf, error) {
	abs, err := absPath(root)
	if err != nil {
		return ServerConf{}, fmt.Errorf("%w: resolve root: %v", ErrInvalidServerConf, err)
	}
	confPath := ServerConfPath(abs)
	data, err := conf.ReadBytes(confPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ServerConf{}, nil
		}
		return ServerConf{}, fmt.Errorf("%w: read %s: %v", ErrInvalidServerConf, confPath, err)
	}
	confVal, err := ParseServerConf(confPath, data)
	if err != nil {
		return ServerConf{}, fmt.Errorf("%w: %v", ErrInvalidServerConf, err)
	}
	if err := confVal.validate(); err != nil {
		return ServerConf{}, fmt.Errorf("%w: %s: %v", ErrInvalidServerConf, confPath, err)
	}
	return confVal, nil
}

// ParseServerConf lowers block-dialect server conf.
func ParseServerConf(filePath string, data []byte) (ServerConf, error) {
	f, err := conf.Parse(filePath, data)
	if err != nil {
		return ServerConf{}, err
	}
	var c ServerConf
	known := []string{
		"addr", "tls_cert", "tls_key", "max_concurrent_ops", "webhook_file", "clickhouse_dsn_file", "trusted_proxy", "mcp_actions",
	}
	for _, stmt := range f.Stmts {
		call, ok := stmt.(*conf.Call)
		if !ok {
			return ServerConf{}, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"kive.server.conf only allows setting calls")
		}
		switch call.Name {
		case "addr":
			s, err := conf.SingleStringArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.Addr = s
		case "tls_cert":
			s, err := conf.SingleStringArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.TLSCert = s
		case "tls_key":
			s, err := conf.SingleStringArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.TLSKey = s
		case "max_concurrent_ops":
			n, err := conf.SingleIntArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.MaxConcurrentOps = &n
		case "webhook_file":
			s, err := conf.SingleStringArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.WebhookFile = s
		case "clickhouse_dsn_file":
			s, err := conf.SingleStringArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.ClickHouseDSNFile = s
		case "trusted_proxy":
			b, err := conf.SingleBoolArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.TrustedProxy = &b
		case "mcp_actions":
			b, err := conf.SingleBoolArg(call, filePath)
			if err != nil {
				return ServerConf{}, err
			}
			c.MCPActions = &b
		default:
			return ServerConf{}, conf.UnknownSetting(filePath, call.NamePos, call.Name, known)
		}
	}
	return c, nil
}

func (c ServerConf) validate() error {
	if c.MaxConcurrentOps != nil && *c.MaxConcurrentOps < 0 {
		return fmt.Errorf("max_concurrent_ops must be >= 0")
	}
	return nil
}

// ApplyServerConf copies non-empty conf fields onto opts. MaxConcurrentOps is
// applied only when set in conf (nil leaves opts unchanged; 0 means unlimited).
// Does not set Token or Root.
func ApplyServerConf(opts *Options, conf ServerConf) error {
	if opts == nil {
		return fmt.Errorf("options is nil")
	}
	if err := conf.validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidServerConf, err)
	}
	if v := strings.TrimSpace(conf.Addr); v != "" {
		opts.Addr = v
	}
	if v := strings.TrimSpace(conf.TLSCert); v != "" {
		opts.TLSCert = v
	}
	if v := strings.TrimSpace(conf.TLSKey); v != "" {
		opts.TLSKey = v
	}
	if conf.MaxConcurrentOps != nil {
		opts.MaxConcurrentOps = *conf.MaxConcurrentOps
	}
	if v := strings.TrimSpace(conf.WebhookFile); v != "" {
		opts.WebhookFile = v
	}
	if v := strings.TrimSpace(conf.ClickHouseDSNFile); v != "" {
		opts.ClickHouseDSNFile = v
	}
	if conf.TrustedProxy != nil {
		opts.TrustedProxy = *conf.TrustedProxy
	}
	if conf.MCPActions != nil {
		opts.MCPActions = *conf.MCPActions
	}
	return nil
}
