// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kive/bucket"
	"kive/collect"
	"kive/data"
	"kive/runcommand"
	"kive/store"
)

// Server is the kive server HTTP app.
type Server struct {
	opts          Options
	store         bucketStore
	runs          *runRegistry
	mux           *http.ServeMux
	handler       http.Handler
	bearerLimiter *failureRateLimiter
	session       *browserSession
	lifecycle     *bucketLifecycle
	routePolicies []routePolicy
	accessTokens  *accessTokenStore

	httpMu  sync.Mutex
	httpSrv *http.Server

	promoMu      sync.Mutex
	promoStop    chan struct{}
	promoDone    chan struct{}
	promoTicking atomic.Bool

	promoErrMu   sync.Mutex
	promoLastErr map[string]string

	hookSchedMu   sync.Mutex
	hookSchedStop chan struct{}
	hookSchedDone chan struct{}

	hookLastFireMu sync.Mutex
	hookLastFire   map[string]time.Time

	healthSchedMu   sync.Mutex
	healthSchedStop chan struct{}
	healthSchedDone chan struct{}

	healthLastFireMu sync.Mutex
	healthLastFire   map[string]time.Time

	deploySchedMu   sync.Mutex
	deploySchedStop chan struct{}
	deploySchedDone chan struct{}
	deployFireMu    sync.Mutex
	webhookCancel   context.CancelFunc

	healthHistory *healthHistoryArchive
	alertHistory  *alertHistoryArchive

	// Optional override for ClickHouse HTTP (tests).
	chHTTP *http.Client

	observeQueryLimiter *observeQueryLimiter
	prometheusLimiter   *prometheusInFlightLimiter
	promCache           *promResponseCache

	// Reused HTTP transports (connection pools) per bucket Prometheus, keyed
	// by host + TLS identity, so queries do not open a fresh TLS connection
	// each time.
	promTransportsMu sync.Mutex
	promTransports   map[string]*http.Transport

	// Reused HTTP transports per bucket ClickHouse, keyed by host + CA
	// fingerprint, for the same reason.
	chTransportsMu sync.Mutex
	chTransports   map[string]*http.Transport
}

// New creates a Server.
func New(opts Options) (*Server, error) {
	root, err := ValidateRoot(opts.Root)
	if err != nil {
		return nil, err
	}
	opts.Root = root
	if err := recoverPushArtifacts(root); err != nil {
		return nil, fmt.Errorf("recover interrupted push: %w", err)
	}
	if err := validateServerOptions(&opts); err != nil {
		return nil, err
	}
	webhookEntries, err := resolveServerWebhookEntries(opts)
	if err != nil {
		return nil, err
	}
	opts.WebhookEntries = webhookEntries
	chDSN, err := resolveClickHouseDSN(opts)
	if err != nil {
		return nil, err
	}
	opts.ClickHouseDSN = chDSN
	store := bucketStore{root: root}
	if err := store.reinitAll(); err != nil {
		return nil, err
	}
	tokens, err := loadAccessTokenStore(root)
	if err != nil {
		return nil, fmt.Errorf("load access tokens: %w", err)
	}
	s := &Server{
		opts:                opts,
		store:               store,
		bearerLimiter:       newBearerRateLimiter(),
		session:             newBrowserSession(opts),
		lifecycle:           newBucketLifecycle(),
		observeQueryLimiter: newObserveQueryLimiter(observeMaxConcurrentQueriesPerBucket),
		prometheusLimiter:   newPrometheusInFlightLimiter(observePrometheusMaxInFlightPerBucket),
		promCache:           newPromResponseCache(),
		promTransports:      make(map[string]*http.Transport),
		chTransports:        make(map[string]*http.Transport),
		accessTokens:        tokens,
	}
	s.runs = newRunRegistry(s.store, s.lifecycle, opts.MaxConcurrentOps, opts.WebhookEntries)
	webhookCtx, webhookCancel := context.WithCancel(context.Background())
	s.webhookCancel = webhookCancel
	s.runs.webhookCtx = webhookCtx
	s.runs.archive = newRunActivityArchive(s)
	s.healthHistory = newHealthHistoryArchive(s)
	s.alertHistory = newAlertHistoryArchive(s)
	s.runs.mergeClickHouseHistory()
	s.runs.afterSourceMutate = func(bucketID string) {
		// A push/rollback may flip features.observe off; drop this bucket's
		// observe caches and poll timestamp so a disabled bucket stops retaining
		// observe state.
		if !s.store.observeFeatureEnabled(bucketID) {
			s.forgetObserveMemory(bucketID)
			s.forgetHealthLastFire(bucketID)
		}
		s.tickPromotions()
	}
	s.runs.afterSuccessfulDeploy = func(bucketID string) {
		s.maybeEnsureAutoObserveConf(bucketID)
	}
	s.ensureAutoObserveAll()
	s.mux = http.NewServeMux()
	s.routes()
	s.handler = s.withSecurityHeaders(s.withAuth(s.mux))
	return s, nil
}

// ServeHTTP implements http.Handler (auth-wrapped mux).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type httpServerTimeouts struct {
	readHeader time.Duration
	read       time.Duration
	write      time.Duration
	idle       time.Duration
	maxHeader  int
}

// Defaults protect public listeners from slowloris / header abuse while allowing
// large push uploads (ReadTimeout) and run-log long-polls up to 60s (WriteTimeout).
var defaultHTTPServerTimeouts = httpServerTimeouts{
	readHeader: 10 * time.Second,
	read:       10 * time.Minute,
	write:      90 * time.Second,
	idle:       120 * time.Second,
	maxHeader:  1 << 20,
}

func (s *Server) newHTTPServer() *http.Server {
	t := defaultHTTPServerTimeouts
	return &http.Server{
		Addr:              s.opts.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: t.readHeader,
		ReadTimeout:       t.read,
		WriteTimeout:      t.write,
		IdleTimeout:       t.idle,
		MaxHeaderBytes:    t.maxHeader,
	}
}

// ListenAndServe starts the HTTP server. Call Shutdown to stop accepting and
// drain active server-worker children so none are left unreaped.
func (s *Server) ListenAndServe() error {
	return s.listenAndServeHTTP()
}

func (s *Server) listenAndServeHTTP() error {
	scheme := "http"
	if s.opts.TLSCert != "" {
		scheme = "https"
	}
	fmt.Printf("kive server root=%s addr=%s url=%s://%s/\n", s.opts.Root, s.opts.Addr, scheme, displayListenHost(s.opts.Addr))
	s.startPromotionScheduler()
	s.startHookScheduler()
	s.startHealthScheduler()
	s.startDeployScheduler()
	s.startAlertSampler()
	defer s.stopPromotionScheduler()
	defer s.stopHookScheduler()
	defer s.stopHealthScheduler()
	defer s.stopDeployScheduler()
	defer s.stopAlertSampler()
	srv := s.newHTTPServer()
	s.setHTTPServer(srv)
	defer s.setHTTPServer(nil)

	var err error
	if s.opts.TLSCert != "" {
		err = srv.ListenAndServeTLS(s.opts.TLSCert, s.opts.TLSKey)
	} else {
		err = srv.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) setHTTPServer(srv *http.Server) {
	s.httpMu.Lock()
	s.httpSrv = srv
	s.httpMu.Unlock()
}

func (s *Server) stopHTTP(ctx context.Context) error {
	s.stopPromotionScheduler()
	s.stopHookScheduler()
	s.stopHealthScheduler()
	s.stopDeployScheduler()
	s.stopAlertSampler()
	s.httpMu.Lock()
	httpSrv := s.httpSrv
	s.httpMu.Unlock()
	if httpSrv == nil {
		return nil
	}
	err := httpSrv.Shutdown(ctx)
	s.setHTTPServer(nil)
	return err
}

// Shutdown stops the HTTP listener and cancels/waits active bucket workers.
// Workers are drained in parallel with HTTP shutdown so long-poll handlers can
// finish once runs terminate. On ctx expiry, remaining workers are force-killed
// and still Wait'd so the parent leaves no zombies.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.webhookCancel != nil {
		s.webhookCancel()
	}
	s.stopPromotionScheduler()
	s.stopHookScheduler()
	s.stopHealthScheduler()
	s.stopDeployScheduler()
	s.stopAlertSampler()

	s.httpMu.Lock()
	httpSrv := s.httpSrv
	s.httpMu.Unlock()

	drainDone := make(chan error, 1)
	go func() {
		drainDone <- s.runs.shutdown(ctx)
	}()

	var httpErr error
	if httpSrv != nil {
		httpErr = httpSrv.Shutdown(ctx)
	}
	drainErr := <-drainDone
	if httpErr != nil {
		return httpErr
	}
	return drainErr
}

func displayListenHost(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	return addr
}

func (s *Server) routes() {
	s.handleRoute(routeServerState, "POST /api/auth/session", s.handleSessionLogin)
	s.handleRoute(routeServerState, "DELETE /api/auth/session", s.handleSessionLogout)
	s.handleRoute(routeReadOnly, "GET /api/auth/csrf", s.handleSessionCSRF)
	s.handleRoute(routeServerState, "POST /api/tokens", s.handleCreateAccessToken)
	s.handleRoute(routeServerState, "GET /api/tokens", s.handleListAccessTokens)
	s.handleRoute(routeServerState, "DELETE /api/tokens/{tokenId}", s.handleDeleteAccessToken)
	s.handleRoute(routeReadOnly, "GET /api/version", s.handleVersion)

	s.handleRoute(routeReadOnly, "GET /api/buckets", s.handleListBuckets)
	s.handleRoute(routeServerState, "POST /api/buckets", s.handleCreateBucket)
	s.handleRoute(routeServerState, "POST /api/buckets/{bucketId}", s.handleCreateBucketWithID)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}", s.handleGetBucket)
	s.handleRoute(routeServerState, "PUT /api/buckets/{bucketId}", s.handleUpdateBucket)
	s.handleRoute(routeServerState, "DELETE /api/buckets/{bucketId}", s.handleDeleteBucket)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/settings/kive", s.handleGetKiveSettings)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/settings/bucket", s.handleGetBucketSettings)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/settings/job_resources", s.handleListJobResources)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/settings/job_resources/{selector}", s.handleGetJobResources)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/secrets/ssh_key", s.handleSSHKeyMeta)
	s.handleRoute(routeServerState, "PUT /api/buckets/{bucketId}/secrets/ssh_key", s.handlePutSSHKey)
	s.handleRoute(routeServerState, "DELETE /api/buckets/{bucketId}/secrets/ssh_key", s.handleDeleteSSHKey)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/webhook", s.handleGetWebhook)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/workers", s.handleListWorkers)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/workers/facts", s.handleWorkerFacts)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/workers/uptime", s.handleWorkerUptime)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/workers/sysstat", s.handleWorkerSysstat)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/workers/setup", s.handleWorkerSetup)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/workers/trust", s.handleWorkerTrust)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/workers/{host}", s.handleGetWorker)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/workspace/disabled.conf", s.handleGetDisabled)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/files/{path...}", s.handleGetFile)
	s.handleRoute(routeSource, "POST /api/buckets/{bucketId}/push", s.handlePush)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/source/revisions", s.handleListSourceRevisions)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/source/revisions/markers", s.handleListPromotionMarkers)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/source/revisions/markers/{consumerId}", s.handleGetPromotionMarker)
	s.handleRoute(routeRuntimeAction, "DELETE /api/buckets/{bucketId}/source/revisions/markers/{consumerId}", s.handleDeletePromotionMarker)
	s.handleRoute(routeSource, "POST /api/buckets/{bucketId}/source/rollback", s.handleSourceRollback)

	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/build", s.handleBuild)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/deploy", s.handleDeploy)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/deploy-history", s.handleDeployHistory)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/deploy-schedule", s.handleGetDeploySchedule)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/promotion", s.handleGetPromotion)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/promote", s.handlePromote)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/health_check", s.handleHealth)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/health/status", s.handleHealthStatus)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/health/status/workers", s.handleFleetWorkerHealthStatus)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/health/status/workers/{ip}", s.handleHealthStatus)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/health/status/{job}", s.handleHealthStatus)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/run_command", s.handleRunCommand)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/run_command/scripts", s.handleListRunCommandScripts)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/hooks", s.handleHooks)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/runs", s.handleListRuns)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/runs/{runId}", s.handleGetRun)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/runs/{runId}/logs", s.handleRunLogs)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/runs/{runId}/cancel", s.handleCancelRun)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/clickhouse", s.handleObserveClickHouseStatus)
	s.handleRoute(routeReadOnly, "POST /api/buckets/{bucketId}/observe/clickhouse/query", s.handleObserveClickHouseQuery)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/alerts", s.handleObserveAlerts)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/alerts/history", s.handleObserveAlertHistory)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/alerts/analytics", s.handleObserveAlertAnalytics)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/prometheus", s.handleObservePrometheusStatus)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/prometheus/query", s.handleObservePrometheusQuery)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/prometheus/query_range", s.handleObservePrometheusQueryRange)
	s.handleRoute(routeReadOnly, "POST /api/buckets/{bucketId}/observe/prometheus/batch", s.handleObservePrometheusBatch)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/observe/prometheus/metrics", s.handleObservePrometheusMetrics)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/runbooks", s.handleListRunbooks)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/runbooks/{job}/{slug}", s.handleGetRunbook)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/dashboards", s.handleListDashboardPlugins)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/dashboards/{job}/{slug}", s.handleGetDashboardPlugin)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/connect", s.handleConnect)
	s.handleRoute(routeRuntimeAction, "GET /api/buckets/{bucketId}/connect/apps/{app}/bundle", s.handleConnectAppBundle)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/info", s.handleInfo)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/cat/{resource}", s.handleCat)

	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/templates", s.handleTemplates)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/jobs/{job}/files", s.handleListJobFiles)
	s.handleRoute(routeReadOnly, "GET /api/buckets/{bucketId}/jobs/{job}/files/{path...}", s.handleReadJobFile)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/jobs/{job}/{action}", s.handleJobAction)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/gc", s.handleGC)
	s.handleRoute(routeRuntimeAction, "POST /api/buckets/{bucketId}/init", s.handleInit)

	s.mountMCP()
	s.mountAPIDocs()

	uiFS, err := fs.Sub(uiContent, "ui")
	if err == nil {
		fileServer := http.FileServer(http.FS(uiFS))
		s.handleRoute(routeReadOnly, "GET /{path...}", func(w http.ResponseWriter, r *http.Request) {
			p := strings.TrimPrefix(r.URL.Path, "/")
			// SPA: non-file routes serve index.html (hash router lives client-side).
			// /api and /docs are registered above; keep them out of the SPA rewrite.
			if p != "" && !strings.Contains(p, ".") && !strings.HasPrefix(p, "api/") && !strings.HasPrefix(p, "docs") {
				r.URL.Path = "/"
			}
			fileServer.ServeHTTP(w, r)
		})
	}
}

func (s *Server) handleListBuckets(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.list(r.URL.Query().Get("project"))
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if p, ok := principalFromContext(r.Context()); ok && len(p.Buckets) > 0 && !p.Bootstrap {
		filtered := list[:0]
		for _, info := range list {
			if p.AllowsBucket(info.BucketID) {
				filtered = append(filtered, info)
			}
		}
		list = filtered
	}
	writeJSON(w, 200, list)
}

// createBucket allocates a bucket. Tests replace it so the anonymous-create
// conflict branch can run; create retries those collisions itself.
var createBucket = func(s bucketStore, preferredID string, meta BucketMeta) (BucketInfo, error) {
	return s.create(preferredID, meta)
}

func (s *Server) handleCreateBucket(w http.ResponseWriter, r *http.Request) {
	var meta BucketMeta
	if err := readJSON(r, &meta); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if meta.Promotion != nil {
		writeError(w, 400, errPromotionPushOnly)
		return
	}
	info, err := createBucket(s.store, "", meta)
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "already exists") {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 201, info)
}

func (s *Server) handleCreateBucketWithID(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	var meta BucketMeta
	if err := readJSON(r, &meta); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if meta.Promotion != nil {
		writeError(w, 400, errPromotionPushOnly)
		return
	}
	info, err := s.store.create(id, meta)
	if err != nil {
		status := 400
		if strings.Contains(err.Error(), "already exists") {
			status = 409
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, 201, info)
}

func (s *Server) handleGetBucket(w http.ResponseWriter, r *http.Request) {
	info, err := s.store.get(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) handleUpdateBucket(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeError(w, 400, "invalid JSON")
		return
	}
	if _, ok := fields["promotion"]; ok {
		writeError(w, 400, errPromotionPushOnly)
		return
	}
	var meta BucketMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	info, err := s.store.update(r.PathValue("bucketId"), meta)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

func (s *Server) handleDeleteBucket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	// Reserve the bucket in the run registry before touching disk so a push or
	// promotion cannot be admitted in the window between the busy check and
	// RemoveAll (those routes skip the lifecycle lock). forgetBucket consumes
	// the claim on success; release() restores it only on the failure path.
	release, err := s.runs.claimForDelete(id)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	s.deleteRunActivityBucket(id)
	s.deleteObserveHistoryBucket(id)
	if err := s.store.delete(id); err != nil {
		release()
		writeError(w, 400, err.Error())
		return
	}
	s.forgetBucket(id)
	w.WriteHeader(204)
}

// forgetBucket drops process-local maps keyed by a deleted bucket. Disk is
// already gone; this must not fail the delete response.
func (s *Server) forgetBucket(id string) {
	if s.runs != nil {
		s.runs.forgetBucket(id)
	}
	s.forgetHookLastFire(id)
	s.forgetHealthLastFire(id)
	s.clearPromotionSchedulerError(id)
	s.forgetObserveMemory(id)
	if s.lifecycle != nil {
		s.lifecycle.forget(id)
	}
}

// forgetObserveMemory drops the process-local observe caches keyed by a bucket:
// the ClickHouse/Prometheus concurrency limiters and the Prometheus response
// cache. Safe to call repeatedly; used both when a bucket is deleted and when a
// push disables features.observe so disabled buckets stop retaining observe state.
func (s *Server) forgetObserveMemory(id string) {
	if s.observeQueryLimiter != nil {
		s.observeQueryLimiter.forget(id)
	}
	if s.prometheusLimiter != nil {
		s.prometheusLimiter.forget(id)
	}
	if s.promCache != nil {
		s.promCache.forgetBucket(id)
	}
	if s.alertHistory != nil {
		s.alertHistory.forgetBucket(id)
	}
}

func (s *Server) handleGetKiveSettings(w http.ResponseWriter, r *http.Request) {
	conf, err := s.store.readKiveSettings(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, conf)
}

func (s *Server) handleGetBucketSettings(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.readBucketSettings(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) handleListJobResources(w http.ResponseWriter, r *http.Request) {
	names, err := s.store.listJobResourceFiles(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, names)
}

func (s *Server) handleGetJobResources(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.readJobResources(r.PathValue("bucketId"), r.PathValue("selector"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) handleSSHKeyMeta(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.sshKeyMeta(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, m)
}

const maxSSHKeyBytes = 256 << 10

func (s *Server) handlePutSSHKey(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSSHKeyBytes+1))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if len(body) > maxSSHKeyBytes {
		writeError(w, 400, "ssh key exceeds maximum size")
		return
	}
	if err := s.store.putSSHKey(r.PathValue("bucketId"), body); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	m, _ := s.store.sshKeyMeta(r.PathValue("bucketId"))
	writeJSON(w, 200, m)
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	if err := s.store.deleteSSHKey(r.PathValue("bucketId")); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, 404, err.Error())
		return
	}
	m, err := bucketWebhookMeta(s.store.path(id), len(s.opts.WebhookEntries) > 0)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, m)
}

func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	workers, err := s.store.catWorkers(
		r.PathValue("bucketId"),
		q.Get("q"),
		q.Get("labels"),
		q.Get("zone"),
	)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, workers)
}

func (s *Server) handleGetWorker(w http.ResponseWriter, r *http.Request) {
	worker, err := s.store.catWorkerByIP(r.PathValue("bucketId"), r.PathValue("host"))
	if err != nil {
		writeError(w, 404, err.Error())
		return
	}
	writeJSON(w, 200, worker)
}

func (s *Server) handleGetDisabled(w http.ResponseWriter, r *http.Request) {
	v, err := s.store.readDisabled(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, v)
}

func (s *Server) handleGetFile(w http.ResponseWriter, r *http.Request) {
	data, err := s.store.readRawFile(r.PathValue("bucketId"), r.PathValue("path"))
	if err != nil {
		if errors.Is(err, errFileTooLarge) {
			writeError(w, 400, errFileTooLarge.Error())
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func writeRunStartError(w http.ResponseWriter, err error) {
	status := 400
	if errors.Is(err, ErrOpInProgress) || errors.Is(err, ErrHealthInProgress) || errors.Is(err, bucket.ErrBucketBusy) || errors.Is(err, errPromoteFrozen) {
		status = 409
	} else if errors.Is(err, ErrTooManyOps) {
		status = http.StatusServiceUnavailable
	}
	writeError(w, status, err.Error())
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeleteSecretsKV bool `json:"delete_secrets_kv"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if v := r.URL.Query().Get("delete_secrets_kv"); v == "1" || strings.EqualFold(v, "true") {
		body.DeleteSecretsKV = true
	}
	run, err := s.runs.runBuild(r.Context(), r.PathValue("bucketId"), body.DeleteSecretsKV)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Jobs   string `json:"jobs"`
		Force  bool   `json:"force"`
		DryRun bool   `json:"dry_run"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	q := r.URL.Query()
	if body.Jobs == "" {
		body.Jobs = q.Get("jobs")
	}
	if q.Get("force") == "true" {
		body.Force = true
	}
	if q.Get("dry_run") == "true" {
		body.DryRun = true
	}
	run, err := s.runs.runDeploy(r.Context(), r.PathValue("bucketId"), body.Jobs, body.Force, body.DryRun)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleDeployHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := s.store.catDeployHistory(r.PathValue("bucketId"), q.Get("jobs"), limit)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) handleGetPromotion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	out, err := s.promotionView(id)
	if err != nil {
		if errors.Is(err, errPromotionFeatureDisabled) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) promotionView(id string) (map[string]any, error) {
	if !s.store.promotionFeatureEnabled(id) {
		return nil, errPromotionFeatureDisabled
	}
	meta, err := s.store.readMeta(id)
	if err != nil {
		return nil, err
	}
	state, err := loadPromotionState(s.store.path(id))
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"config": meta.Promotion,
		"state":  state,
	}
	if reason := s.pullBlockedReason(id); reason != "" {
		out["pull_blocked_reason"] = reason
	} else if pending, ok := s.promotionPending(id, meta.Promotion, state); ok {
		if pending.NextEligibleAt != "" {
			out["next_eligible_at"] = pending.NextEligibleAt
		}
		if pending.Revision != "" {
			out["next_eligible_revision"] = pending.Revision
		}
		if pending.RevisionLabel != "" {
			out["next_eligible_revision_label"] = pending.RevisionLabel
		}
	}
	return out, nil
}

type promotionPendingInfo struct {
	NextEligibleAt string
	Revision       string
	RevisionLabel  string
}

// promotionNextEligibleAt estimates when auto-promote could next start for the
// pending source revision (soak + schedule + FIFO step_delay). Returns "" when
// pull is blocked by the last-deploy gate, already eligible, or none pending.
func (s *Server) promotionNextEligibleAt(bucketID string, cfg *BucketPromotionConfig, state promotionState) string {
	pending, ok := s.promotionPending(bucketID, cfg, state)
	if !ok {
		return ""
	}
	return pending.NextEligibleAt
}

// promotionPending returns the next promote candidate (skipping soak/schedule so
// the pending revision is visible while waiting) plus when it becomes eligible.
func (s *Server) promotionPending(bucketID string, cfg *BucketPromotionConfig, state promotionState) (promotionPendingInfo, bool) {
	var out promotionPendingInfo
	if cfg == nil || strings.TrimSpace(cfg.SourceBucketID) == "" {
		return out, false
	}
	if s.pullBlockedReason(bucketID) != "" {
		return out, false
	}
	tz, _ := bucket.TimezoneAt(s.store.path(bucketID))
	_ = normalizePromotionConfig(cfg, tz)
	var entries []data.DeployHistoryEntry
	selectOpts := promotionSelectOpts{
		SkipSoak:     true,
		SkipSchedule: true,
	}
	err := s.store.withDB(cfg.SourceBucketID, func(tx store.Tx) error {
		list, listErr := data.ListPromotableDeployHistory(tx, data.DeployHistoryRetention)
		if listErr != nil {
			return listErr
		}
		entries = list
		applied := strings.TrimSpace(state.LastSourceRevision)
		if applied == "" {
			return nil
		}
		for _, e := range entries {
			if strings.TrimSpace(e.SourceRevision) == applied {
				return nil
			}
		}
		ended, seq, found, markErr := newestPromotableMark(tx, applied)
		if markErr != nil {
			return markErr
		}
		if found {
			selectOpts.HaveExternalMark = true
			selectOpts.MarkEnded = ended
			selectOpts.MarkSeq = seq
		}
		return nil
	})
	if err != nil {
		return out, false
	}
	enrichDeployHistoryLabels(s.store.path(cfg.SourceBucketID), entries)
	now := time.Now()
	entry, ok := selectPromotionCandidateOpts(entries, *cfg, state.LastSourceRevision, now, selectOpts)
	if !ok {
		return out, false
	}
	out.Revision = strings.TrimSpace(entry.SourceRevision)
	out.RevisionLabel = strings.TrimSpace(entry.SourceRevisionLabel)
	out.NextEligibleAt = computeNextEligibleAt(cfg, entry, now, true, promotionStepDelayUntil(cfg, state, false))
	return out, out.Revision != ""
}

func (s *Server) handlePromote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Force bool `json:"force"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if r.URL.Query().Get("force") == "true" {
		body.Force = true
	}
	run, err := s.startPromotion(r.Context(), r.PathValue("bucketId"), body.Force)
	if err != nil {
		if errors.Is(err, errPromotionFeatureDisabled) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if errors.Is(err, errNoPromotionCandidate) {
			writeError(w, 400, err.Error())
			return
		}
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !s.requireObserveFeature(w, r.PathValue("bucketId")) {
		return
	}
	var body struct {
		Wait    bool   `json:"wait"`
		Jobs    string `json:"jobs"`
		Verbose bool   `json:"verbose"`
		Kind    string `json:"kind"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Server samples are one-shot; wait retries stay on CLI / deploy gates.
	_ = body.Wait
	run, err := s.runs.runHealth(r.Context(), r.PathValue("bucketId"), false, body.Jobs, body.Verbose, body.Kind, false)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID})
}

func (s *Server) handleRunCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command       string `json:"command"`
		Script        string `json:"script"`
		Workers       string `json:"workers"`
		Labels        string `json:"labels"`
		Concurrency   int    `json:"concurrency"`
		HealthCheck   bool   `json:"health_check"`
		IgnoreFailure bool   `json:"ignore_failure"`
		Rolling       bool   `json:"rolling"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	command := strings.TrimSpace(body.Command)
	script := strings.TrimSpace(body.Script)
	if command != "" && script != "" {
		writeError(w, http.StatusBadRequest, "specify either command or script, not both")
		return
	}
	if command == "" && script == "" {
		writeError(w, http.StatusBadRequest, "command or script is required")
		return
	}
	if body.Rolling && (body.HealthCheck || body.IgnoreFailure) {
		writeError(w, http.StatusBadRequest, "rolling cannot be combined with health_check or ignore_failure")
		return
	}
	var concurrency int
	var err error
	if body.Rolling && body.Concurrency == 0 {
		concurrency = 0
	} else {
		concurrency, err = normalizeAPIConcurrency(body.Concurrency)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	run, err := s.runs.runRunCommand(r.Context(), r.PathValue("bucketId"), runCommandOpts{
		Command:       command,
		Script:        script,
		Workers:       strings.TrimSpace(body.Workers),
		Labels:        strings.TrimSpace(body.Labels),
		Concurrency:   concurrency,
		HealthCheck:   body.HealthCheck,
		IgnoreFailure: body.IgnoreFailure,
		Rolling:       body.Rolling,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleListRunCommandScripts(w http.ResponseWriter, r *http.Request) {
	names, err := s.listRunCommandScripts(r.PathValue("bucketId"))
	if err != nil {
		status := http.StatusInternalServerError
		if _, getErr := s.store.get(r.PathValue("bucketId")); getErr != nil {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, names)
}

func (s *Server) listRunCommandScripts(bucketID string) ([]string, error) {
	if _, err := s.store.get(bucketID); err != nil {
		return nil, err
	}
	var names []string
	err := bucket.WithLocation(s.store.path(bucketID), func() error {
		var listErr error
		names, listErr = runcommand.ListScripts()
		return listErr
	})
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// resolveHooksVerbose defaults omitted verbose to true so less-verbose is intentional.
func resolveHooksVerbose(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func (s *Server) handleHooks(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Hook    string   `json:"hook"`
		Job     string   `json:"job"`
		Verbose *bool    `json:"verbose"`
		Args    []string `json:"args"`
	}
	if err := readJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runHooks(r.Context(), r.PathValue("bucketId"), hooksOpts{
		Hook:       strings.TrimSpace(body.Hook),
		Job:        strings.TrimSpace(body.Job),
		Verbose:    resolveHooksVerbose(body.Verbose),
		ScriptArgs: body.Args,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleWorkerFacts(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workers       string `json:"workers"`
		Labels        string `json:"labels"`
		Concurrency   int    `json:"concurrency"`
		IgnoreFailure bool   `json:"ignore_failure"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	concurrency, err := normalizeAPIConcurrency(body.Concurrency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runWorkerFacts(r.Context(), r.PathValue("bucketId"), collect.Options{
		WorkerCSV:     body.Workers,
		LabelCSV:      body.Labels,
		Concurrency:   concurrency,
		IgnoreFailure: body.IgnoreFailure,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID})
}

func (s *Server) handleWorkerUptime(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workers       string `json:"workers"`
		Labels        string `json:"labels"`
		Concurrency   int    `json:"concurrency"`
		IgnoreFailure bool   `json:"ignore_failure"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	concurrency, err := normalizeAPIConcurrency(body.Concurrency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runWorkerUptime(r.Context(), r.PathValue("bucketId"), collect.Options{
		WorkerCSV:     body.Workers,
		LabelCSV:      body.Labels,
		Concurrency:   concurrency,
		IgnoreFailure: body.IgnoreFailure,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID})
}

func (s *Server) handleWorkerSysstat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workers       string `json:"workers"`
		Labels        string `json:"labels"`
		Concurrency   int    `json:"concurrency"`
		IgnoreFailure bool   `json:"ignore_failure"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	concurrency, err := normalizeAPIConcurrency(body.Concurrency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runWorkerSysstat(r.Context(), r.PathValue("bucketId"), collect.Options{
		WorkerCSV:     body.Workers,
		LabelCSV:      body.Labels,
		Concurrency:   concurrency,
		IgnoreFailure: body.IgnoreFailure,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID})
}

func (s *Server) handleWorkerSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workers       string `json:"workers"`
		Labels        string `json:"labels"`
		Concurrency   int    `json:"concurrency"`
		IgnoreFailure bool   `json:"ignore_failure"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	concurrency, err := normalizeAPIConcurrency(body.Concurrency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runWorkerSetup(r.Context(), r.PathValue("bucketId"), collect.Options{
		WorkerCSV:     body.Workers,
		LabelCSV:      body.Labels,
		Concurrency:   concurrency,
		IgnoreFailure: body.IgnoreFailure,
	})
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID})
}

func (s *Server) handleWorkerTrust(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Workers     string `json:"workers"`
		Labels      string `json:"labels"`
		Concurrency int    `json:"concurrency"`
		Force       bool   `json:"force"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	concurrency, err := normalizeAPIConcurrency(body.Concurrency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	run, err := s.runs.runWorkerTrust(r.Context(), r.PathValue("bucketId"), collect.Options{
		WorkerCSV:   body.Workers,
		LabelCSV:    body.Labels,
		Concurrency: concurrency,
	}, body.Force)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")

	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 500 {
				n = 500
			}
			limit = n
		}
	}

	waitSec := 0
	if t := r.URL.Query().Get("wait"); t != "" {
		if v, err := strconv.Atoi(t); err == nil && v > 0 {
			if v > 60 {
				v = 60
			}
			waitSec = v
		}
	}

	inm := r.Header.Get("If-None-Match")
	deadline := time.Now().Add(time.Duration(waitSec) * time.Second)
	for {
		out, etag, ver := s.runs.listWithETag(bucketID, limit)
		if etag == "" || etag != inm {
			if etag != "" {
				w.Header().Set("ETag", etag)
			}
			writeJSON(w, 200, out)
			return
		}
		remaining := time.Until(deadline)
		if waitSec <= 0 || remaining <= 0 {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if !s.runs.waitForRunChange(r.Context(), ver, remaining) {
			w.Header().Set("ETag", etag)
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
}

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runs.get(r.PathValue("runId"))
	if !ok || run.BucketID != r.PathValue("bucketId") {
		writeError(w, 404, "run not found")
		return
	}
	writeJSON(w, 200, run.snapshot())
}

func (s *Server) handleRunLogs(w http.ResponseWriter, r *http.Request) {
	run, ok := s.runs.get(r.PathValue("runId"))
	if !ok || run.BucketID != r.PathValue("bucketId") {
		writeError(w, 404, "run not found")
		return
	}
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	timeoutSec := 25
	if t := r.URL.Query().Get("timeout"); t != "" {
		if v, err := strconv.Atoi(t); err == nil && v > 0 && v <= 60 {
			timeoutSec = v
		}
	}
	cursor, lines, eof := s.runs.readLogs(run, after, time.Duration(timeoutSec)*time.Second)
	writeJSON(w, 200, map[string]any{
		"cursor": cursor,
		"lines":  lines,
		"eof":    eof,
	})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("runId")
	bucketID := r.PathValue("bucketId")
	run, ok := s.runs.get(runID)
	if !ok || run.BucketID != bucketID {
		writeError(w, 404, "run not found")
		return
	}
	if err := s.runs.cancel(runID); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]string{"ok": "true"})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	info, err := s.store.infoJSON(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, info)
}

// normalizeCatData replaces a nil catalog payload. The cat helpers return
// empty slices, so tests call the default with nil.
var normalizeCatData = func(data any) any {
	if data == nil {
		data = []any{}
	}
	return data
}

// normalizeTemplateItems replaces a nil template list. listTemplates returns
// an empty slice, so tests call the default with nil.
var normalizeTemplateItems = func(items []templateInfo) []templateInfo {
	if items == nil {
		items = []templateInfo{}
	}
	return items
}

func (s *Server) handleCat(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	q := r.URL.Query()
	var (
		data any
		err  error
	)
	switch r.PathValue("resource") {
	case "workers":
		data, err = s.store.catWorkers(id, q.Get("q"), q.Get("labels"), q.Get("zone"))
	case "jobs":
		data, err = s.store.catJobs(id, q.Get("q"))
	case "allocations":
		data, err = s.store.catAllocations(id, q.Get("jobs"), q.Get("workers"), q.Get("q"),
			q.Get("active") == "true", q.Get("disabled") == "true", q.Get("removed") == "true")
	case "deployments":
		data, err = s.store.catDeployments(id, q.Get("jobs"), q.Get("workers"), q.Get("q"),
			q.Get("active") == "true")
	case "deploy-history":
		limit := 50
		if v := strings.TrimSpace(q.Get("limit")); v != "" {
			if n, convErr := strconv.Atoi(v); convErr == nil && n > 0 {
				limit = n
			}
		}
		data, err = s.store.catDeployHistory(id, q.Get("jobs"), limit)
	case "hooks":
		data, err = s.store.catHooks(id)
	case "ports":
		data, err = s.store.catPorts(id, q.Get("listeners") == "true")
	case "kv":
		if ns, key := q.Get("namespace"), q.Get("key"); ns != "" && key != "" {
			data, err = s.store.catKVGet(id, ns, key, q.Get("reveal") == "true")
		} else {
			data, err = s.store.catKV(id)
		}
	case "certs":
		data, err = s.store.catCerts(id)
	case "prometheus":
		data, err = s.store.catPrometheus(id)
	default:
		writeError(w, 404, "unknown cat resource")
		return
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	data = normalizeCatData(data)
	writeJSON(w, 200, data)
}

func (s *Server) handleTemplates(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.listTemplates(r.PathValue("bucketId"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	items = normalizeTemplateItems(items)
	writeJSON(w, 200, items)
}

func (s *Server) handleListJobFiles(w http.ResponseWriter, r *http.Request) {
	files, err := s.store.listJobFiles(r.PathValue("bucketId"), r.PathValue("job"), r.URL.Query().Get("prefix"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, files)
}

func (s *Server) handleReadJobFile(w http.ResponseWriter, r *http.Request) {
	file, err := s.store.readJobFile(r.PathValue("bucketId"), r.PathValue("job"), r.PathValue("path"))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, file)
}

func (s *Server) handleJobAction(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	job := r.PathValue("job")
	id := r.PathValue("bucketId")
	switch action {
	case "start", "stop", "restart", "status":
	default:
		writeError(w, 404, "unknown action")
		return
	}
	var body struct {
		Forget      bool   `json:"forget"`
		Allocations string `json:"allocations"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if v := r.URL.Query().Get("forget"); v == "1" || strings.EqualFold(v, "true") {
		body.Forget = true
	}
	if v := r.URL.Query().Get("allocations"); v != "" && body.Allocations == "" {
		body.Allocations = v
	}
	if body.Forget && action != "stop" {
		writeError(w, 400, "forget is only valid with stop")
		return
	}
	run, err := s.runs.runJobAction(r.Context(), id, job, action, body.Forget, body.Allocations)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "action": action, "job": job})
}

func (s *Server) handleGC(w http.ResponseWriter, r *http.Request) {
	bucketID := r.PathValue("bucketId")
	var body struct {
		RetainDays *int `json:"retain_days"`
		Force      bool `json:"force"`
	}
	if err := readOptionalJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	retainDays := body.RetainDays
	if v := r.URL.Query().Get("retain_days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			retainDays = &n
		}
	}
	force := body.Force
	if r.URL.Query().Get("force") == "true" {
		force = true
	}
	days, peerPins, err := s.prepareGC(bucketID, retainDays)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	run, err := s.runs.runGC(r.Context(), bucketID, days, peerPins, force)
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}

func (s *Server) prepareGC(bucketID string, retainDays *int) (int, []string, error) {
	days := bucket.DefaultKVRetainDays
	if configured, err := bucket.KVRetainDaysFromConfigAt(s.store.path(bucketID)); err == nil {
		days = configured
	}
	if retainDays != nil {
		days = *retainDays
	}
	peerPins, err := collectSourceRevisionPinsForBucket(s.store, bucketID)
	if err != nil {
		return 0, nil, err
	}
	return days, peerPins, nil
}

func (s *Server) handleInit(w http.ResponseWriter, r *http.Request) {
	run, err := s.runs.runInit(r.Context(), r.PathValue("bucketId"))
	if err != nil {
		writeRunStartError(w, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run_id": run.ID, "status": string(runRunning)})
}
