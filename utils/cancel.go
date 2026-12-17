// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package utils

import (
	"context"
	"errors"
	"fmt"
)

// IsContextErr reports whether err is (or wraps) a context cancellation or deadline.
func IsContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// CancelResult returns ctxErr, keeping failures that happened before the
// cancel visible. errors.Is(result, ctxErr) stays true.
func CancelResult(ctxErr, failures error) error {
	if failures == nil {
		return ctxErr
	}
	return fmt.Errorf("%w\n%w", ctxErr, failures)
}

// NonContextErrors drops nil and context errors from errs.
func NonContextErrors(errs []error) []error {
	var out []error
	for _, err := range errs {
		if err != nil && !IsContextErr(err) {
			out = append(out, err)
		}
	}
	return out
}
