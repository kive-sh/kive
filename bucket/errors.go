// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package bucket

import (
	"errors"
	"fmt"
)

var (
	ErrInvalidWorkersConf               = errors.New("invalid workers.conf")
	ErrInvalidManifest                  = errors.New("invalid job.conf")
	ErrInvalidJobVars                   = errors.New("invalid vars.conf")
	ErrInvalidKiveConf                  = errors.New("invalid kive.conf")
	ErrInvalidBucketConf                = errors.New("invalid bucket.conf")
	ErrUnexpectedError                  = errors.New("unexpected error")
	ErrKeyNotFound                      = errors.New("key not found")
	ErrNotInitialized                   = errors.New("kive is not initialized")
	ErrSchemaIncompatible               = errors.New("incompatible database schema")
	ErrDatabase                         = errors.New("database error")
	ErrNotFound                         = errors.New("not found")
	ErrPortCollision                    = errors.New("port collision")
	ErrPortKeyFormat                    = errors.New("invalid port key format")
	ErrInvalidPortRange                 = errors.New("invalid port range in config")
	ErrPortRangeExhausted               = errors.New("port range exhausted")
	ErrInvalidManifestPort              = errors.New("invalid manifest port declaration")
	ErrInvalidHookConfiguration         = errors.New("invalid hook configuration")
	ErrInvalidHookDemand                = errors.New("invalid hook demand")
	ErrInvalidUpgradeAfter              = errors.New("invalid upgrade_after")
	ErrHookDemandVersionMismatch        = errors.New("hook demand version mismatch")
	ErrInvalidJobVersion                = errors.New("invalid job version")
	ErrInvalidVersionSpecifier          = errors.New("invalid version specifier")
	ErrBackwardCompatibility            = errors.New("backward compatibility check failed")
	ErrVersionRollbackNotAllowed        = errors.New("version rollback is not allowed")
	ErrCircularHookDependency           = errors.New("circular hook dependency")
	ErrHookFileNotFound                 = errors.New("hook file not found")
	ErrInvalidJob                       = errors.New("invalid job")
	ErrInvalidJobName                   = errors.New("invalid job name")
	ErrInsufficientResource             = errors.New("insufficient resource")
	ErrInsufficientAllocations          = errors.New("missing allocations")
	ErrHealthCheckFailed                = errors.New("health check failed")
	ErrUnsupportedResourceConfiguration = errors.New("unsupported resource configuration")
	ErrRunCommand                       = errors.New("run command failed")
	ErrHookFailed                       = errors.New("hook failed")
	ErrWorkerPrerequisites              = errors.New("worker prerequisites not met")
	ErrHostPrerequisites                = errors.New("host prerequisites not met")
	ErrBucketBusy                       = errors.New("bucket busy: another kive operation is in progress")
	ErrReleaseMissing                   = errors.New("data/kive is missing; run kive build")
)

func KeyNotFoundError(namespace, key string) error {
	return fmt.Errorf("%w: namespace %s, key %s", ErrKeyNotFound, namespace, key)
}

func DatabaseError(err error) error {
	return fmt.Errorf("%w: %w", ErrDatabase, err)
}

func UnexpectedError(err error) error {
	return fmt.Errorf("%w: %w", ErrUnexpectedError, err)
}

func NotFoundError(domain string) error {
	return fmt.Errorf("%w: %s", ErrNotFound, domain)
}
