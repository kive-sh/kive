// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"sort"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
)

const (
	autoObservePrometheusJob     = data.PrometheusServerJobName
	autoObserveKiveClickHouseJob = "kive_clickhouse"
	autoObservePromAdminUserKey   = "admin_username"
	autoObservePromAdminPassKey   = "admin_password"
	autoObservePromObserveUserKey = "observe_username"
	autoObservePromObservePassKey = "observe_password"
	autoObserveClickHousePassKey = "clickhouse_password"
	autoObserveClickHouseUser    = "default"
	autoObserveKiveCHPortKey     = "kive_clickhouse_port_https"
)

type autoObserveClickHouseJob struct {
	jobName  string
	portName string
}

// autoObserveClickHouseJobs lists ClickHouse store jobs. kive_node_agent pushes
// logs directly to this store.
var autoObserveClickHouseJobs = []autoObserveClickHouseJob{
	{jobName: autoObserveKiveClickHouseJob, portName: autoObserveKiveCHPortKey},
}

// ensureAutoObserveAll best-effort writes observe.conf for managed buckets that
// lack one but have both kive_prometheus and kive_clickhouse deployed with
// resolvable observe URLs.
func (s *Server) ensureAutoObserveAll() {
	entries, err := os.ReadDir(s.store.root)
	if err != nil {
		log.Printf("auto observe.conf: list buckets: %v", err)
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !data.IsPublicID(e.Name()) {
			continue
		}
		id := e.Name()
		if _, err := os.Stat(s.store.metaPath(id)); err != nil {
			continue
		}
		if err := s.store.ensureAutoObserveConf(id); err != nil {
			log.Printf("auto observe.conf for bucket %s: %v", id, err)
		}
	}
}

// ensureAutoObserveConf writes observe.conf when missing and both
// kive_prometheus and kive_clickhouse have a deployed active allocation
// (applied hash set, health-failed excluded) with a resolvable URL and DSN.
// One deployed job is not enough. When the file exists without a
// clickhouse block, merges a resolved ClickHouse DSN into the existing settings.
// An existing DSN/URL that targets the bucket-managed endpoint (same scheme and
// host:port) gets its credentials refreshed: job secrets are regenerated when
// kive.db is recreated, and a stale password fails every query. An explicit
// empty clickhouse.dsn (disable) and DSNs for other endpoints are left alone.
func (s bucketStore) ensureAutoObserveConf(bucketID string) error {
	if !s.observeFeatureEnabled(bucketID) {
		return nil
	}
	bucketDir := s.path(bucketID)
	existing, err := loadBucketObserveConf(bucketDir)
	if err != nil {
		return err
	}
	if existing.FilePresent && existing.HasClickHouseDSN && strings.TrimSpace(existing.ClickHouseDSN) == "" {
		return nil
	}

	var built bucketObserveConf
	var ok bool
	err = bucket.WithLocation(bucketDir, func() error {
		return s.withDB(bucketID, func(tx store.Tx) error {
			var buildErr error
			built, ok, buildErr = buildAutoObserveConf(tx)
			return buildErr
		})
	})
	if err != nil {
		return err
	}

	if existing.FilePresent {
		merged := existing
		changed := false
		if built.HasClickHouseDSN && built.ClickHouseDSN != existing.ClickHouseDSN &&
			(!existing.HasClickHouseDSN || sameURLEndpoint(existing.ClickHouseDSN, built.ClickHouseDSN)) {
			merged.HasClickHouseDSN = true
			merged.ClickHouseDSN = built.ClickHouseDSN
			changed = true
		}
		if built.HasPrometheusURL && existing.HasPrometheusURL && built.PrometheusURL != existing.PrometheusURL &&
			sameURLEndpoint(existing.PrometheusURL, built.PrometheusURL) {
			merged.PrometheusURL = built.PrometheusURL
			changed = true
		}
		if !changed {
			return nil
		}
		built = merged
	} else if !ok {
		return nil
	}

	if err := writeBucketObserve(bucketDir, built); err != nil {
		return err
	}
	log.Printf("auto observe.conf: wrote %s for bucket %s", observeConfName, bucketID)
	return nil
}

// maybeEnsureAutoObserveConf best-effort writes observe.conf when missing.
// Errors are logged and never returned to the caller.
func (s *Server) maybeEnsureAutoObserveConf(bucketID string) {
	if s == nil || bucketID == "" {
		return
	}
	if err := s.store.ensureAutoObserveConf(bucketID); err != nil {
		log.Printf("auto observe.conf for bucket %s: %v", bucketID, err)
	}
}

func buildAutoObserveConf(tx store.Tx) (bucketObserveConf, bool, error) {
	store, err := kv.LoadFromTransaction(tx)
	if err != nil {
		return bucketObserveConf{}, false, err
	}
	promDeployed, err := jobDeployedActiveFn(tx, autoObservePrometheusJob)
	if err != nil {
		return bucketObserveConf{}, false, err
	}
	chDeployed, err := jobDeployedActiveFn(tx, autoObserveKiveClickHouseJob)
	if err != nil {
		return bucketObserveConf{}, false, err
	}
	if !promDeployed || !chDeployed {
		return bucketObserveConf{}, false, nil
	}

	promURL, ok, err := buildAutoPrometheusURLFn(tx, store)
	if err != nil {
		return bucketObserveConf{}, false, err
	}
	if !ok {
		log.Printf("auto observe.conf: %s deployed but URL/creds unresolved", autoObservePrometheusJob)
		return bucketObserveConf{}, false, nil
	}
	chDSN, chOK, err := buildAutoClickHouseDSNFn(tx, store)
	if err != nil {
		return bucketObserveConf{}, false, err
	}
	if !chOK {
		return bucketObserveConf{}, false, nil
	}
	return bucketObserveConf{
		HasPrometheusURL: true,
		PrometheusURL:    promURL,
		HasClickHouseDSN: true,
		ClickHouseDSN:    chDSN,
	}, true, nil
}

// jobDeployedActiveFn reports a deployed observe job. Tests replace it because
// both jobs share one query, so the second call cannot fail on its own.
var jobDeployedActiveFn = jobDeployedActive

// deployedObserveWorkersFn lists workers for an observe job.
var deployedObserveWorkersFn = deployedObserveWorkers

// buildAutoPrometheusURLFn resolves the managed Prometheus URL.
var buildAutoPrometheusURLFn = buildAutoPrometheusURL

// buildAutoClickHouseDSNFn resolves the managed ClickHouse DSN.
var buildAutoClickHouseDSNFn = buildAutoClickHouseDSN

// optionalSecretFn reads one job secret. A missing key is not an error, so
// tests replace it to cover the read-error return.
var optionalSecretFn = optionalSecret

// resolveNamedJobHTTPBaseURLFn resolves a job's HTTP base URL.
var resolveNamedJobHTTPBaseURLFn = resolveNamedJobHTTPBaseURL

func jobDeployedActive(tx store.Tx, jobName string) (bool, error) {
	workers, err := deployedObserveWorkersFn(tx, jobName)
	if err != nil {
		return false, err
	}
	return len(workers) > 0, nil
}

func deployedObserveWorkers(tx store.Tx, jobName string) ([]string, error) {
	workers, err := data.GetDeployedActiveAllocations(tx, jobName)
	if err != nil || len(workers) == 0 {
		return nil, err
	}
	sort.Strings(workers)
	return workers, nil
}

func autoObservePrometheusCredentials(store *kv.Store, ns string) (username, password string, ok bool, err error) {
	observeUser, err := optionalSecretFn(store, ns, autoObservePromObserveUserKey)
	if err != nil {
		return "", "", false, err
	}
	observePass, err := optionalSecretFn(store, ns, autoObservePromObservePassKey)
	if err != nil {
		return "", "", false, err
	}
	if observeUser != "" && observePass != "" {
		return observeUser, observePass, true, nil
	}
	if observeUser != "" || observePass != "" {
		return "", "", false, nil
	}
	username, err = optionalSecretFn(store, ns, autoObservePromAdminUserKey)
	if err != nil {
		return "", "", false, err
	}
	password, err = optionalSecretFn(store, ns, autoObservePromAdminPassKey)
	if err != nil {
		return "", "", false, err
	}
	if (username == "") != (password == "") {
		return "", "", false, nil
	}
	return username, password, true, nil
}

func buildAutoPrometheusURL(tx store.Tx, store *kv.Store) (string, bool, error) {
	base, err := resolveNamedJobHTTPBaseURLFn(tx, autoObservePrometheusJob)
	if err != nil || base == "" {
		return "", false, err
	}
	ns := kv.SecretJobNamespace(autoObservePrometheusJob)
	username, password, ok, err := autoObservePrometheusCredentials(store, ns)
	if err != nil {
		return "", false, err
	}
	if !ok {
		// Partial auth matches cert remote-write: do not guess.
		return "", false, nil
	}
	if username != "" {
		withAuth, err := urlWithUserPassword(base, username, password)
		if err != nil {
			return "", false, err
		}
		base = withAuth
	}
	if err := validatePrometheusURL(base); err != nil {
		return "", false, err
	}
	return base, true, nil
}

func buildAutoClickHouseDSN(tx store.Tx, store *kv.Store) (string, bool, error) {
	for _, cand := range autoObserveClickHouseJobs {
		dsn, ok, err := buildAutoClickHouseDSNForJob(tx, store, cand.jobName, cand.portName)
		if err != nil {
			return "", false, err
		}
		if ok {
			return dsn, true, nil
		}
		log.Printf("auto observe.conf: %s deployed but clickhouse DSN unresolved (need %s + %s)",
			cand.jobName, cand.portName, autoObserveClickHousePassKey)
	}
	return "", false, nil
}

// validateAutoClickHouseDSN checks a built DSN. The builder always emits
// https://host:port, which passes validation, so tests replace this.
var validateAutoClickHouseDSN = validateClickHouseDSN

func buildAutoClickHouseDSNForJob(tx store.Tx, store *kv.Store, jobName, portName string) (string, bool, error) {
	workers, err := deployedObserveWorkersFn(tx, jobName)
	if err != nil || len(workers) == 0 {
		return "", false, err
	}
	port, ok, err := resolveJobPortByName(tx, jobName, portName)
	if err != nil || !ok {
		return "", false, err
	}
	password, err := optionalSecretFn(store, kv.SecretJobNamespace(jobName), autoObserveClickHousePassKey)
	if err != nil || password == "" {
		return "", false, err
	}
	dsn, err := urlWithUserPassword(
		fmt.Sprintf("https://%s:%d", workers[0], port),
		autoObserveClickHouseUser,
		password,
	)
	if err != nil {
		return "", false, err
	}
	if err := validateAutoClickHouseDSN(dsn); err != nil {
		return "", false, err
	}
	return dsn, true, nil
}

// allocationPrometheusURL is the Prometheus base URL when observe.conf has none.
// A deployed kive_prometheus includes its admin credentials. Any other server
// job falls back to the console URL. The caller must hold the bucket location
// so the live allocation plan and prometheus.yml are visible.
func allocationPrometheusURL(tx store.Tx) (string, error) {
	store, err := kv.LoadFromTransaction(tx)
	if err != nil {
		return "", err
	}
	authed, ok, err := buildAutoPrometheusURLFn(tx, store)
	if err != nil {
		return "", err
	}
	if ok && authed != "" {
		return authed, nil
	}
	return prometheusConsoleURL(tx)
}

func resolveNamedJobHTTPBaseURL(tx store.Tx, jobName string) (string, error) {
	workers, err := deployedObserveWorkersFn(tx, jobName)
	if err != nil || len(workers) == 0 {
		return "", err
	}
	scheme, port, ok, err := resolvePrometheusHTTPPort(tx, jobName)
	if err != nil || !ok {
		return "", err
	}
	return fmt.Sprintf("%s://%s:%d", scheme, workers[0], port), nil
}

func resolveJobPortByName(tx store.Tx, jobName, portName string) (port int, ok bool, err error) {
	jobID, err := data.LookupPublicID(tx, data.PublicIDKindJob, jobName)
	if err != nil {
		return 0, false, err
	}
	if jobID == "" {
		return 0, false, nil
	}
	return tx.GetPort(jobID, portName)
}

func optionalSecret(store *kv.Store, namespace, key string) (string, error) {
	v, err := store.GetSecret(namespace, key, 0)
	if errors.Is(err, kv.ErrNotFound) {
		return "", nil
	}
	return v, err
}

func sameURLEndpoint(a, b string) bool {
	ua, err := url.Parse(strings.TrimSpace(a))
	if err != nil {
		return false
	}
	ub, err := url.Parse(strings.TrimSpace(b))
	if err != nil {
		return false
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

func urlWithUserPassword(raw, username, password string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	u.User = url.UserPassword(username, password)
	return u.String(), nil
}
