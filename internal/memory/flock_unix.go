//go:build !windows

package memory

import (
	"os"
	"syscall"
)

// lockFile takes an exclusive advisory lock on the open file, returning a
// release func. Used by flockIndex for cross-process coordination on the
// memory sidecar.
func lockFile(f *os.File) (func(), error) {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	}, nil
}
