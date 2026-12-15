// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"kive/bucket"
	"kive/conf"
	"kive/data"
	"kive/initialize"
	"kive/internal/durablefs"
	"kive/store"
)

// BucketMeta is stored in bucket.json (project/name only).
// Promotion config lives in promotion.conf and is loaded into Promotion on read.
type BucketMeta struct {
	Project   string                 `json:"project"`
	Name      string                 `json:"name"`
	Promotion *BucketPromotionConfig `json:"promotion,omitempty"`
}

const promotionConfName = "promotion.conf"
const errPromotionPushOnly = "promotion is push-only; edit promotion.conf locally and kive push"

// BucketInfo is the API representation of a bucket.
type BucketInfo struct {
	ID         string                 `json:"id"`
	Project    string                 `json:"project"`
	Name       string                 `json:"name"`
	BucketPath string                 `json:"bucket_path"`
	BucketID   string                 `json:"bucket_id"`
	Status     string                 `json:"status"`
	Generation int                    `json:"generation"`
	Promotion  *BucketPromotionConfig `json:"promotion,omitempty"`
	Features   bucket.KiveFeatures    `json:"features"`
}

type bucketStore struct {
	root           string
	durabilityHook durablefs.Hook
}

func (s bucketStore) path(id string) string {
	return filepath.Join(s.root, id)
}

func (s bucketStore) replace(path string, data []byte, mode os.FileMode) error {
	return durablefs.ReplaceWithHook(path, data, mode, s.durabilityHook)
}

func (s bucketStore) metaPath(id string) string {
	return filepath.Join(s.path(id), "bucket.json")
}

func (s bucketStore) promotionPath(id string) string {
	return filepath.Join(s.path(id), promotionConfName)
}

// newBucketPublicID allocates an anonymous bucket id. Tests replace it to force
// id exhaustion and generator failures, which crypto/rand will not produce.
var newBucketPublicID = data.NewPublicID

// bucketMetaExists reports whether bucket.json is already present. Tests
// replace it so create can observe a collision only inside createWithID.
var bucketMetaExists = func(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func validateBucketID(id string) error {
	id = strings.TrimSpace(id)
	if !data.IsPublicID(id) {
		return fmt.Errorf("bucket id must be a 6-character [0-9a-z] id")
	}
	return nil
}

// bucketIDs lists managed buckets without opening catalogs. The activity sweep
// runs after a run is already finished and only needs ids. Opening every
// kive.db from that goroutine recreates WAL files in data/ while a test
// removes its temp root ("directory not empty").
func (s bucketStore) bucketIDs() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0)
	for _, e := range entries {
		if !e.IsDir() || !data.IsPublicID(e.Name()) {
			continue
		}
		if _, err := os.Stat(s.metaPath(e.Name())); err != nil {
			continue
		}
		ids = append(ids, e.Name())
	}
	return ids, nil
}

func (s bucketStore) list(projectFilter string) ([]BucketInfo, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	out := make([]BucketInfo, 0)
	for _, e := range entries {
		if !e.IsDir() || !data.IsPublicID(e.Name()) {
			continue
		}
		info, err := s.get(e.Name())
		if err != nil {
			continue
		}
		if projectFilter != "" && info.Project != projectFilter {
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

// reinitAll runs initialize on every managed bucket under the server root.
// UUID dirs without bucket.json are skipped. Unreadable meta or init failure
// aborts with an error so serve.New can refuse to start.
func (s bucketStore) reinitAll() error {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !data.IsPublicID(e.Name()) {
			continue
		}
		id := e.Name()
		if _, err := os.Stat(s.metaPath(id)); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("reinit bucket %s: %w", id, err)
		}
		if _, err := s.readMeta(id); err != nil {
			return fmt.Errorf("reinit bucket %s: %w", id, err)
		}
		err := bucket.WithLocation(s.path(id), func() error {
			return initServerBucket(id)
		})
		if err != nil {
			return fmt.Errorf("reinit bucket %s: %w", id, err)
		}
	}
	return nil
}

func (s bucketStore) get(id string) (BucketInfo, error) {
	if err := validateBucketID(id); err != nil {
		return BucketInfo{}, err
	}
	meta, err := s.readMeta(id)
	if err != nil {
		return BucketInfo{}, err
	}
	status := "ready"
	dir := s.path(id)
	generation := 0
	if !bucket.LooksLikeBucket(dir) {
		status = "failed"
	} else {
		_ = s.withDB(id, func(tx store.Tx) error {
			seq, err := data.GetBucketGeneration(tx)
			if err != nil {
				return err
			}
			generation = seq
			return nil
		})
	}
	info := BucketInfo{
		ID:         id,
		Project:    meta.Project,
		Name:       meta.Name,
		BucketPath: id,
		BucketID:   id,
		Status:     status,
		Generation: generation,
		Promotion:  meta.Promotion,
	}
	if conf, err := bucket.GetKiveConfAt(dir); err == nil {
		obs := conf.ObserveFeature()
		info.Features = bucket.KiveFeatures{
			Promotion: conf.PromotionFeature(),
			Observe:   &obs,
		}
	}
	return info, nil
}

func (s bucketStore) readMeta(id string) (BucketMeta, error) {
	raw, err := os.ReadFile(s.metaPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return BucketMeta{}, fmt.Errorf("bucket not found")
		}
		return BucketMeta{}, err
	}
	var meta BucketMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return BucketMeta{}, err
	}
	promo, err := s.readPromotion(id)
	if err != nil {
		return BucketMeta{}, err
	}
	meta.Promotion = promo
	return meta, nil
}

func (s bucketStore) readPromotion(id string) (*BucketPromotionConfig, error) {
	raw, err := conf.ReadBytes(s.promotionPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cfg, err := ParsePromotionConf(s.promotionPath(id), raw)
	if err != nil {
		return nil, fmt.Errorf("promotion.conf: %w", err)
	}
	tz, err := bucket.TimezoneAt(s.path(id))
	if err != nil {
		return nil, err
	}
	if err := normalizePromotionConfig(&cfg, tz); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s bucketStore) writePromotion(id string, cfg *BucketPromotionConfig) error {
	if cfg == nil {
		err := os.Remove(s.promotionPath(id))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := s.validatePromotionGraph(id, cfg); err != nil {
		return err
	}
	return s.replace(s.promotionPath(id), []byte(EmitPromotionConf(*cfg)), 0o644)
}

var marshalBucketMeta = json.MarshalIndent

func (s bucketStore) writeMeta(id string, meta BucketMeta) error {
	if err := os.MkdirAll(s.path(id), 0o755); err != nil {
		return err
	}
	disk := BucketMeta{Project: meta.Project, Name: meta.Name}
	raw, err := marshalBucketMeta(disk, "", "  ")
	if err != nil {
		return err
	}
	return s.replace(s.metaPath(id), append(raw, '\n'), 0o644)
}

func (s bucketStore) create(preferredID string, meta BucketMeta) (BucketInfo, error) {
	if meta.Promotion != nil {
		return BucketInfo{}, fmt.Errorf("%s", errPromotionPushOnly)
	}
	meta.Project = strings.TrimSpace(meta.Project)
	meta.Name = strings.TrimSpace(meta.Name)
	if meta.Project == "" || meta.Name == "" {
		return BucketInfo{}, fmt.Errorf("project and name are required")
	}

	preferredID = strings.TrimSpace(preferredID)
	if preferredID != "" {
		if err := validateBucketID(preferredID); err != nil {
			return BucketInfo{}, err
		}
		return s.createWithID(preferredID, meta)
	}

	for tries := 0; tries < 64; tries++ {
		id, err := newBucketPublicID()
		if err != nil {
			return BucketInfo{}, err
		}
		if bucketMetaExists(s.metaPath(id)) {
			continue
		}
		info, err := s.createWithID(id, meta)
		if err != nil && strings.Contains(err.Error(), "already exists") {
			continue
		}
		return info, err
	}
	return BucketInfo{}, fmt.Errorf("exhausted bucket id candidates")
}

func (s bucketStore) createWithID(id string, meta BucketMeta) (BucketInfo, error) {
	dir := s.path(id)
	if _, err := os.Stat(s.metaPath(id)); err == nil {
		return BucketInfo{}, fmt.Errorf("bucket already exists")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return BucketInfo{}, err
	}
	if err := s.writeMeta(id, meta); err != nil {
		_ = os.RemoveAll(dir)
		return BucketInfo{}, err
	}
	err := bucket.WithLocation(dir, func() error {
		return initServerBucket(id)
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		return BucketInfo{}, err
	}
	return s.get(id)
}

// initServerBucket upgrades the CLI catalog, then creates server-only tables
// (deploy history and health snapshots).
func initServerBucket(id string) error {
	if err := initialize.ExecuteWithBucketID(id); err != nil {
		return err
	}
	return data.EnsureServerTablesAtLocation()
}

func (s bucketStore) update(id string, meta BucketMeta) (BucketInfo, error) {
	cur, err := s.readMeta(id)
	if err != nil {
		return BucketInfo{}, err
	}
	if meta.Promotion != nil {
		return BucketInfo{}, fmt.Errorf("%s", errPromotionPushOnly)
	}
	if p := strings.TrimSpace(meta.Project); p != "" {
		cur.Project = p
	}
	if n := strings.TrimSpace(meta.Name); n != "" {
		cur.Name = n
	}
	if err := s.writeMeta(id, cur); err != nil {
		return BucketInfo{}, err
	}
	return s.get(id)
}

func (s bucketStore) delete(id string) error {
	if err := validateBucketID(id); err != nil {
		return err
	}
	if _, err := s.readMeta(id); err != nil {
		return err
	}
	return os.RemoveAll(s.path(id))
}
