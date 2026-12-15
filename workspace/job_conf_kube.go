// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"strings"

	"kive/conf"
)

func parseKubeBlock(filePath string, b *conf.Block) (*Kube, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "kube block must not have an identifier")
	}
	kube := &Kube{}
	known := []string{"description", "start_sec", "stop_sec", "oom_score", "nofile", "nproc", "thp", "auto_update", "memlock", "log_max", "shm"}
	var sawDescription bool
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Block:
			if s.Name != "shm" {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "kube body only allows calls and shm")
			}
			if kube.SHM != nil {
				return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "kube allows one shm")
			}
			shm, err := parseKubeSHMBlock(filePath, s)
			if err != nil {
				return nil, err
			}
			kube.SHM = shm
		case *conf.Call:
			switch s.Name {
			case "description":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validBackupDescription(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "description must be a short label")
				}
				kube.Description = text
				sawDescription = true
			case "start_sec", "stop_sec", "oom_score", "nofile", "nproc":
				n, err := conf.SingleIntArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if n <= 0 {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, s.Name+" must be >= 1")
				}
				switch s.Name {
				case "start_sec", "stop_sec":
					if n > 86400 {
						return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, s.Name+" must be from 1 to 86400")
					}
					if s.Name == "start_sec" {
						kube.StartSec = n
					} else {
						kube.StopSec = n
					}
				case "oom_score":
					if n > 1000 {
						return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "oom_score must be from 1 to 1000")
					}
					kube.OOMScore = n
				case "nofile":
					if n > 1048576 {
						return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "nofile must be from 1 to 1048576")
					}
					kube.NoFile = n
				default:
					if n > 1048576 {
						return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "nproc must be from 1 to 1048576")
					}
					kube.NProc = n
				}
			case "thp", "auto_update", "memlock":
				v, err := conf.SingleBoolArg(s, filePath)
				if err != nil {
					return nil, err
				}
				switch s.Name {
				case "thp":
					kube.THP = v
				case "auto_update":
					kube.AutoUpdate = v
				default:
					kube.Memlock = v
				}
			case "log_max":
				text, err := conf.SingleStringArg(s, filePath)
				if err != nil {
					return nil, err
				}
				if !validLogMax(text) {
					return nil, conf.Err(filePath, s.NamePos.Line, s.NamePos.Column, "log_max must be a size such as 100m")
				}
				kube.LogMax = text
			default:
				return nil, conf.UnknownSetting(filePath, s.NamePos, s.Name, known)
			}
		default:
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "kube body only allows calls and shm")
		}
	}
	if !sawDescription {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "kube requires description(...)")
	}
	return kube, nil
}

func parseKubeSHMBlock(filePath string, b *conf.Block) (*KubeSHM, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "shm block must not have an identifier")
	}
	shm := &KubeSHM{Div: 4}
	known := []string{"path", "div", "add_mb"}
	var sawPath bool
	for _, stmt := range b.Body {
		c, ok := stmt.(*conf.Call)
		if !ok {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column, "shm body only allows calls")
		}
		switch c.Name {
		case "path":
			s, err := conf.SingleStringArg(c, filePath)
			if err != nil {
				return nil, err
			}
			cleaned, err := cleanJobRelativePath(s)
			if err != nil || strings.HasPrefix(cleaned, "/") {
				return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "shm path must stay in the job directory")
			}
			shm.Path = cleaned
			sawPath = true
		case "div", "add_mb":
			n, err := conf.SingleIntArg(c, filePath)
			if err != nil {
				return nil, err
			}
			if c.Name == "div" {
				if n <= 0 {
					return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "div must be >= 1")
				}
				shm.Div = n
			} else {
				if n < 0 {
					return nil, conf.Err(filePath, c.NamePos.Line, c.NamePos.Column, "add_mb must be >= 0")
				}
				shm.AddMB = n
			}
		default:
			return nil, conf.UnknownSetting(filePath, c.NamePos, c.Name, known)
		}
	}
	if !sawPath {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column, "shm requires path(...)")
	}
	return shm, nil
}

func validLogMax(s string) bool {
	if len(s) < 2 || len(s) > 8 {
		return false
	}
	unit := s[len(s)-1]
	if unit != 'k' && unit != 'm' && unit != 'g' && unit != 'K' && unit != 'M' && unit != 'G' {
		return false
	}
	if s[0] == '0' {
		return false
	}
	for _, r := range s[:len(s)-1] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func emitKubeBlock(kube *Kube) *conf.Block {
	b := &conf.Block{Name: "kube"}
	b.Body = append(b.Body, conf.CallStmt("description", kube.Description))
	if kube.StartSec != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("start_sec", kube.StartSec))
	}
	if kube.StopSec != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("stop_sec", kube.StopSec))
	}
	if kube.OOMScore != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("oom_score", kube.OOMScore))
	}
	if kube.NoFile != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("nofile", kube.NoFile))
	}
	if kube.NProc != 0 {
		b.Body = append(b.Body, conf.CallStmtInt("nproc", kube.NProc))
	}
	if kube.THP {
		b.Body = append(b.Body, conf.CallStmtBool("thp", true))
	}
	if kube.AutoUpdate {
		b.Body = append(b.Body, conf.CallStmtBool("auto_update", true))
	}
	if kube.Memlock {
		b.Body = append(b.Body, conf.CallStmtBool("memlock", true))
	}
	if kube.LogMax != "" {
		b.Body = append(b.Body, conf.CallStmt("log_max", kube.LogMax))
	}
	if kube.SHM != nil {
		shm := &conf.Block{Name: "shm"}
		shm.Body = append(shm.Body, conf.CallStmt("path", kube.SHM.Path))
		shm.Body = append(shm.Body, conf.CallStmtInt("div", kube.SHM.Div))
		shm.Body = append(shm.Body, conf.CallStmtInt("add_mb", kube.SHM.AddMB))
		b.Body = append(b.Body, shm)
	}
	return b
}
