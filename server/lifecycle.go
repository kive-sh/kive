// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"net/http"
	"strings"
	"sync"
)

type bucketLifecycle struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

func newBucketLifecycle() *bucketLifecycle {
	return &bucketLifecycle{locks: make(map[string]*sync.Mutex)}
}

func (l *bucketLifecycle) lockFor(id string) *sync.Mutex {
	l.mu.Lock()
	defer l.mu.Unlock()
	lock := l.locks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		l.locks[id] = lock
	}
	return lock
}

// forget drops the per-bucket lock so a deleted bucket's entry does not linger
// in the map. Note handleDeleteBucket (a routeServerState handler) calls this
// via forgetBucket while withRouteLifecycle still holds this bucket's lock and
// has only deferred its Unlock. That is safe because store.delete's RemoveAll
// has already completed and delete is the terminal operation for the id: a
// concurrent request that races in and recreates the lock operates on a bucket
// that no longer exists on disk, so the lock's mutual exclusion no longer needs
// to hold. Do not add post-forget work under the same lock expecting exclusion.
func (l *bucketLifecycle) forget(id string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.locks, id)
	l.mu.Unlock()
}

func bucketIDFromAPIPath(requestPath string) (string, bool) {
	const prefix = "/api/buckets/"
	if !strings.HasPrefix(requestPath, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(requestPath, prefix)
	id, _, _ := strings.Cut(rest, "/")
	return id, id != ""
}

// lifecycleBucketBusy is the busy recheck. Tests flip it between the two
// calls; a real admission cannot land between them without winning a race.
var lifecycleBucketBusy = func(s *Server, id string) bool {
	return s.runs.busy(id)
}

func (s *Server) withRouteLifecycle(class routeClass, pattern string, next http.HandlerFunc) http.HandlerFunc {
	requiresBucketID := strings.Contains(pattern, "{bucketId}")
	return func(w http.ResponseWriter, r *http.Request) {
		if p, ok := principalFromContext(r.Context()); ok {
			bucketID := r.PathValue("bucketId")
			if bucketID == "" {
				bucketID = bucketIDFromRequest(r)
			}
			if !authorizePrincipal(p, class, bucketID) {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
		}
		if requiresBucketID {
			if err := validateBucketID(r.PathValue("bucketId")); err != nil {
				writeError(w, http.StatusNotFound, "bucket not found")
				return
			}
		}
		id, ok := bucketIDFromAPIPath(r.URL.Path)
		if !ok || class == routeSource || class == routeRuntimeAction || class == routeReadOnly {
			next(w, r)
			return
		}
		lock := s.lifecycle.lockFor(id)
		// Exclusive runs hold this mutex from before Launch until the worker
		// exits. Reject a busy bucket before waiting so the request returns
		// 409 instead of stalling for the whole operation.
		if class == routeServerState && lifecycleBucketBusy(s, id) {
			writeError(w, http.StatusConflict, ErrOpInProgress.Error())
			return
		}
		lock.Lock()
		// A delete handler may forget this lock while we still hold it; see
		// bucketLifecycle.forget for why that is safe.
		defer lock.Unlock()
		// Recheck under the lock. A run may have been admitted after the first
		// check; it cannot Launch until it takes this same mutex.
		if class == routeServerState && lifecycleBucketBusy(s, id) {
			writeError(w, http.StatusConflict, ErrOpInProgress.Error())
			return
		}
		next(w, r)
	}
}
