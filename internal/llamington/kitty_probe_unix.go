//go:build linux || darwin

package llamington

import (
	"log/slog"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// readKittyReplies reads terminal replies until the DA sentinel, the timeout,
// or EOF. Real ttys don't support SetReadDeadline (os.File reports "file type
// does not support deadline"), so poll the fd and read only when it is ready.
func readKittyReplies(in *os.File, timeout time.Duration) []byte {
	fd := int(in.Fd())
	if err := unix.SetNonblock(fd, true); err != nil {
		slog.Debug("kitty probe: set nonblock failed", "error", err)
		return nil
	}
	defer func() { _ = unix.SetNonblock(fd, false) }()

	deadline := time.Now().Add(timeout)
	var buf []byte
	tmp := make([]byte, 512)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		ms := int(remaining/time.Millisecond) + 1
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, ms)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			slog.Debug("kitty probe: poll failed", "error", err)
			break
		}
		if n == 0 {
			break
		}
		nr, err := in.Read(tmp)
		if nr > 0 {
			buf = append(buf, tmp[:nr]...)
			if hasDeviceAttributesReply(buf) {
				break
			}
		}
		if err != nil {
			break
		}
	}
	return buf
}
