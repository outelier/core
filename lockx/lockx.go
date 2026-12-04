// Package lockx provides nonblocking, exclusive advisory file leases.
//
// The lease assumes a tool-owned, stable lock-file path and its containing
// directory. On Unix, flock cannot prevent another actor from unlinking or
// replacing that path; lockx never unlinks it and the kernel releases the
// lease when its descriptor is closed or the process exits.
package lockx

import (
	"errors"
	"io"
)

// ErrHeld reports that another process currently owns the lease.
var ErrHeld = errors.New("lock is held")

// Acquire cleans path, opens or creates its final component without following
// a final symlink, and takes a nonblocking exclusive advisory lease. Empty,
// directory, nonregular, and final-reparse/symlink paths are rejected. The
// lock file remains on disk after Close; the kernel releases the lease when
// the owning process exits.
func Acquire(path string) (io.Closer, error) {
	closer, err := acquire(path)
	if err != nil {
		return nil, err
	}
	return closer, nil
}
