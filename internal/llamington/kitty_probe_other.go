//go:build !linux && !darwin

package llamington

import (
	"os"
	"time"
)

// readKittyReplies is a no-op on platforms without a Unix poll-based tty read.
// The probe reports no result and callers fall back to environment detection.
func readKittyReplies(in *os.File, timeout time.Duration) []byte {
	return nil
}
