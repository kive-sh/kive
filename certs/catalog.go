// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package certs

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/store"
)

var listJobCertRows = func(tx store.Tx) ([]store.KVRow, error) {
	return tx.ListLatestKVMatching("kive/job/%/worker/%", "certs/%.crt")
}

var listAppCertRows = func(tx store.Tx) ([]store.KVRow, error) {
	return tx.ListLatestKVMatching("kive/app/%", "certs/%.crt")
}

const (
	StatusOK       = "ok"
	StatusExpiring = "expiring"
	StatusExpired  = "expired"
	StatusInvalid  = "invalid"
)

// Metric describes one TLS certificate for inspection or Prometheus push.
type Metric struct {
	Scope         string
	Job           string
	WorkerIP      string
	CertName      string
	CommonName    string
	NotAfter      time.Time
	DaysLeft      int
	DaysToRenewal int
	Status        string
}

// ListCertMetrics returns CA and job leaf certificates from KV (same source as kive cat certs).
func ListCertMetrics(tx store.Tx, jobsFilter, workersFilter []string) ([]Metric, error) {
	settings, err := bucket.LoadBucketSettings()
	if err != nil {
		return nil, err
	}
	return listCertMetrics(tx, jobsFilter, workersFilter, settings.CertsRenewalBuffer)
}

func listCertMetrics(
	tx store.Tx,
	jobsFilter, workersFilter []string,
	renewalBufferDays int,
) ([]Metric, error) {
	now := time.Now().UTC()
	metrics := make([]Metric, 0)

	if caMetric, ok := readCAMetric(renewalBufferDays, now); ok {
		metrics = append(metrics, caMetric)
	}

	rows, err := listJobCertRows(tx)
	if err != nil {
		return nil, err
	}

	for _, row := range rows {
		if row.Deleted != 0 {
			continue
		}
		job, workerIP, ok := parseJobWorkerCertNamespace(row.Namespace)
		if !ok {
			continue
		}
		if len(jobsFilter) > 0 && !contains(jobsFilter, job) {
			continue
		}
		if len(workersFilter) > 0 && !contains(workersFilter, workerIP) {
			continue
		}

		certName := strings.TrimSuffix(strings.TrimPrefix(row.Key, "certs/"), ".crt")
		metric, err := metricFromPEM("job", job, workerIP, certName, []byte(row.Value), renewalBufferDays, now)
		if err != nil {
			metrics = append(metrics, Metric{
				Scope:    "job",
				Job:      job,
				WorkerIP: workerIP,
				CertName: certName,
				Status:   StatusInvalid,
			})
			continue
		}
		metrics = append(metrics, metric)
	}

	// App certificates belong to no job or worker, so any filter excludes them.
	if len(jobsFilter) == 0 && len(workersFilter) == 0 {
		appRows, err := listAppCertRows(tx)
		if err != nil {
			return nil, err
		}
		for _, row := range appRows {
			if row.Deleted != 0 {
				continue
			}
			app, ok := parseAppCertNamespace(row.Namespace)
			if !ok {
				continue
			}
			metric, err := metricFromPEM("app", "", "", app, []byte(row.Value), renewalBufferDays, now)
			if err != nil {
				metric = Metric{Scope: "app", CertName: app, Status: StatusInvalid}
			}
			metrics = append(metrics, metric)
		}
	}

	sort.SliceStable(metrics, func(i, j int) bool {
		if metrics[i].DaysLeft != metrics[j].DaysLeft {
			return metrics[i].DaysLeft < metrics[j].DaysLeft
		}
		if !metrics[i].NotAfter.Equal(metrics[j].NotAfter) {
			return metrics[i].NotAfter.Before(metrics[j].NotAfter)
		}
		if metrics[i].Job != metrics[j].Job {
			return metrics[i].Job < metrics[j].Job
		}
		if metrics[i].WorkerIP != metrics[j].WorkerIP {
			return metrics[i].WorkerIP < metrics[j].WorkerIP
		}
		return metrics[i].CertName < metrics[j].CertName
	})

	return metrics, nil
}

func readCAMetric(renewalBufferDays int, now time.Time) (Metric, bool) {
	caPath := path.Join(bucket.SecretLocation, "ca.crt")
	pemBytes, err := os.ReadFile(caPath)
	if err != nil {
		return Metric{}, false
	}
	metric, err := metricFromPEM("ca", "", "", "ca", pemBytes, renewalBufferDays, now)
	if err != nil {
		return Metric{
			Scope:    "ca",
			CertName: "ca",
			Status:   StatusInvalid,
		}, true
	}
	return metric, true
}

func metricFromPEM(
	scope, job, workerIP, certName string,
	pemBytes []byte,
	renewalBufferDays int,
	now time.Time,
) (Metric, error) {
	cert, err := parseX509CertPEM(pemBytes)
	if err != nil {
		return Metric{}, err
	}
	notAfter := cert.NotAfter.UTC()
	return Metric{
		Scope:         scope,
		Job:           job,
		WorkerIP:      workerIP,
		CertName:      certName,
		CommonName:    cert.Subject.CommonName,
		NotAfter:      notAfter,
		DaysLeft:      certDaysLeft(notAfter, now),
		DaysToRenewal: certDaysToRenewal(notAfter, renewalBufferDays, now),
		Status:        certExpiryStatus(notAfter, renewalBufferDays, now),
	}, nil
}

func parseX509CertPEM(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

func certDaysLeft(notAfter, now time.Time) int {
	return int(notAfter.Sub(now).Hours() / 24)
}

// certDaysToRenewal is whole days until the renewal window opens (certs_renewal_buffer
// before NotAfter). Zero or negative means renewal is already due. When the buffer is
// 0, renewal is at expiry so this matches days left until NotAfter.
func certDaysToRenewal(notAfter time.Time, renewalBufferDays int, now time.Time) int {
	notAfter = notAfter.UTC()
	now = now.UTC()
	if renewalBufferDays <= 0 {
		return certDaysLeft(notAfter, now)
	}
	renewalStart := notAfter.Add(-time.Duration(renewalBufferDays) * 24 * time.Hour)
	return int(renewalStart.Sub(now).Hours() / 24)
}

func certExpiryStatus(notAfter time.Time, renewalBufferDays int, now time.Time) string {
	if now.After(notAfter.UTC()) {
		return StatusExpired
	}
	if CertNeedsRenewal(notAfter, renewalBufferDays, now) {
		return StatusExpiring
	}
	return StatusOK
}

func parseJobWorkerCertNamespace(namespace string) (job, workerIP string, ok bool) {
	const prefix = "kive/job/"
	const workerPart = "/worker/"
	if !strings.HasPrefix(namespace, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(namespace, prefix)
	idx := strings.Index(rest, workerPart)
	if idx < 0 {
		return "", "", false
	}
	job = rest[:idx]
	workerIP = rest[idx+len(workerPart):]
	if job == "" || workerIP == "" {
		return "", "", false
	}
	return job, workerIP, true
}

func parseAppCertNamespace(namespace string) (string, bool) {
	app, ok := strings.CutPrefix(namespace, "kive/app/")
	if !ok || app == "" || strings.Contains(app, "/") {
		return "", false
	}
	return app, true
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

// ParseJobWorkerCertNamespace parses kive/job/<job>/worker/<ip> KV namespaces.
func ParseJobWorkerCertNamespace(namespace string) (job, workerIP string, ok bool) {
	return parseJobWorkerCertNamespace(namespace)
}

// CertExpiryStatus returns ok, expiring, or expired using kive renewal buffer semantics.
func CertExpiryStatus(notAfter time.Time, renewalBufferDays int, now time.Time) string {
	return certExpiryStatus(notAfter, renewalBufferDays, now)
}

// MetricFromPEM builds a Metric from one PEM-encoded certificate.
func MetricFromPEM(
	scope, job, workerIP, certName string,
	pemBytes []byte,
	renewalBufferDays int,
	now time.Time,
) (Metric, error) {
	return metricFromPEM(scope, job, workerIP, certName, pemBytes, renewalBufferDays, now)
}
