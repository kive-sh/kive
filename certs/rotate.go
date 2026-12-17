// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package certs

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/data"
	"kive/store"
	"kive/workspace"
)

const (
	signingCertFile = "ca.crt"
	signingKeyFile  = "ca.key"
	pendingCertFile = "ca.next.crt"
	pendingKeyFile  = "ca.next.key"
	bucketCATTLDays = 10 * 365

	phaseIdle        = "idle"
	phasePrepared    = "prepared"
	phaseCleanupDue  = "cleanup-due"
	trustRoleSigning = "signing"
	trustRoleTrust   = "trust"
)

func signingCertPath() string { return path.Join(bucket.SecretLocation, signingCertFile) }
func signingKeyPath() string  { return path.Join(bucket.SecretLocation, signingKeyFile) }
func pendingCertPath() string { return path.Join(bucket.SecretLocation, pendingCertFile) }
func pendingKeyPath() string  { return path.Join(bucket.SecretLocation, pendingKeyFile) }

type trustItem struct {
	cert  *x509.Certificate
	block *pem.Block
}

// RotationStatus describes the signing CA, trust bundle, and any pending rotation.
func RotationStatus(now time.Time) (string, error) {
	now = now.UTC()
	signer, err := readCertFile(signingCertPath())
	if err != nil {
		return "", fmt.Errorf("read signing CA: %w", err)
	}
	certExists, keyExists, err := pendingPresence()
	if err != nil {
		return "", err
	}

	var b strings.Builder
	phase := phaseIdle
	items, trustErr := readTrustItems()
	trustMissing := os.IsNotExist(trustErr)
	if trustErr != nil && !trustMissing {
		return "", trustErr
	}
	expiredOther := false
	signerHash := certHash(signer)
	signerInTrust := false
	if !trustMissing {
		for _, item := range items {
			if item.cert == nil {
				continue
			}
			if certHash(item.cert) == signerHash {
				signerInTrust = true
				continue
			}
			if now.After(item.cert.NotAfter.UTC()) {
				expiredOther = true
			}
		}
	}
	if certExists || keyExists {
		phase = phasePrepared
	} else if expiredOther {
		phase = phaseCleanupDue
	}

	fmt.Fprintf(&b, "phase: %s\n", phase)
	fmt.Fprintf(&b, "signing_cn: %s\n", displayCN(signer))
	fmt.Fprintf(&b, "signing_sha256: %s\n", fingerprint(signer))
	fmt.Fprintf(&b, "signing_not_after: %s\n", signer.NotAfter.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "signing_expired: %t\n", now.After(signer.NotAfter.UTC()))
	if trustMissing {
		b.WriteString("trust: missing\n")
	} else {
		b.WriteString("trust:\n")
		sorted := append([]trustItem(nil), items...)
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].cert == nil || sorted[j].cert == nil {
				return sorted[i].cert != nil
			}
			if !sorted[i].cert.NotAfter.Equal(sorted[j].cert.NotAfter) {
				return sorted[i].cert.NotAfter.Before(sorted[j].cert.NotAfter)
			}
			return fingerprint(sorted[i].cert) < fingerprint(sorted[j].cert)
		})
		for _, item := range sorted {
			if item.cert == nil {
				continue
			}
			role := trustRoleTrust
			if certHash(item.cert) == signerHash {
				role = trustRoleSigning
			}
			fmt.Fprintf(&b, "  role=%s sha256=%s cn=%s not_after=%s\n",
				role, fingerprint(item.cert), displayCN(item.cert), item.cert.NotAfter.UTC().Format(time.RFC3339))
		}
	}
	switch {
	case certExists && keyExists:
		pending, err := readCertFile(pendingCertPath())
		if err != nil {
			return "", fmt.Errorf("read pending CA: %w", err)
		}
		inTrust := false
		if !trustMissing {
			inTrust = trustContains(items, certHash(pending))
		}
		fmt.Fprintf(&b, "pending_cn: %s\n", displayCN(pending))
		fmt.Fprintf(&b, "pending_sha256: %s\n", fingerprint(pending))
		fmt.Fprintf(&b, "pending_not_after: %s\n", pending.NotAfter.UTC().Format(time.RFC3339))
		fmt.Fprintf(&b, "pending_in_trust: %t\n", inTrust)
	case certExists || keyExists:
		missing := pendingKeyFile
		if certExists {
			missing = pendingKeyFile
		}
		if !certExists {
			missing = pendingCertFile
		}
		fmt.Fprintf(&b, "pending: incomplete (missing secrets/%s)\n", missing)
	}
	if now.After(signer.NotAfter.UTC()) {
		b.WriteString("note: signing CA is expired; kive build fails until kive certs rotate-ca activate\n")
	}
	if !trustMissing && !signerInTrust {
		b.WriteString("note: signing CA is not in secrets/ca-trust.crt\n")
	}
	return b.String(), nil
}

// PrepareRotation mints a pending CA and appends its public certificate to the trust bundle.
// The current signing pair is left unchanged.
func PrepareRotation(ctx context.Context) (string, error) {
	signer, signerKey, err := readSigningPair()
	if err != nil {
		return "", err
	}
	if !keyMatches(signer, signerKey) {
		return "", fmt.Errorf("secrets/ca.key does not match secrets/ca.crt")
	}
	certExists, keyExists, err := pendingPresence()
	if err != nil {
		return "", err
	}
	if certExists || keyExists {
		name := pendingCertFile
		if !certExists {
			name = pendingKeyFile
		}
		return "", fmt.Errorf("CA rotation is already prepared (secrets/%s exists)", name)
	}
	if err := EnsureCATrustFile(); err != nil {
		return "", err
	}
	bucketID, err := currentBucketID()
	if err != nil {
		return "", err
	}
	certPEM, keyPEM, err := mintRotationCA(ctx, bucketID, time.Now())
	if err != nil {
		return "", err
	}
	if err := writeExclusive(pendingCertPath(), certPEM, 0o644); err != nil {
		return "", err
	}
	if err := writeExclusive(pendingKeyPath(), keyPEM, 0o600); err != nil {
		_ = os.Remove(pendingCertPath())
		return "", err
	}
	if err := appendTrustPEM(certPEM); err != nil {
		_ = os.Remove(pendingCertPath())
		_ = os.Remove(pendingKeyPath())
		return "", err
	}
	msg := "CA rotation prepared. Pending CA is secrets/ca.next.crt; secrets/ca-trust.crt includes it.\n"
	if time.Now().After(signer.NotAfter) {
		msg += "Signing CA is expired, so kive build fails until activate. Run kive certs rotate-ca activate now, then kive build && kive deploy. Workers may see a brief trust gap."
	} else {
		msg += "Next: kive build && kive deploy so workers trust the new CA, then kive certs rotate-ca activate."
	}
	return msg, nil
}

// ActivateRotation replaces the signing CA with the pending pair.
// The previous public CA stays in the trust bundle.
func ActivateRotation() (string, error) {
	certExists, keyExists, err := pendingPresence()
	if err != nil {
		return "", err
	}
	if !certExists || !keyExists {
		if certExists || keyExists {
			return "", fmt.Errorf("pending CA pair is incomplete")
		}
		return "", fmt.Errorf("no CA rotation in progress")
	}
	pendingPEM, keyPEM, err := readPairPEM(pendingCertPath(), pendingKeyPath())
	if err != nil {
		return "", err
	}
	pending, err := parseCertPEM(pendingPEM)
	if err != nil {
		return "", fmt.Errorf("read pending CA: %w", err)
	}
	key, err := ParseCAPrivateKey(keyPEM)
	if err != nil {
		return "", fmt.Errorf("read pending CA key: %w", err)
	}
	if !keyMatches(pending, key) {
		return "", fmt.Errorf("pending CA private key does not match secrets/ca.next.crt")
	}
	if !pending.IsCA || !pending.BasicConstraintsValid {
		return "", fmt.Errorf("pending certificate is not a certificate authority")
	}
	signer, err := readCertFile(signingCertPath())
	if err != nil {
		return "", fmt.Errorf("read signing CA: %w", err)
	}
	if certHash(pending) == certHash(signer) {
		if err := removePendingFiles(); err != nil {
			return "", err
		}
		return "Pending CA is already the signing CA. Removed secrets/ca.next.crt and secrets/ca.next.key.\nIf leaf certificates were not rebuilt after the switch, run kive build && kive deploy.", nil
	}
	items, err := readTrustItems()
	if err != nil {
		return "", err
	}
	if !trustContains(items, certHash(pending)) {
		return "", fmt.Errorf("pending CA is not in secrets/ca-trust.crt")
	}
	if err := replaceSigningPair(pendingPEM, keyPEM); err != nil {
		return "", err
	}
	if err := removePendingFiles(); err != nil {
		return "", err
	}
	return "Signing CA activated. The previous CA remains in secrets/ca-trust.crt.\nNext: kive build && kive deploy to regenerate leaf certificates. Remove the old CA later with kive certs rotate-ca cleanup.", nil
}

// AbortRotation deletes a pending CA that is not yet the signer and removes it from the trust bundle.
func AbortRotation() (string, error) {
	certExists, keyExists, err := pendingPresence()
	if err != nil {
		return "", err
	}
	if !certExists && !keyExists {
		return "", fmt.Errorf("no CA rotation in progress")
	}
	changed := false
	if certExists {
		pending, err := readCertFile(pendingCertPath())
		if err != nil {
			return "", fmt.Errorf("read pending CA: %w", err)
		}
		signer, err := readCertFile(signingCertPath())
		if err != nil {
			return "", fmt.Errorf("read signing CA: %w", err)
		}
		if certHash(pending) == certHash(signer) {
			return "", fmt.Errorf("pending CA is already the signing CA; run kive certs rotate-ca activate")
		}
		changed, err = removeTrustHash(certHash(pending))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
	}
	if err := removePendingFiles(); err != nil {
		return "", err
	}
	if changed {
		return "CA rotation aborted. Removed the pending CA from secrets/ca-trust.crt.\nIf that trust bundle was already deployed, run kive build && kive deploy.", nil
	}
	return "CA rotation aborted. Removed the pending CA files.", nil
}

// CleanupRotation drops non-signing CAs from the trust bundle.
// Without retire, only certificates past NotAfter are removed.
// With retire, still-valid non-signers are removed only when every generated
// leaf in KV verifies against the current signer. External leaves are ignored.
func CleanupRotation(now time.Time, retire bool) (string, error) {
	now = now.UTC()
	certExists, keyExists, err := pendingPresence()
	if err != nil {
		return "", err
	}
	if certExists || keyExists {
		return "", fmt.Errorf("CA rotation is in progress; run kive certs rotate-ca activate or kive certs rotate-ca abort")
	}
	signer, err := readCertFile(signingCertPath())
	if err != nil {
		return "", fmt.Errorf("read signing CA: %w", err)
	}
	items, err := readTrustItems()
	if err != nil {
		return "", err
	}
	if retire {
		leaves, err := leavesNotSignedBy(signer)
		if err != nil {
			return "", err
		}
		if len(leaves) > 0 {
			var b strings.Builder
			b.WriteString("refusing to retire CAs still in the trust bundle; leaves not signed by the current CA:\n")
			for _, leaf := range leaves {
				if leaf.detail == "" {
					fmt.Fprintf(&b, "  job=%s worker=%s cert=%s\n", leaf.job, leaf.worker, leaf.cert)
				} else {
					fmt.Fprintf(&b, "  job=%s worker=%s cert=%s (%s)\n", leaf.job, leaf.worker, leaf.cert, leaf.detail)
				}
			}
			b.WriteString("run kive build && kive deploy, then kive certs rotate-ca cleanup --retire")
			return "", fmt.Errorf("%s", b.String())
		}
	}
	signerHash := certHash(signer)
	kept := make([]trustItem, 0, len(items))
	removed := 0
	for _, item := range items {
		if item.cert == nil || certHash(item.cert) == signerHash {
			kept = append(kept, item)
			continue
		}
		if retire || now.After(item.cert.NotAfter.UTC()) {
			removed++
			continue
		}
		kept = append(kept, item)
	}
	if removed == 0 {
		return "No CA certificates to remove from secrets/ca-trust.crt.", nil
	}
	if err := writeTrustItems(kept); err != nil {
		return "", err
	}
	return fmt.Sprintf("Removed %d CA certificate(s) from secrets/ca-trust.crt.\nNext: kive build && kive deploy.", removed), nil
}

type unsignedLeaf struct {
	job, worker, cert, detail string
}

func leavesNotSignedBy(signer *x509.Certificate) ([]unsignedLeaf, error) {
	external, err := externalCertNames()
	if err != nil {
		return nil, err
	}
	var found []unsignedLeaf
	err = withBucketTx(func(tx store.Tx) error {
		rows, err := listJobCertRows(tx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.Deleted != 0 {
				continue
			}
			job, worker, ok := parseJobWorkerCertNamespace(row.Namespace)
			if !ok {
				continue
			}
			certName := strings.TrimSuffix(strings.TrimPrefix(row.Key, "certs/"), ".crt")
			if certName == "" || strings.Contains(certName, "/") {
				continue
			}
			if names := external[job]; names != nil {
				if _, skip := names[certName]; skip {
					continue
				}
			}
			leaf, err := parseCertPEM([]byte(row.Value))
			if err != nil {
				found = append(found, unsignedLeaf{job: job, worker: worker, cert: certName, detail: "invalid PEM"})
				continue
			}
			if err := leaf.CheckSignatureFrom(signer); err != nil {
				found = append(found, unsignedLeaf{job: job, worker: worker, cert: certName})
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].job != found[j].job {
			return found[i].job < found[j].job
		}
		if found[i].worker != found[j].worker {
			return found[i].worker < found[j].worker
		}
		return found[i].cert < found[j].cert
	})
	return found, nil
}

func externalCertNames() (map[string]map[string]struct{}, error) {
	jobs, err := workspace.Default().ListJobNames()
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]struct{}{}
	for _, job := range jobs {
		manifest, err := workspace.Default().GetJobManifest(job)
		if err != nil {
			return nil, err
		}
		for name, spec := range manifest.Certs {
			if !spec.External {
				continue
			}
			if out[job] == nil {
				out[job] = map[string]struct{}{}
			}
			out[job][name] = struct{}{}
		}
	}
	return out, nil
}

func currentBucketID() (string, error) {
	var id string
	err := withBucketTx(func(tx store.Tx) error {
		var err error
		id, err = tx.GetBucketID()
		return err
	})
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", fmt.Errorf("bucket id is empty")
	}
	return id, nil
}

func withBucketTx(fn func(store.Tx) error) error {
	db, err := data.OpenBucketStore(true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.Begin(context.Background())
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return fn(tx)
}

func pendingPresence() (certExists, keyExists bool, err error) {
	certExists, err = regularFileExists(pendingCertPath())
	if err != nil {
		return false, false, err
	}
	keyExists, err = regularFileExists(pendingKeyPath())
	return certExists, keyExists, err
}

func regularFileExists(filePath string) (bool, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a regular file", filePath)
	}
	return true, nil
}

func readRegular(filePath string) ([]byte, error) {
	ok, err := regularFileExists(filePath)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filePath)
}

func readCertFile(filePath string) (*x509.Certificate, error) {
	pemBytes, err := readRegular(filePath)
	if err != nil {
		return nil, err
	}
	return parseCertPEM(pemBytes)
}

func readSigningPair() (*x509.Certificate, *rsa.PrivateKey, error) {
	certPEM, keyPEM, err := readPairPEM(signingCertPath(), signingKeyPath())
	if err != nil {
		return nil, nil, err
	}
	cert, err := parseCertPEM(certPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("read signing CA: %w", err)
	}
	key, err := ParseCAPrivateKey(keyPEM)
	if err != nil {
		return nil, nil, fmt.Errorf("read signing CA key: %w", err)
	}
	return cert, key, nil
}

func readPairPEM(certPath, keyPath string) (certPEM, keyPEM []byte, err error) {
	certPEM, err = readRegular(certPath)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err = readRegular(keyPath)
	if err != nil {
		return nil, nil, err
	}
	return certPEM, keyPEM, nil
}

func parseCertPEM(pemBytes []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("invalid certificate PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

// ParseCAPrivateKey reads a bucket CA private key. Only a PKCS#1 RSA key
// (PEM type RSA PRIVATE KEY) is accepted, matching the pair kive init writes.
func ParseCAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("invalid private key PEM")
	}
	if block.Type != "RSA PRIVATE KEY" {
		return nil, fmt.Errorf("CA private key is not RSA")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func keyMatches(cert *x509.Certificate, key *rsa.PrivateKey) bool {
	if cert == nil || key == nil {
		return false
	}
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return false
	}
	return key.PublicKey.Equal(pub)
}

type rotationRandReader struct {
	ctx context.Context
	r   io.Reader
}

func (r rotationRandReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// mintRotationCA returns PEM for a new self-signed bucket signing CA.
// The profile matches kive init: the given common name, 10×365 days, RSA,
// path length 0, and key usage limited to certificate signing and CRL signing.
// The private key is PKCS#1 with PEM type RSA PRIVATE KEY.
func mintRotationCA(ctx context.Context, commonName string, now time.Time) (certPEM, keyPEM []byte, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if commonName == "" {
		return nil, nil, fmt.Errorf("bucket CA common name is empty")
	}

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}

	now = now.UTC()
	template := x509.Certificate{
		SerialNumber:          serialNumber,
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             now,
		NotAfter:              now.Add(time.Duration(bucketCATTLDays) * 24 * time.Hour),
		IsCA:                  true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}

	random := rotationRandReader{ctx: ctx, r: rand.Reader}
	privateKey, err := rsa.GenerateKey(random, bucket.RSAKeyBits())
	if err != nil {
		return nil, nil, err
	}
	certDER, err := x509.CreateCertificate(random, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, nil, err
	}

	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	if certPEM == nil || keyPEM == nil {
		return nil, nil, fmt.Errorf("encode bucket CA")
	}
	return certPEM, keyPEM, nil
}

func certHash(cert *x509.Certificate) [sha256.Size]byte {
	return sha256.Sum256(cert.Raw)
}

func fingerprint(cert *x509.Certificate) string {
	sum := certHash(cert)
	return hex.EncodeToString(sum[:])
}

func displayCN(cert *x509.Certificate) string {
	if cert.Subject.CommonName == "" {
		return "-"
	}
	return cert.Subject.CommonName
}

func readTrustItems() ([]trustItem, error) {
	data, err := readRegular(CATrustSecretsPath())
	if err != nil {
		return nil, err
	}
	var items []trustItem
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		item := trustItem{block: block}
		if block.Type == "CERTIFICATE" {
			cert, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse certificate in trust bundle: %w", err)
			}
			item.cert = cert
		}
		items = append(items, item)
	}
	return items, nil
}

func trustContains(items []trustItem, hash [sha256.Size]byte) bool {
	for _, item := range items {
		if item.cert != nil && certHash(item.cert) == hash {
			return true
		}
	}
	return false
}

func appendTrustPEM(certPEM []byte) error {
	current, err := readRegular(CATrustSecretsPath())
	if err != nil {
		return err
	}
	combined := make([]byte, 0, len(current)+len(certPEM))
	combined = append(combined, current...)
	combined = append(combined, certPEM...)
	deduped, err := DedupPEMCertificates(combined)
	if err != nil {
		return err
	}
	return writeAtomic(CATrustSecretsPath(), deduped, 0o644)
}

func removeTrustHash(hash [sha256.Size]byte) (bool, error) {
	items, err := readTrustItems()
	if err != nil {
		return false, err
	}
	kept := make([]trustItem, 0, len(items))
	removed := false
	for _, item := range items {
		if item.cert != nil && certHash(item.cert) == hash {
			removed = true
			continue
		}
		kept = append(kept, item)
	}
	if !removed {
		return false, nil
	}
	if err := writeTrustItems(kept); err != nil {
		return false, err
	}
	return true, nil
}

func writeTrustItems(items []trustItem) error {
	var buf strings.Builder
	for _, item := range items {
		if err := pem.Encode(&buf, item.block); err != nil {
			return err
		}
	}
	return writeAtomic(CATrustSecretsPath(), []byte(buf.String()), 0o644)
}

func writeExclusive(filePath string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		_ = os.Remove(filePath)
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(filePath)
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(filePath)
		return err
	}
	return nil
}

func writeAtomic(filePath string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(path.Dir(filePath), ".ca-rotate-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmp)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filePath); err != nil {
		return err
	}
	success = true
	return nil
}

func replaceSigningPair(certPEM, keyPEM []byte) error {
	oldCert, err := readRegular(signingCertPath())
	if err != nil {
		return err
	}
	if _, err := readRegular(signingKeyPath()); err != nil {
		return err
	}
	certTmp, err := writeTemp(certPEM, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(certTmp) }()
	keyTmp, err := writeTemp(keyPEM, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(keyTmp) }()
	if err := os.Rename(certTmp, signingCertPath()); err != nil {
		return fmt.Errorf("replace ca.crt: %w", err)
	}
	if err := os.Rename(keyTmp, signingKeyPath()); err != nil {
		if rerr := writeAtomic(signingCertPath(), oldCert, 0o644); rerr != nil {
			return fmt.Errorf("replace ca.key: %w (restore ca.crt: %v)", err, rerr)
		}
		return fmt.Errorf("replace ca.key: %w", err)
	}
	return nil
}

func writeTemp(data []byte, mode os.FileMode) (string, error) {
	file, err := os.CreateTemp(bucket.SecretLocation, ".ca-rotate-*")
	if err != nil {
		return "", err
	}
	tmp := file.Name()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

func removePendingFiles() error {
	var first error
	for _, filePath := range []string{pendingCertPath(), pendingKeyPath()} {
		if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) && first == nil {
			first = err
		}
	}
	return first
}
