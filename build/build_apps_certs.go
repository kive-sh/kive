// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package build

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"

	"crypto/x509/pkix"
)

const appCertKVName = "client"

// BuildAppCerts signs application client certificates declared in workspace/apps.conf.
func BuildAppCerts(tx store.Tx) error {
	apps, err := workspace.LoadAppsConf()
	if err != nil {
		return err
	}
	appsHash, err := workspace.AppsConfHash()
	if err != nil {
		return err
	}
	if err := data.UpdateHash(tx, "build", "apps_conf", appsHash); err != nil {
		return err
	}
	changed, err := data.HashChanged(tx, "build", "apps_conf")
	if err != nil {
		return err
	}
	jobCNs, err := jobCertificateCommonNames(tx)
	if err != nil {
		return err
	}
	declared := map[string]struct{}{}
	for _, app := range apps {
		declared[app.Name] = struct{}{}
		cn := appCommonName(app.Name)
		if containsCN(jobCNs, cn) {
			return fmt.Errorf("%w: app %q CN %q matches a job certificate common name",
				bucket.ErrInvalidManifest, app.Name, cn)
		}
		if err := buildOneAppCert(app, changed); err != nil {
			return err
		}
	}
	if err := purgeRemovedAppCerts(tx, declared); err != nil {
		return err
	}
	return data.PromoteHash(tx, "build", "apps_conf")
}

func appCommonName(appName string) string {
	return "app-" + appName
}

func containsCN(cns map[string]struct{}, cn string) bool {
	_, ok := cns[strings.TrimSpace(cn)]
	return ok
}

func jobCertificateCommonNames(tx store.Tx) (map[string]struct{}, error) {
	jobs, err := data.GetAllAllocatedJobs(tx)
	if err != nil {
		return nil, err
	}
	out := map[string]struct{}{}
	for _, jobName := range jobs {
		specs, err := loadJobCertSpecs(tx, jobName)
		if err != nil {
			return nil, err
		}
		for _, spec := range specs {
			cn := strings.TrimSpace(spec.subject.CommonName)
			if cn != "" {
				out[cn] = struct{}{}
			}
			out[spec.name] = struct{}{}
		}
		out[jobName] = struct{}{}
	}
	return out, nil
}

func buildOneAppCert(app workspace.AppRecord, forceRegen bool) error {
	namespace := fmt.Sprintf("kive/app/%s", app.Name)
	certKey := fmt.Sprintf("certs/%s.crt", appCertKVName)
	keyKey := fmt.Sprintf("certs/%s.key", appCertKVName)

	regenerate := forceRegen
	if !regenerate {
		needs, err := appCertNeedsRegeneration(namespace, certKey)
		if err != nil {
			return err
		}
		regenerate = needs
	}

	var certPEM, keyPEM []byte
	if regenerate {
		dir := path.Join(bucket.TempLocation, "apps", app.Name, "certs")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("%w: %w", bucket.ErrUnexpectedError, err)
		}
		settings, err := bucket.LoadBucketSettings()
		if err != nil {
			return err
		}
		subject := pkix.Name{CommonName: appCommonName(app.Name)}
		if err := GenerateCert(dir, appCertKVName, subject, nil, settings.CertsTTL, app.PKCS8); err != nil {
			return err
		}
		certPEM, keyPEM, err = readCertFiles(dir, appCertKVName)
		if err != nil {
			return err
		}
	} else {
		certEntry, err := kvGet(namespace, certKey)
		if err != nil {
			return err
		}
		keyEntry, err := kvGet(namespace, keyKey)
		if err != nil {
			return err
		}
		certPEM = []byte(certEntry.Value)
		keyPEM = []byte(keyEntry.Value)
	}
	return syncCertKeyValues(namespace, map[string]string{
		certKey: string(certPEM),
		keyKey:  string(keyPEM),
	})
}

func appCertNeedsRegeneration(namespace, certKey string) (bool, error) {
	entry, err := kvGet(namespace, certKey)
	if err != nil {
		if errors.Is(err, bucket.ErrNotFound) {
			return true, nil
		}
		return false, err
	}
	settings, err := bucket.LoadBucketSettings()
	if err != nil {
		return false, err
	}
	return certPEMExpiringSoon([]byte(entry.Value), settings.CertsRenewalBuffer)
}

func purgeRemovedAppCerts(tx store.Tx, declared map[string]struct{}) error {
	rows, err := tx.ListLatestKVMatching("kive/app/%", "certs/%.crt")
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Deleted != 0 {
			continue
		}
		app, ok := parseAppNamespace(row.Namespace)
		if !ok {
			continue
		}
		if _, keep := declared[app]; keep {
			continue
		}
		if err := syncCertKeyValues(row.Namespace, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

func parseAppNamespace(namespace string) (string, bool) {
	const prefix = "kive/app/"
	if !strings.HasPrefix(namespace, prefix) {
		return "", false
	}
	app := strings.TrimPrefix(namespace, prefix)
	if app == "" || strings.Contains(app, "/") {
		return "", false
	}
	return app, true
}
