// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/connect"
	"kive/store"
)

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	catalog, err := s.store.connectCatalog(id, r.URL.Query().Get("jobs"), r.URL.Query().Get("app"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

func (s *Server) handleConnectAppBundle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("bucketId")
	if _, err := s.store.get(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	app := r.PathValue("app")
	data, err := s.store.appCertBundle(id, app)
	if err != nil {
		if errors.Is(err, bucket.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-connect.zip"`, app))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s bucketStore) connectCatalog(id, jobsCSV, app string) (connect.Catalog, error) {
	jobs := parseCSVJobs(jobsCSV)
	var catalog connect.Catalog
	err := s.withLiveDB(id, func(tx store.Tx) error {
		c, err := connect.List(tx, jobs)
		if err != nil {
			return err
		}
		catalog = connect.FillAppSnippetVars(c, app)
		return nil
	})
	return catalog, err
}

func parseCSVJobs(csv string) []string {
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (s bucketStore) appCertBundle(id, app string) ([]byte, error) {
	if strings.TrimSpace(app) == "" {
		return nil, fmt.Errorf("app name required")
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := s.withLiveDB(id, func(tx store.Tx) error {
		ns := fmt.Sprintf("kive/app/%s", app)
		cert, ok, err := tx.GetLatestKVValue(ns, "certs/client.crt")
		if err != nil {
			return err
		}
		if !ok {
			return bucket.NotFoundError("app certificate")
		}
		key, ok, err := tx.GetLatestKVValue(ns, "certs/client.key")
		if err != nil {
			return err
		}
		if !ok {
			return bucket.NotFoundError("app certificate key")
		}
		if err := writeZipEntry(zw, app+".crt", cert); err != nil {
			return err
		}
		if err := writeZipEntry(zw, app+".key", key); err != nil {
			return err
		}
		if err := writeZipEntry(zw, app+".pem", cert+key); err != nil {
			return err
		}
		caPEM, err := os.ReadFile(path.Join(bucket.SecretLocation, "ca-trust.crt"))
		if err != nil {
			return err
		}
		return writeZipEntry(zw, "ca-trust.crt", string(caPEM))
	})
	if err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeZipEntry(zw *zip.Writer, name, body string) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write([]byte(body))
	return err
}
