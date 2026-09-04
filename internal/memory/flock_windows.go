//go:build windows

package memory

import "os"

// lockFile takes an exclusive advisory lock on the open file, returning a
// release func. On Windows this implementation is a no-op that reports
// success: Go's syscall package (as vendored for this build) exposes no
// LockFileEx, and pulling in golang.org/x/sys for a best-effort
// cross-process guard is not worth a new dependency. flockIndex's caller
// degrades gracefully — the in-process OpenShared single-manager guarantee
// still holds everywhere; only the two-processes-on-one-project edge keeps
// its previous last-write-wins behaviour on Windows.
func lockFile(f *os.File) (func(), error) {
	_ = f // file intentionally left open by caller; nothing to lock here
	return func() {}, nil
}
