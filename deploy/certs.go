// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package deploy

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"kive/bucket"
	"kive/data"
	"kive/kv"
	"kive/store"
	"kive/workspace"

	keystore "github.com/pavlo-v-chernykh/keystore-go/v4"
	"software.sslmate.com/src/go-pkcs12"
)

// storeJKS writes a Java keystore. bytes.Buffer cannot fail Store; tests
// replace this to exercise that return. The default body is the library Store.
var storeJKS = func(ks keystore.KeyStore, w io.Writer, password []byte) error {
	return ks.Store(w, password)
}

func updateCerts(tx store.Tx, job, workerIP string) error {
	kvStore := kv.GetStore()
	if kvStore == nil {
		return bucket.UnexpectedError(fmt.Errorf("kv store not initialized"))
	}

	workerDirPath := bucket.GetTempWorkerPath(workerIP)
	jobDir := path.Join(workerDirPath, "jobs", job)

	jobID, err := data.LookupPublicID(tx, data.PublicIDKindJob, job)
	if err != nil {
		return err
	}
	if jobID == "" {
		return nil
	}
	certs, err := tx.ListCertsForJob(jobID)
	if err != nil {
		return err
	}

	certsDir := path.Join(jobDir, "certs")
	if err := injected(os.MkdirAll(certsDir, 0o755)); err != nil {
		return err
	}

	workerKVNamespace := fmt.Sprintf("kive/job/%s/worker/%s", job, workerIP)
	manifest, err := workspace.Default().GetJobManifest(job)
	if err != nil {
		if !errors.Is(err, bucket.ErrInvalidJob) || !strings.Contains(err.Error(), "job.conf not found") {
			return err
		}
		manifest = workspace.Manifest{}
	}

	for _, cert := range certs {
		pubCert, err := kvStore.Get(workerKVNamespace, fmt.Sprintf("certs/%s.crt", cert.Name), 0)
		if err = injected(err); err != nil {
			return err
		}
		if err := injected(os.WriteFile(path.Join(certsDir, cert.Name+".crt"), []byte(pubCert.Value), 0o644)); err != nil {
			return err
		}

		priCert, err := kvStore.Get(workerKVNamespace, fmt.Sprintf("certs/%s.key", cert.Name), 0)
		if err = injected(err); err != nil {
			return err
		}
		if err := injected(os.WriteFile(path.Join(certsDir, cert.Name+".key"), []byte(priCert.Value), 0o600)); err != nil {
			return err
		}
		if err := injected(os.WriteFile(path.Join(certsDir, cert.Name+".pem"), combinedPEM(pubCert.Value, priCert.Value), 0o600)); err != nil {
			return err
		}
		if err := stageKeystores(certsDir, job, cert.Name, pubCert.Value, priCert.Value, manifest.Certs[cert.Name], func(namespace, key string) (string, error) {
			return kvStore.GetSecret(namespace, key, 0)
		}); err != nil {
			return err
		}
	}

	caTrust, err := kvStore.Get("kive/worker", "certs/ca-trust.crt", 0)
	if err = injected(err); err != nil {
		return err
	}
	if err := injected(os.WriteFile(path.Join(certsDir, "ca-trust.crt"), []byte(caTrust.Value), 0o644)); err != nil {
		return err
	}
	_ = os.Remove(path.Join(certsDir, "ca.crt"))
	return nil
}

// combinedPEM is the certificate followed by the private key, the form
// PEM keystores expect in one file.
func combinedPEM(certPEM, keyPEM string) []byte {
	out := []byte(certPEM)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, keyPEM...)
}

func stageKeystores(certsDir, job, name, certPEM, keyPEM string, entry workspace.ManifestCert, secret func(namespace, key string) (string, error)) error {
	if !entry.PKCS12 && !entry.JKS {
		return nil
	}
	password, err := secret(kv.SecretJobNamespace(job), entry.KeystoreSecret)
	if err != nil {
		return fmt.Errorf("certs/%s keystore: %w", name, err)
	}
	password = strings.TrimSpace(password)
	if password == "" {
		return fmt.Errorf("certs/%s keystore: secrets/job/%s/%s is empty", name, job, entry.KeystoreSecret)
	}
	alias := strings.TrimSpace(entry.KeystoreAlias)
	if alias == "" {
		alias = name
	}
	leaf, key, err := parseCertKey(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("certs/%s keystore: %w", name, err)
	}
	if entry.PKCS12 {
		pfx, err := pkcs12.Legacy.Encode(key, leaf, nil, password)
		if err = injected(err); err != nil {
			return fmt.Errorf("certs/%s.p12: %w", name, err)
		}
		if err := os.WriteFile(path.Join(certsDir, name+".p12"), pfx, 0o600); err != nil {
			return err
		}
	}
	if entry.JKS {
		raw, err := encodeJKS(alias, password, leaf, key)
		if err = injected(err); err != nil {
			return fmt.Errorf("certs/%s.jks: %w", name, err)
		}
		if err := injected(os.WriteFile(path.Join(certsDir, name+".jks"), raw, 0o600)); err != nil {
			return err
		}
	}
	return nil
}

func parseCertKey(certPEM, keyPEM string) (*x509.Certificate, any, error) {
	certBlock, _ := pem.Decode([]byte(certPEM))
	if certBlock == nil {
		return nil, nil, fmt.Errorf("certificate PEM is empty")
	}
	leaf, err := x509.ParseCertificate(certBlock.Bytes)
	if err = injected(err); err != nil {
		return nil, nil, err
	}
	keyBlock, _ := pem.Decode([]byte(keyPEM))
	if keyBlock == nil {
		return nil, nil, fmt.Errorf("private key PEM is empty")
	}
	if key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes); err == nil {
		return leaf, key, nil
	}
	if key, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes); err == nil {
		return leaf, key, nil
	}
	if key, err := x509.ParseECPrivateKey(keyBlock.Bytes); err == nil {
		return leaf, key, nil
	}
	return nil, nil, fmt.Errorf("unsupported private key PEM type %q", keyBlock.Type)
}

func jksSalt(cert []byte, password string) []byte {
	sum := sha256.Sum256(append(append([]byte{}, cert...), password...))
	return sum[:]
}

type cycleReader struct {
	b []byte
	i int
}

func (r *cycleReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = r.b[r.i]
		r.i++
		if r.i == len(r.b) {
			r.i = 0
		}
	}
	return len(p), nil
}

func encodeJKS(alias, password string, leaf *x509.Certificate, key any) ([]byte, error) {
	pkcs8Key, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	ks := keystore.New(keystore.WithCustomRandomNumberGenerator(&cycleReader{b: jksSalt(leaf.Raw, password)}))
	entry := keystore.PrivateKeyEntry{
		// NotBefore and a salt from the key bytes stay the same across deploys.
		// time.Now() and crypto/rand rewrote the keystore and looked like a rollout.
		CreationTime: leaf.NotBefore.UTC(),
		PrivateKey:   pkcs8Key,
		CertificateChain: []keystore.Certificate{{
			Type:    "X509",
			Content: leaf.Raw,
		}},
	}
	pass := []byte(password)
	if err := ks.SetPrivateKeyEntry(alias, entry, pass); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := storeJKS(ks, &buf, pass); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
