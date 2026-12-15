// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"kive/conf"
)

func parseSecretsBlock(filePath string, b *conf.Block) ([]SecretSpec, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secrets block must not have an identifier")
	}
	if len(b.Body) == 0 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secrets requires a secret")
	}
	var out []SecretSpec
	seen := map[string]struct{}{}
	for _, stmt := range b.Body {
		child, ok := stmt.(*conf.Block)
		if !ok || child.ID != "" || !validSecretKey(child.Name) {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "secrets body only allows secret blocks")
		}
		if _, ok := seen[child.Name]; ok {
			return nil, conf.Err(filePath, child.NamePos.Line, child.NamePos.Column, "duplicate secret "+child.Name)
		}
		spec, err := parseSecretSpecBlock(filePath, child)
		if err != nil {
			return nil, err
		}
		seen[child.Name] = struct{}{}
		out = append(out, *spec)
	}
	return out, nil
}

func parseSecretSpecBlock(filePath string, b *conf.Block) (*SecretSpec, error) {
	spec := &SecretSpec{Name: b.Name}
	var actions int
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "generate":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if n < 1 || n > 64 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "generate expects 1 to 64 bytes")
				}
				spec.Generate = n
				actions++
			case "hex":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if n < 1 || n > 32 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "hex expects 1 to 32 bytes")
				}
				spec.HexBytes = n
				actions++
			case "value":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if text == "" {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "value must not be empty")
				}
				spec.Value = text
				spec.HasValue = true
				actions++
			case "sha256":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validSecretKey(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "sha256 must name a secret")
				}
				spec.SHA256 = text
				actions++
			case "sha256_once":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validSecretKey(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "sha256_once must name a secret")
				}
				spec.SHA256Once = text
				actions++
			case "bcrypt":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validSecretKey(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "bcrypt must name a secret")
				}
				spec.Bcrypt = text
				actions++
			case "from_env":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validEnvName(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "from_env must be an environment variable name")
				}
				spec.FromEnv = text
				actions++
			case "copy_setting":
				args, err := conf.AsStrings(s, filePath)
				if err != nil {
					return nil, err
				}
				if len(args) < 1 || len(args) > 2 || !manifestToken(args[0]) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "copy_setting expects a job setting and an optional default job")
				}
				spec.CopySetting = args[0]
				if len(args) == 2 {
					if err := ValidateJobName(args[1]); err != nil {
						return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "copy_setting default must be a job name")
					}
					spec.CopyDefault = args[1]
				}
			case "require":
				if len(s.Args) != 0 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "require takes no arguments")
				}
				spec.Require = true
			case "sync":
				if len(s.Args) != 0 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "sync takes no arguments")
				}
				spec.Sync = true
			case "rotate":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validSecretKey(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "rotate must name a secret flag")
				}
				spec.Rotate = text
			default:
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "secret allows generate, hex, value, sha256, from_env, copy_setting, sync, rotate, require, and when")
			}
		case *conf.Block:
			if s.Name != "when" || spec.When != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "secret allows one when")
			}
			when, err := parseHealthCheckWhenBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			spec.When = when
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "secret allows generate, hex, value, sha256, from_env, copy_setting, require, and when")
		}
	}
	if actions > 1 {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secret allows one of generate, hex, value, sha256, sha256_once, bcrypt, or from_env")
	}
	if actions == 0 && spec.CopySetting == "" && !spec.Require {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "secret requires generate, hex, value, sha256, sha256_once, bcrypt, from_env, copy_setting, or require")
	}
	if spec.Sync && spec.CopySetting == "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "sync requires copy_setting")
	}
	if spec.Rotate != "" && spec.Generate == 0 && spec.HexBytes == 0 && !spec.HasValue {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "rotate requires generate, hex, or value")
	}
	return spec, nil
}

func validEnvName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			continue
		case r >= 'a' && r <= 'z' && i > 0:
			continue
		default:
			return false
		}
	}
	return (name[0] >= 'A' && name[0] <= 'Z') || name[0] == '_'
}

func emitSecretsBlock(specs []SecretSpec) *conf.Block {
	b := &conf.Block{Name: "secrets"}
	for _, spec := range specs {
		child := &conf.Block{Name: spec.Name}
		switch {
		case spec.Generate > 0:
			child.Body = append(child.Body, conf.CallStmtInt("generate", spec.Generate))
		case spec.HexBytes > 0:
			child.Body = append(child.Body, conf.CallStmtInt("hex", spec.HexBytes))
		case spec.HasValue:
			child.Body = append(child.Body, conf.CallStmt("value", spec.Value))
		case spec.SHA256 != "":
			child.Body = append(child.Body, conf.CallStmt("sha256", spec.SHA256))
		case spec.SHA256Once != "":
			child.Body = append(child.Body, conf.CallStmt("sha256_once", spec.SHA256Once))
		case spec.Bcrypt != "":
			child.Body = append(child.Body, conf.CallStmt("bcrypt", spec.Bcrypt))
		case spec.FromEnv != "":
			child.Body = append(child.Body, conf.CallStmt("from_env", spec.FromEnv))
		}
		if spec.CopySetting != "" {
			if spec.CopyDefault != "" {
				child.Body = append(child.Body, conf.CallStmt("copy_setting", spec.CopySetting, spec.CopyDefault))
			} else {
				child.Body = append(child.Body, conf.CallStmt("copy_setting", spec.CopySetting))
			}
		}
		if spec.Sync {
			child.Body = append(child.Body, &conf.Call{Name: "sync"})
		}
		if spec.Rotate != "" {
			child.Body = append(child.Body, conf.CallStmt("rotate", spec.Rotate))
		}
		if spec.Require {
			child.Body = append(child.Body, &conf.Call{Name: "require"})
		}
		if spec.When != nil {
			when := &conf.Block{Name: "when"}
			args := append([]string{spec.When.Setting}, spec.When.Values...)
			when.Body = append(when.Body, conf.CallStmt("setting", args...))
			child.Body = append(child.Body, when)
		}
		b.Body = append(b.Body, child)
	}
	return b
}
