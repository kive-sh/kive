// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

// Package initialize creates a kive bucket in the current directory.
package initialize

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"path"
	"strings"
	"time"

	"kive/bucket"
	"kive/buildinfo"
	"kive/certs"
	"kive/data"
	"kive/kv"
	"kive/push"
	"kive/store"
	"kive/worker"
	"kive/workspace"
)

func initTxCommitDefault(tx store.Tx) error { return tx.Commit() }

func initFileChmodDefault(f *os.File, mode os.FileMode) error { return f.Chmod(mode) }

func initFileCloseDefault(f *os.File) error { return f.Close() }

var (
	initPreferredBucketIDFn   = push.PreferredBucketID
	initOpenBucketStoreFn     = data.OpenBucketStore
	initCatalogReadyFn        = data.CatalogReady
	initEnsureKnownHostsFn    = worker.EnsureKnownHostsDir
	initEnsureEncryptionKeyFn = kv.EnsureEncryptionKeyTx
	initEnsureCATrustFileFn   = certs.EnsureCATrustFile
	initRandIntFn             = rand.Int
	initGenerateRSAKeyFn      = rsa.GenerateKey
	initCreateCertificateFn   = x509.CreateCertificate
	initOSMkdirAll            = os.MkdirAll
	initOSLstat               = os.Lstat
	initOSChmod               = os.Chmod
	initOSWriteFile           = os.WriteFile
	initOSStat                = os.Stat
	initOSOpenFile            = os.OpenFile
	initOSRemove              = os.Remove
	initSchemaFn              = data.InitSchema
	initBucketInitializedFn   = data.BucketInitialized
	initNewPublicIDFn         = data.NewPublicID
	initInsertBucketRecordFn  = data.InsertBucketRecord
	initGetBucketIDFn         = data.GetBucketID
	initSetInitGitHashFn      = data.SetInitGitHash
	initWriteKiveConfFn       = bucket.WriteKiveConf
	initTxCommitFn            = initTxCommitDefault
	initFileChmodFn           = initFileChmodDefault
	initPemEncodeFn           = pem.Encode
	initFileCloseFn           = initFileCloseDefault
)

// Execute initializes a new bucket, or repairs an existing one.
func Execute() error {
	return ExecuteContext(context.Background())
}

// ExecuteContext initializes a bucket with cancellation checkpoints.
func ExecuteContext(ctx context.Context) error {
	preferred, err := initPreferredBucketIDFn()
	if err != nil {
		return err
	}
	return ExecuteWithBucketIDContext(ctx, preferred)
}

// ExecuteWithBucketID is like Execute but uses preferredID for a new bucket when non-empty.
func ExecuteWithBucketID(preferredID string) error {
	return ExecuteWithBucketIDContext(context.Background(), preferredID)
}

// ExecuteWithBucketIDContext initializes using preferredID with cancellation.
func ExecuteWithBucketIDContext(ctx context.Context, preferredID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureBucketDirectories(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	isNewDatabase := !initCatalogReadyFn()

	db, err := initOpenBucketStoreFn(false)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()
	return initCatalog(ctx, preferredID, db, isNewDatabase)
}

// ExecuteWithStore initializes the on-disk bucket tree and stamps catalog rows on db.
func ExecuteWithStore(ctx context.Context, preferredID string, db store.DB) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := ensureBucketDirectories(); err != nil {
		return err
	}
	return initCatalog(ctx, preferredID, db, false)
}

func initCatalog(ctx context.Context, preferredID string, db store.DB, isNewDatabase bool) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return bucket.DatabaseError(err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := initSchemaFn(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	bucketInitialized, err := initBucketInitializedFn(tx)
	if err != nil {
		return err
	}

	var bucketID string
	if isNewDatabase || !bucketInitialized {
		bucketID = strings.TrimSpace(preferredID)
		if bucketID == "" {
			id, err := initNewPublicIDFn()
			if err != nil {
				return err
			}
			bucketID = id
		} else if !data.IsPublicID(bucketID) {
			return fmt.Errorf("bucket id must be a 6-character [0-9a-z] id")
		}
		if err := initInsertBucketRecordFn(tx, bucketID); err != nil {
			return err
		}
		if err := ensureDefaultKiveConfig(); err != nil {
			return err
		}
	} else {
		bucketID, err = initGetBucketIDFn(tx)
		if err != nil {
			return err
		}
	}

	if err := initSetInitGitHashFn(tx, buildinfo.Hash()); err != nil {
		return err
	}

	if err := ensureWorkspaceFiles(); err != nil {
		return err
	}
	if err := ensureGitignore(); err != nil {
		return err
	}
	if err := ensureCA(ctx, bucketID); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := initEnsureEncryptionKeyFn(tx); err != nil {
		return err
	}
	if err := initTxCommitFn(tx); err != nil {
		return bucket.DatabaseError(err)
	}

	if !bucket.QuietCLIOutput() {
		if isNewDatabase || !bucketInitialized {
			fmt.Println("kive bucket initialized")
		}
	}
	return nil
}

func ensureBucketDirectories() error {
	// templates/ is optional (only `kive job create --template` reads it) and
	// tmp/ is scratch that commands create on demand and prune when done.
	dirs := []string{
		path.Join(bucket.Location, "data"),
		path.Join(bucket.Location, "workspace", "jobs"),
		path.Join(bucket.Location, "logs"),
	}
	for _, dir := range dirs {
		if err := initOSMkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create directory %s: %w", dir, err)
		}
	}
	if err := ensureSecureDirectory(bucket.SecretLocation, 0o700); err != nil {
		return fmt.Errorf("secure secrets directory: %w", err)
	}
	if err := initEnsureKnownHostsFn(); err != nil {
		return err
	}
	return nil
}

func ensureSecureDirectory(dir string, mode os.FileMode) error {
	info, err := initOSLstat(dir)
	if os.IsNotExist(err) {
		if err := initOSMkdirAll(dir, mode); err != nil {
			return err
		}
		info, err = initOSLstat(dir)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if err := initOSChmod(dir, mode); err != nil {
		return err
	}
	info, err = initOSLstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != mode.Perm() {
		return fmt.Errorf("%s permissions are %04o, want %04o", dir, info.Mode().Perm(), mode.Perm())
	}
	return nil
}

func ensureWorkspaceFiles() error {
	workersConf := path.Join(bucket.WorkspaceLocation, "workers.conf")
	if _, err := initOSStat(workersConf); os.IsNotExist(err) {
		if err := initOSWriteFile(workersConf, []byte(""), 0o644); err != nil {
			return fmt.Errorf("create workers.conf: %w", err)
		}
	}

	bucketConf := path.Join(bucket.WorkspaceLocation, "bucket.conf")
	if _, err := initOSStat(bucketConf); os.IsNotExist(err) {
		if err := initOSWriteFile(bucketConf, []byte(bucket.DefaultBucketConf()), 0o644); err != nil {
			return fmt.Errorf("create bucket.conf: %w", err)
		}
	}

	bucketJobsConf := path.Join(bucket.WorkspaceLocation, "bucket.jobs.conf")
	if _, err := initOSStat(bucketJobsConf); os.IsNotExist(err) {
		if err := initOSWriteFile(bucketJobsConf, []byte(bucket.DefaultBucketJobsConf()), 0o644); err != nil {
			return fmt.Errorf("create bucket.jobs.conf: %w", err)
		}
	}

	appsConf := path.Join(bucket.WorkspaceLocation, workspace.AppsConfName)
	if _, err := initOSStat(appsConf); os.IsNotExist(err) {
		if err := initOSWriteFile(appsConf, []byte(workspace.DefaultAppsConf()), 0o644); err != nil {
			return fmt.Errorf("create %s: %w", workspace.AppsConfName, err)
		}
	}
	return nil
}

const defaultGitignore = "data\nlogs\nsecrets\ntmp\n"

func ensureGitignore() error {
	gitignorePath := path.Join(bucket.Location, ".gitignore")
	if _, err := initOSStat(gitignorePath); os.IsNotExist(err) {
		if err := initOSWriteFile(gitignorePath, []byte(defaultGitignore), 0o644); err != nil {
			return fmt.Errorf("create .gitignore: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("stat .gitignore: %w", err)
	}
	return nil
}

func ensureDefaultKiveConfig() error {
	conf := bucket.KiveConf{
		UseSUDO:                   false,
		SSHUser:                   "agent",
		SSHKeyFile:                "worker.key",
		SSHPort:                   22,
		PortRange:                 "30000,39999",
		CertsTTL:                  60,
		CertsRenewalBuffer:        10,
		JobsProfile:               "",
		Timezone:                  bucket.DefaultTimezone,
		HealthPollIntervalSeconds: bucket.DefaultHealthPollIntervalSeconds,
	}
	if err := initWriteKiveConfFn(&conf); err != nil {
		return fmt.Errorf("write kive.conf: %w", err)
	}
	return nil
}

func ensureCA(ctx context.Context, bucketID string) error {
	caCertPath := path.Join(bucket.SecretLocation, "ca.crt")
	caKeyPath := path.Join(bucket.SecretLocation, "ca.key")
	_, certErr := initOSLstat(caCertPath)
	_, keyErr := initOSLstat(caKeyPath)
	certMissing := os.IsNotExist(certErr)
	keyMissing := os.IsNotExist(keyErr)
	if certMissing && keyMissing {
		if err := generateCA(ctx, bucket.SecretLocation, pkix.Name{CommonName: bucketID}, 10*365); err != nil {
			return err
		}
		return initEnsureCATrustFileFn()
	}
	if certMissing || keyMissing {
		return fmt.Errorf("bucket CA is incomplete: secrets must contain both ca.crt and ca.key")
	}
	if certErr != nil {
		return fmt.Errorf("stat ca.crt: %w", certErr)
	}
	if keyErr != nil {
		return fmt.Errorf("stat ca.key: %w", keyErr)
	}
	if err := secureExistingFile(caCertPath, 0o644); err != nil {
		return fmt.Errorf("secure ca.crt: %w", err)
	}
	if err := secureExistingFile(caKeyPath, 0o600); err != nil {
		return fmt.Errorf("secure ca.key: %w", err)
	}
	return initEnsureCATrustFileFn()
}

func secureExistingFile(filePath string, mode os.FileMode) error {
	info, err := initOSLstat(filePath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a regular file", filePath)
	}
	if err := initOSChmod(filePath, mode); err != nil {
		return err
	}
	info, err = initOSLstat(filePath)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != mode.Perm() {
		return fmt.Errorf("%s permissions are %04o, want %04o", filePath, info.Mode().Perm(), mode.Perm())
	}
	return nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func generateCA(ctx context.Context, secretsDir string, subject pkix.Name, ttlDays int) error {
	serialNumber, err := initRandIntFn(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}

	now := time.Now()
	template := x509.Certificate{
		SerialNumber:          serialNumber,
		Subject:               subject,
		NotBefore:             now,
		NotAfter:              now.Add(time.Duration(ttlDays) * 24 * time.Hour),
		IsCA:                  true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}

	random := contextReader{ctx: ctx, r: rand.Reader}
	privateKey, err := initGenerateRSAKeyFn(random, bucket.RSAKeyBits())
	if err != nil {
		return err
	}

	certBytes, err := initCreateCertificateFn(random, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return err
	}

	keyPath := path.Join(secretsDir, "ca.key")
	if err := writePEMExclusive(
		keyPath,
		0o600,
		&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)},
	); err != nil {
		return fmt.Errorf("create ca.key: %w", err)
	}

	certPath := path.Join(secretsDir, "ca.crt")
	if err := writePEMExclusive(certPath, 0o644, &pem.Block{Type: "CERTIFICATE", Bytes: certBytes}); err != nil {
		_ = initOSRemove(keyPath)
		return fmt.Errorf("create ca.crt: %w", err)
	}
	return nil
}

func writePEMExclusive(filePath string, mode os.FileMode, block *pem.Block) error {
	file, err := initOSOpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := initFileChmodFn(file, mode); err != nil {
		_ = initFileCloseFn(file)
		_ = initOSRemove(filePath)
		return err
	}
	if err := initPemEncodeFn(file, block); err != nil {
		_ = initFileCloseFn(file)
		_ = initOSRemove(filePath)
		return err
	}
	if err := initFileCloseFn(file); err != nil {
		_ = initOSRemove(filePath)
		return err
	}
	return nil
}
