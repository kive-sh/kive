// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package workspace

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"kive/bucket"
	"kive/conf"
	"kive/utils"
)

// ConnectEntry is one named card under job.conf connect { ... }.
type ConnectEntry struct {
	Name              string   `json:"name"`
	Title             string   `json:"title"`
	Role              string   `json:"role"` // primary (default) or backing
	Port              string   `json:"port"`
	Endpoint          string   `json:"endpoint"` // each, join, or setting:<key>
	TLS               string   `json:"tls"`      // none, verify-ca, verify-full
	ClientCert        bool     `json:"client_cert,omitempty"`
	User              string   `json:"user,omitempty"`
	UserSecret        string   `json:"user_secret,omitempty"`
	PasswordSecret    string   `json:"password_secret,omitempty"`
	PasswordSecretJob string   `json:"password_secret_job_setting,omitempty"`
	TokenSecret       string   `json:"token_secret,omitempty"`
	TokenSecretJob    string   `json:"token_secret_job_setting,omitempty"`
	Reachable         string   `json:"reachable"` // any, workers, or setting:<key>
	AllocRoles        []string `json:"alloc_roles,omitempty"`
	Snippets          []string `json:"snippets,omitempty"`
	Note              string   `json:"note,omitempty"`
}

const (
	connectRolePrimary = "primary"
	connectRoleBacking = "backing"
)

func parseConnectBlock(filePath string, b *conf.Block) (map[string]ConnectEntry, error) {
	if b.ID != "" {
		return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
			"connect block must not have an identifier")
	}
	out := map[string]ConnectEntry{}
	for _, stmt := range b.Body {
		inner, ok := stmt.(*conf.Block)
		if !ok {
			return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
				"connect body only allows named entry blocks")
		}
		entryID := strings.TrimSpace(inner.ID)
		if entryID == "" {
			entryID = strings.TrimSpace(inner.Name)
		}
		if entryID == "" || entryID == "connect" {
			return nil, conf.Err(filePath, inner.NamePos.Line, inner.NamePos.Column,
				"connect entry block requires an identifier")
		}
		entry, err := parseConnectEntry(filePath, inner)
		if err != nil {
			return nil, err
		}
		if _, dup := out[entryID]; dup {
			return nil, conf.Err(filePath, inner.NamePos.Line, inner.NamePos.Column,
				fmt.Sprintf("duplicate connect entry %q", entryID))
		}
		entry.Name = entryID
		out[entryID] = entry
	}
	return out, nil
}

func parseConnectEntry(path string, b *conf.Block) (ConnectEntry, error) {
	entryLabel := strings.TrimSpace(b.ID)
	if entryLabel == "" {
		entryLabel = strings.TrimSpace(b.Name)
	}
	known := []string{
		"title", "role", "port", "endpoint", "tls", "client_cert",
		"user", "user_secret", "password_secret", "token_secret",
		"reachable", "alloc_roles", "snippets", "note",
	}
	var e ConnectEntry
	e.Role = connectRolePrimary
	e.Endpoint = "each"
	e.TLS = "none"
	e.Reachable = "any"
	for _, stmt := range b.Body {
		switch s := stmt.(type) {
		case *conf.Call:
			switch s.Name {
			case "title":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.Title = strings.TrimSpace(v)
			case "role":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				v = strings.TrimSpace(v)
				if v != connectRolePrimary && v != connectRoleBacking {
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						`role must be "primary" or "backing"`)
				}
				e.Role = v
			case "port":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.Port = strings.TrimSpace(v)
			case "endpoint":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.Endpoint = strings.TrimSpace(v)
			case "tls":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				v = strings.TrimSpace(v)
				switch v {
				case "none", "verify-ca", "verify-full":
					e.TLS = v
				default:
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						`tls must be "none", "verify-ca", or "verify-full"`)
				}
			case "client_cert":
				b, err := conf.SingleBoolArg(s, path)
				if err != nil {
					return e, err
				}
				e.ClientCert = b
			case "user":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.User = strings.TrimSpace(v)
			case "user_secret":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.UserSecret = strings.TrimSpace(v)
			case "password_secret":
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return e, err
				}
				if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"password_secret expects a secret name")
				}
				e.PasswordSecret = strings.TrimSpace(args[0])
				if len(args) > 1 {
					e.PasswordSecretJob = strings.TrimSpace(args[1])
				}
			case "token_secret":
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return e, err
				}
				if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"token_secret expects a secret name")
				}
				e.TokenSecret = strings.TrimSpace(args[0])
				if len(args) > 1 {
					e.TokenSecretJob = strings.TrimSpace(args[1])
				}
			case "reachable":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.Reachable = strings.TrimSpace(v)
			case "note":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				e.Note = strings.TrimSpace(v)
			case "alloc_roles":
				args, err := conf.AsStrings(s, path)
				if err != nil {
					return e, err
				}
				if len(args) == 0 {
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"alloc_roles expects at least one role name")
				}
				e.AllocRoles = append(e.AllocRoles, args...)
			case "snippets":
				v, err := conf.SingleStringArg(s, path)
				if err != nil {
					return e, err
				}
				v = strings.TrimSpace(v)
				if v == "" {
					return e, conf.Err(path, s.NamePos.Line, s.NamePos.Column,
						"snippets path is empty")
				}
				e.Snippets = append(e.Snippets, v)
			default:
				return e, conf.UnknownSetting(path, s.NamePos, s.Name, known)
			}
		default:
			return e, conf.Err(path, stmt.Pos().Line, stmt.Pos().Column,
				fmt.Sprintf("connect entry %q body only allows settings", entryLabel))
		}
	}
	if e.Title == "" {
		e.Title = entryLabel
	}
	if e.Port == "" {
		return e, conf.Err(path, b.NamePos.Line, b.NamePos.Column,
			fmt.Sprintf("connect entry %q requires port(...)", entryLabel))
	}
	if err := validateConnectEndpoint(e.Endpoint); err != nil {
		return e, conf.Err(path, b.NamePos.Line, b.NamePos.Column, err.Error())
	}
	if err := validateConnectReachable(e.Reachable); err != nil {
		return e, conf.Err(path, b.NamePos.Line, b.NamePos.Column, err.Error())
	}
	return e, nil
}

func validateConnectEndpoint(mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" || mode == "each" || mode == "join" {
		return nil
	}
	if strings.HasPrefix(mode, "setting:") && strings.TrimSpace(strings.TrimPrefix(mode, "setting:")) != "" {
		return nil
	}
	return fmt.Errorf(`endpoint must be "each", "join", or setting:<name>`)
}

func validateConnectReachable(mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" || mode == "any" || mode == "workers" {
		return nil
	}
	if strings.HasPrefix(mode, "setting:") && strings.TrimSpace(strings.TrimPrefix(mode, "setting:")) != "" {
		return nil
	}
	return fmt.Errorf(`reachable must be "any", "workers", or setting:<name>`)
}

// ValidateConnect checks connect entries against the job manifest and workspace files.
func ValidateConnect(jobName string, manifest Manifest, filePaths []string) error {
	if len(manifest.Connect) == 0 {
		return nil
	}
	files := jobFileSet(filePaths)
	for id, entry := range manifest.Connect {
		if _, ok := manifest.Resources.Ports[entry.Port]; !ok {
			return fmt.Errorf("%w: job %s connect %q port %q is not in resources.ports",
				bucket.ErrInvalidManifest, jobName, id, entry.Port)
		}
		secretJob := jobName
		if entry.PasswordSecret != "" && entry.PasswordSecretJob == "" {
			if err := validateConnectSecretDeclared(manifest, secretJob, entry.PasswordSecret); err != nil {
				return fmt.Errorf("%w: job %s connect %q: %w", bucket.ErrInvalidManifest, jobName, id, err)
			}
		}
		if entry.UserSecret != "" {
			if err := validateConnectSecretDeclared(manifest, secretJob, entry.UserSecret); err != nil {
				return fmt.Errorf("%w: job %s connect %q: %w", bucket.ErrInvalidManifest, jobName, id, err)
			}
		}
		if entry.TokenSecret != "" && entry.TokenSecretJob == "" {
			if err := validateConnectSecretDeclared(manifest, secretJob, entry.TokenSecret); err != nil {
				return fmt.Errorf("%w: job %s connect %q: %w", bucket.ErrInvalidManifest, jobName, id, err)
			}
		}
		for _, rel := range entry.Snippets {
			rel = filepath.ToSlash(strings.TrimSpace(rel))
			if rel == "" {
				continue
			}
			full := path.Join(jobName, rel)
			if _, ok := files[full]; !ok {
				return fmt.Errorf("%w: job %s connect %q snippets file %q not found in job tree",
					bucket.ErrInvalidManifest, jobName, id, rel)
			}
		}
	}
	return nil
}

// ValidateConnectSecretOwners checks password_secret / token_secret entries that
// name their owning job through a job setting. settings returns the merged
// settings for a job; an unset value falls back to the job itself, as the
// connect catalog does at runtime.
func ValidateConnectSecretOwners(manifests map[string]Manifest, settings func(jobName string) (map[string]string, error)) error {
	jobs := make([]string, 0, len(manifests))
	for name := range manifests {
		jobs = append(jobs, name)
	}
	sort.Strings(jobs)
	for _, jobName := range jobs {
		manifest := manifests[jobName]
		ids := make([]string, 0, len(manifest.Connect))
		for id := range manifest.Connect {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			entry := manifest.Connect[id]
			refs := [][2]string{
				{entry.PasswordSecret, entry.PasswordSecretJob},
				{entry.TokenSecret, entry.TokenSecretJob},
			}
			for _, ref := range refs {
				secret, setting := ref[0], ref[1]
				if secret == "" || setting == "" {
					continue
				}
				values, err := settings(jobName)
				if err != nil {
					return err
				}
				owner := strings.TrimSpace(values[setting])
				if owner == "" {
					owner = jobName
				}
				ownerManifest, ok := manifests[owner]
				if !ok {
					return fmt.Errorf("%w: job %s connect %q: setting %s names job %q, which is not in the workspace",
						bucket.ErrInvalidManifest, jobName, id, setting, owner)
				}
				if err := validateConnectSecretDeclared(ownerManifest, owner, secret); err != nil {
					return fmt.Errorf("%w: job %s connect %q (owner %s): %w", bucket.ErrInvalidManifest, jobName, id, owner, err)
				}
			}
		}
	}
	return nil
}

func validateConnectSecretDeclared(manifest Manifest, jobName, secretName string) error {
	_ = jobName
	if manifest.Secrets == nil {
		return fmt.Errorf("password_secret %q: job has no secrets block", secretName)
	}
	for _, s := range manifest.Secrets {
		if s.Name == secretName {
			return nil
		}
	}
	return fmt.Errorf("password_secret %q is not declared in secrets", secretName)
}

func jobFileSet(filePaths []string) map[string]struct{} {
	out := make(map[string]struct{}, len(filePaths))
	for _, p := range filePaths {
		out[filepath.ToSlash(p)] = struct{}{}
	}
	return out
}

// AppsConfName is the workspace file listing application client certificates.
const AppsConfName = "apps.conf"

// AppRecord is one app { ... } block in apps.conf.
type AppRecord struct {
	Name  string `json:"name"`
	PKCS8 bool   `json:"pkcs8"`
}

func appsConfPath() string {
	return path.Join(bucket.WorkspaceLocation, AppsConfName)
}

// ParseAppsConf lowers apps.conf into app records.
func ParseAppsConf(filePath string, data []byte) ([]AppRecord, error) {
	f, err := conf.Parse(filePath, data)
	if err != nil {
		return nil, err
	}
	for _, b := range f.TopBlocks() {
		if b.Name != "app" {
			return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
				fmt.Sprintf(`apps.conf: expected "app { ... }" blocks, found %q`, b.Name))
		}
	}
	blocks := f.Blocks("app")
	out := make([]AppRecord, 0, len(blocks))
	names := map[string]struct{}{}
	for _, b := range blocks {
		if b.ID == "" {
			return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
				"app block requires an identifier")
		}
		if _, dup := names[b.ID]; dup {
			return nil, conf.Err(filePath, b.NamePos.Line, b.NamePos.Column,
				fmt.Sprintf("duplicate app %q", b.ID))
		}
		names[b.ID] = struct{}{}
		rec := AppRecord{Name: b.ID}
		for _, stmt := range b.Body {
			call, ok := stmt.(*conf.Call)
			if !ok {
				return nil, conf.Err(filePath, stmt.Pos().Line, stmt.Pos().Column,
					"app body only allows pkcs8(...)")
			}
			if call.Name != "pkcs8" {
				return nil, conf.UnknownSetting(filePath, call.NamePos, call.Name, []string{"pkcs8"})
			}
			v, err := conf.SingleBoolArg(call, filePath)
			if err != nil {
				return nil, err
			}
			rec.PKCS8 = v
		}
		out = append(out, rec)
	}
	return out, nil
}

// LoadAppsConf reads workspace/apps.conf when present.
func LoadAppsConf() ([]AppRecord, error) {
	p := appsConfPath()
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return ParseAppsConf(p, data)
}

// DefaultAppsConf returns the initial workspace/apps.conf content for new buckets.
func DefaultAppsConf() string {
	return ""
}

// AppsConfHash fingerprints workspace/apps.conf for build (empty when missing).
func AppsConfHash() (string, error) {
	p := appsConfPath()
	if _, err := os.Stat(p); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return utils.HashFile(p)
}
