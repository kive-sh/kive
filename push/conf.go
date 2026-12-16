// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package push

import (
	"fmt"
	"os"
	"strings"

	"kive/bucket"
	"kive/conf"
	"kive/data"
)

// Config is the local push target from push.conf.
type Config struct {
	ServerURL string
	BucketID  string
}

// LoadConfig reads the target server URL and bucket id from push.conf at the bucket root.
func LoadConfig() (Config, error) {
	path := bucket.PushConfPath()
	raw, err := conf.ReadBytes(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Config{}, fmt.Errorf("push: missing %s (set push { server(\"…\"); bucket_id(\"…\"); })", path)
		}
		return Config{}, fmt.Errorf("push: read %s: %w", path, err)
	}
	f, err := conf.Parse(path, raw)
	if err != nil {
		return Config{}, fmt.Errorf("push: parse %s: %w", path, err)
	}
	blocks := f.Blocks("push")
	if len(f.Stmts) != 1 || len(blocks) != 1 {
		return Config{}, fmt.Errorf("push: %s must contain exactly one push { ... } block", path)
	}
	var serverPtr, idPtr *string
	for _, body := range blocks[0].Body {
		c, ok := body.(*conf.Call)
		if !ok {
			return Config{}, fmt.Errorf("push: %s push body only allows calls", path)
		}
		switch c.Name {
		case "server":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return Config{}, err
			}
			serverPtr = &s
		case "bucket_id":
			s, err := conf.SingleStringArg(c, path)
			if err != nil {
				return Config{}, err
			}
			idPtr = &s
		default:
			return Config{}, conf.UnknownSetting(path, c.NamePos, c.Name, []string{"server", "bucket_id"})
		}
	}
	if serverPtr == nil {
		return Config{}, fmt.Errorf("push: %s missing server(\"…\")", path)
	}
	if idPtr == nil {
		return Config{}, fmt.Errorf("push: %s missing bucket_id(\"…\")", path)
	}
	server := strings.TrimSpace(*serverPtr)
	if server == "" {
		return Config{}, fmt.Errorf("push: %s server is empty", path)
	}
	if _, err := normalizeServerURL(server); err != nil {
		return Config{}, fmt.Errorf("%v (in %s)", err, path)
	}
	id := strings.TrimSpace(*idPtr)
	if id == "" {
		return Config{}, fmt.Errorf("push: %s bucket_id is empty", path)
	}
	if !data.IsPublicID(id) {
		return Config{}, fmt.Errorf("push: %s bucket_id must be a 6-character [0-9a-z] id", path)
	}
	return Config{ServerURL: server, BucketID: id}, nil
}

// EmitPushConf serializes a push target as push.conf.
func EmitPushConf(cfg Config) string {
	b := &conf.Block{Name: "push"}
	b.Body = append(b.Body, conf.CallStmt("server", strings.TrimSpace(cfg.ServerURL)))
	b.Body = append(b.Body, conf.CallStmt("bucket_id", strings.TrimSpace(cfg.BucketID)))
	return conf.Emit(&conf.File{Stmts: []conf.Stmt{b}}, conf.EmitOptions{})
}

// WriteConfig writes push.conf at the bucket root.
func WriteConfig(cfg Config) error {
	if _, err := normalizeServerURL(strings.TrimSpace(cfg.ServerURL)); err != nil {
		return err
	}
	id := strings.TrimSpace(cfg.BucketID)
	if id == "" {
		return fmt.Errorf("push: bucket_id is empty")
	}
	if !data.IsPublicID(id) {
		return fmt.Errorf("push: bucket_id must be a 6-character [0-9a-z] id")
	}
	return os.WriteFile(bucket.PushConfPath(), []byte(EmitPushConf(Config{
		ServerURL: strings.TrimSpace(cfg.ServerURL),
		BucketID:  id,
	})), 0o644)
}

// PreferredBucketID returns the bucket id from push.conf when that file exists.
// Missing push.conf returns ("", nil). A present but invalid file returns an error
// (both server and bucket_id are required).
func PreferredBucketID() (string, error) {
	cfg, ok, err := LoadConfigOptional()
	if err != nil || !ok {
		return "", err
	}
	return cfg.BucketID, nil
}

// LoadConfigOptional reads push.conf when present. Missing file returns ok=false.
func LoadConfigOptional() (cfg Config, ok bool, err error) {
	path := bucket.PushConfPath()
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return Config{}, false, nil
	} else if err != nil {
		return Config{}, false, err
	}
	cfg, err = LoadConfig()
	if err != nil {
		return Config{}, true, err
	}
	return cfg, true, nil
}
