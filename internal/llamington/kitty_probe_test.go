package llamington

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestParseKittyProbeSupported(t *testing.T) {
	reply := []byte("\x1b_Gi=31;OK\x1b\\" +
		"\x1b_Gi=32;e=T,U=1\x1b\\" +
		"\x1b[?1;2c")
	got := parseKittyProbe(reply, false)
	if !got.Known || !got.Graphics || !got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known graphics + placeholders", got)
	}
}

func TestParseKittyProbeFeatureOK(t *testing.T) {
	// Some implementations (Rex) answer the feature query with a bare OK
	// instead of echoing every supported key.
	reply := []byte("\x1b_Gi=31;OK\x1b\\" +
		"\x1b_Gi=32;OK\x1b\\" +
		"\x1b[?1;2c")
	got := parseKittyProbe(reply, false)
	if !got.Known || !got.Graphics || !got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known graphics + placeholders", got)
	}
}
func TestParseKittyProbeOldGraphicsProtocol(t *testing.T) {
	// Terminals before feature queries answer the basic query and DA, but not
	// e=T. They still predate our placeholder support, so stay optimistic.
	reply := []byte("\x1b_Gi=31;OK\x1b\\\x1b[?1;2c")
	got := parseKittyProbe(reply, false)
	if !got.Known || !got.Graphics || !got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known graphics + optimistic placeholders", got)
	}
}

func TestParseKittyProbeNoPlaceholders(t *testing.T) {
	reply := []byte("\x1b_Gi=31;OK\x1b\\" +
		"\x1b_Gi=32;e=T\x1b\\" +
		"\x1b[?1;2c")
	got := parseKittyProbe(reply, false)
	if !got.Known || !got.Graphics {
		t.Fatalf("support = %+v, want known graphics", got)
	}
	if got.UnicodePlaceholders {
		t.Fatal("feature reply without U=1 must not enable placeholders")
	}
}

func TestParseKittyProbeUnsupported(t *testing.T) {
	got := parseKittyProbe([]byte("\x1b[?1;2c"), false)
	if !got.Known || got.Graphics || got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known no-graphics", got)
	}

	// In tmux the DA reply may be tmux's own, so without a graphics reply the
	// result is inconclusive and the env fallback remains in charge.
	tmux := parseKittyProbe([]byte("\x1b[?1;2c"), true)
	if tmux.Known {
		t.Fatalf("tmux DA-only reply should be inconclusive, got %+v", tmux)
	}
}

func TestKittyImagesWantedUsesProbe(t *testing.T) {
	withTerminalOutput(t)
	t.Setenv(ImagesEnv, "")
	t.Cleanup(ResetKittySupport)

	SetKittySupport(KittySupport{Known: true, Graphics: true, UnicodePlaceholders: true})
	if !kittyImagesWanted() {
		t.Fatal("probe with placeholders should enable kitty images")
	}

	SetKittySupport(KittySupport{Known: true, Graphics: true, UnicodePlaceholders: false})
	if kittyImagesWanted() {
		t.Fatal("probe without placeholders must fall back to blocks")
	}

	SetKittySupport(KittySupport{Known: true})
	if kittyImagesWanted() {
		t.Fatal("probe without graphics must fall back to blocks")
	}
}

func TestProbeKittyGraphicsPTY(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	t.Setenv("TMUX", "")

	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		n, err := master.Read(buf)
		if err != nil {
			errCh <- err
			return
		}
		if !bytes.Contains(buf[:n], []byte("a=q")) {
			errCh <- fmt.Errorf("query not received: %q", buf[:n])
			return
		}
		// Fragment the replies to exercise stream reassembly.
		_, _ = master.Write([]byte("\x1b_Gi=31;OK\x1b\\"))
		time.Sleep(5 * time.Millisecond)
		_, _ = master.Write([]byte("\x1b_Gi=32;e=T,U=1\x1b\\"))
		_, _ = master.Write([]byte("\x1b[?1;2c"))
		errCh <- nil
	}()

	got := ProbeKittyGraphics(slave, slave, 500*time.Millisecond)
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
	if !got.Known || !got.Graphics || !got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known graphics + placeholders", got)
	}
}

func TestProbeKittyGraphicsPTYUnsupported(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	t.Setenv("TMUX", "")

	go func() {
		buf := make([]byte, 4096)
		_, _ = master.Read(buf)
		_, _ = master.Write([]byte("\x1b[?1;2c"))
	}()

	got := ProbeKittyGraphics(slave, slave, 500*time.Millisecond)
	if !got.Known || got.Graphics || got.UnicodePlaceholders {
		t.Fatalf("support = %+v, want known no-graphics", got)
	}
}
