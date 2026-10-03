// Package remote is the hub behind Llamington Remote: a phone acting as a
// second screen and keyboard for the session running in the terminal.
//
// The hub lives inside the llamington process. It receives a tee of every
// frame the client reads from the agent, holds a short ring of them for
// late-joining phones, serves the phone's web app, and hands phone input back
// to the TUI model through callbacks. The TUI model stays the single owner of
// session state: the hub never talks to the agent itself.
//
// See docs/remote-design (the published design) for the protocol.
package remote

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

// Config is the user-facing switch and address, kept in the main config file.
// The secret lives in its own file (see Secrets) so the main config can stay
// world-readable the way it is today.
type Config struct {
	// Enabled starts the hub with the TUI. /remote can also start and stop it
	// at runtime.
	Enabled bool `json:"enabled,omitempty" yaml:"enabled"`

	// Listen is the address the hub binds. Default 127.0.0.1:7788, which is
	// what `tailscale serve` fronts. A tailnet address (100.64.0.0/10) is
	// also accepted without TLS, since WireGuard already encrypts it.
	Listen string `json:"listen,omitempty" yaml:"listen"`

	// PublicURL is the origin the phone uses, e.g.
	// https://ninjakittylx.tailf28bf8.ts.net when tailscale serve fronts the
	// hub. It is what the pairing QR encodes. Empty means derive it from
	// Listen, which only works when the phone can reach that address.
	PublicURL string `json:"publicUrl,omitempty" yaml:"publicUrl"`

	// AllowInsecure lets the hub bind a non-loopback, non-tailnet address
	// without TLS in front of it. Off by default: on an ordinary LAN the
	// token would travel in the clear.
	AllowInsecure bool `json:"allowInsecure,omitempty" yaml:"allowInsecure"`
}

// DefaultListen is where the hub binds when Listen is empty.
const DefaultListen = "127.0.0.1:7788"

// ListenAddr returns the configured address or the default.
func (c *Config) ListenAddr() string {
	if c == nil || c.Listen == "" {
		return DefaultListen
	}
	return c.Listen
}

// Origin returns the URL the phone should open, without a path: PublicURL
// when set, otherwise http://<listen>.
func (c *Config) Origin() string {
	if c != nil && c.PublicURL != "" {
		return strings.TrimRight(c.PublicURL, "/")
	}
	return "http://" + c.ListenAddr()
}

// Secrets is the per-install secret material, stored with mode 0600 in its
// own file. Push subscriptions and VAPID keys join it in v2.
type Secrets struct {
	Token    string    `json:"token"`
	PairedAt time.Time `json:"pairedAt,omitempty"`

	// VAPID signs Web Push requests; generated with the token.
	VAPID *VAPIDKeys `json:"vapid,omitempty"`
	// PushSubscriptions are the phones that turned notifications on.
	PushSubscriptions []PushSubscription `json:"pushSubscriptions,omitempty"`
}

// ensureVAPID generates signing keys when the file predates push.
func (s *Secrets) ensureVAPID() (changed bool, err error) {
	if s.VAPID != nil && s.VAPID.Public != "" && s.VAPID.Private != "" {
		return false, nil
	}
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return false, fmt.Errorf("remote: generating VAPID keys: %w", err)
	}
	s.VAPID = &VAPIDKeys{Public: pub, Private: priv}
	return true, nil
}

// DefaultSecretsPath is ~/.llamington/remote.json.
func DefaultSecretsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "remote.json"
	}
	return filepath.Join(home, ".llamington", "remote.json")
}

// LoadOrCreateSecrets reads the secrets file, creating it with a fresh token
// when it does not exist. A readable file with a bad mode is tightened.
func LoadOrCreateSecrets(path string) (*Secrets, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		var s Secrets
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("remote secrets %s: %w", path, err)
		}
		changed := false
		if s.Token == "" {
			s.Token = newToken()
			changed = true
		}
		if c, err := s.ensureVAPID(); err != nil {
			return nil, err
		} else if c {
			changed = true
		}
		if changed {
			if err := s.Save(path); err != nil {
				return nil, err
			}
		}
		if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
			_ = os.Chmod(path, 0o600)
		}
		return &s, nil
	case errors.Is(err, os.ErrNotExist):
		s := &Secrets{Token: newToken(), PairedAt: time.Now()}
		if _, err := s.ensureVAPID(); err != nil {
			return nil, err
		}
		if err := s.Save(path); err != nil {
			return nil, err
		}
		return s, nil
	default:
		return nil, fmt.Errorf("remote secrets %s: %w", path, err)
	}
}

// Save writes the secrets with mode 0600, creating the directory if needed.
func (s *Secrets) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	// Write then rename so a crash cannot leave a half-written secret.
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Rotate replaces the token and forgets every push subscription: the phones
// that held them must pair again. The VAPID keys stay, so a re-paired phone
// can keep its browser-side subscription.
func (s *Secrets) Rotate(path string) error {
	s.Token = newToken()
	s.PairedAt = time.Now()
	s.PushSubscriptions = nil
	return s.Save(path)
}

// newToken returns 32 random bytes, base64url without padding.
func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("remote: crypto/rand failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// PairURL is what the pairing QR encodes: the phone app's path with the token
// in the fragment, which browsers never send to the server and which the app
// strips from the address bar once stored.
func PairURL(origin, token string) string {
	return strings.TrimRight(origin, "/") + "/remote#pair=" + token
}

// Transport policy: where the hub may listen without TLS in front.

// bindAllowed reports whether the hub may bind addr given the insecure
// override. Loopback and tailnet addresses are always fine; anything else
// needs AllowInsecure, and the returned reason explains the refusal.
func bindAllowed(addr string, allowInsecure bool) (bool, string) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, "listen address must be host:port"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		if allowInsecure {
			return true, ""
		}
		return false, "binding every interface sends the pairing token in the clear; set remote.allowInsecure to do it anyway"
	}
	if host == "localhost" {
		return true, ""
	}
	ip := net.ParseIP(host)
	if ip == nil {
		if allowInsecure {
			return true, ""
		}
		return false, "a hostname bind needs remote.allowInsecure; use the loopback or tailnet address instead"
	}
	if ip.IsLoopback() || isTailnet(ip) || allowInsecure {
		return true, ""
	}
	return false, "that address is on an ordinary network; put tailscale serve in front and bind 127.0.0.1, or set remote.allowInsecure"
}

var (
	tailnetV4 = mustCIDR("100.64.0.0/10")
	tailnetV6 = mustCIDR("fd7a:115c:a1e0::/48")
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// isTailnet reports whether ip is in Tailscale's address ranges, where the
// wire is already encrypted by WireGuard.
func isTailnet(ip net.IP) bool {
	return tailnetV4.Contains(ip) || tailnetV6.Contains(ip)
}

// sameHost reports whether a browser Origin header names the host this
// request arrived at, ignoring ports: a phone that loaded the app from the
// hub's own origin is the only legitimate socket opener.
func sameHost(origin, requestHost string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(hostOnly(u.Host), hostOnly(requestHost))
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return h
	}
	return strings.Trim(hostport, "[]")
}

func isLocalhost(host string) bool {
	h := hostOnly(host)
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
