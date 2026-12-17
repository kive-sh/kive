// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package worker

import (
	"fmt"

	"kive/bucket"
)

// RemoteCommandError reports a failed SSH command to a worker from the bucket container.
type RemoteCommandError struct {
	WorkerIP string
	Err      error
}

func (e *RemoteCommandError) Error() string {
	return fmt.Sprintf("worker %s: %v", e.WorkerIP, e.Err)
}

func (e *RemoteCommandError) Unwrap() error {
	return e.Err
}

func (e *RemoteCommandError) Is(target error) bool {
	return target == bucket.ErrRunCommand
}

func remoteError(workerIP string, err error) error {
	if err == nil {
		return nil
	}
	return &RemoteCommandError{WorkerIP: workerIP, Err: err}
}
