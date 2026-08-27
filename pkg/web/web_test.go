package web

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// allowAllDials swaps the SSRF guard for one that permits every address (so
// httptest servers on loopback are reachable) and restores it on cleanup.
func allowAllDials(t *testing.T) {
	t.Helper()
	prev := dialControl
	dialControl = func(network, address string) error { return nil }
	t.Cleanup(func() { dialControl = prev })
}

func TestFetchSizeCap(t *testing.T) {
	allowAllDials(t)
	ClearCache()

	// Serve far more than MaxFetchBytes of plain text.
	const served = MaxFetchBytes + (1 << 20) // cap + 1 MiB
	body := strings.Repeat("a", served)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	res, err := FetchURLContext(context.Background(), srv.URL, FetchOptions{Offset: 1, Limit: 1 << 30, UseCache: false})
	if err != nil {
		t.Fatalf("FetchURLContext: %v", err)
	}
	if len(res.Markdown) == 0 {
		t.Fatal("expected some content")
	}
	if len(res.Markdown) > MaxFetchBytes {
		t.Fatalf("body not capped: got %d bytes, cap is %d", len(res.Markdown), MaxFetchBytes)
	}
	if len(res.Markdown) >= served {
		t.Fatalf("body not truncated: got %d bytes, served %d", len(res.Markdown), served)
	}
}

func TestFetchContentTypeRejection(t *testing.T) {
	allowAllDials(t)
	ClearCache()

	cases := []struct {
		name        string
		contentType string
		wantErr     bool
	}{
		{"png rejected", "image/png", true},
		{"octet-stream rejected", "application/octet-stream", true},
		{"pdf rejected", "application/pdf", true},
		{"html allowed", "text/html; charset=utf-8", false},
		{"plain allowed", "text/plain", false},
		{"json allowed", "application/json", false},
		{"xml allowed", "application/xml", false},
		{"xhtml+xml allowed", "application/xhtml+xml", false},
		{"missing allowed", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ClearCache()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				} else {
					// Force an empty Content-Type by deleting the default sniffed one.
					w.Header()["Content-Type"] = nil
				}
				_, _ = io.WriteString(w, "<p>hello</p>")
			}))
			defer srv.Close()

			_, err := FetchURLContext(context.Background(), srv.URL, FetchOptions{Offset: 1, Limit: 100, UseCache: false})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for content-type %q", tc.contentType)
				}
				if !strings.Contains(err.Error(), "unsupported content type") {
					t.Fatalf("expected unsupported-content-type error, got: %v", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error for content-type %q: %v", tc.contentType, err)
			}
		})
	}
}

func TestBlockedIPReason(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true}, // link-local (cloud metadata)
		{"fe80::1", true},
		{"0.0.0.0", true},
		{"fc00::1", true}, // ULA / private v6
		{"8.8.8.8", false},
		{"1.1.1.1", false},
		{"93.184.216.34", false},
	}
	for _, tc := range cases {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("bad test IP %q", tc.ip)
		}
		got := blockedIPReason(ip) != ""
		if got != tc.blocked {
			t.Errorf("blockedIPReason(%s) blocked=%v, want %v", tc.ip, got, tc.blocked)
		}
	}
}

func TestSSRFGuardBlocksLoopback(t *testing.T) {
	ClearCache()
	// Default guard is in force: httptest binds to loopback, so the dial must
	// be refused before any request is sent.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "should never be served")
	}))
	defer srv.Close()

	_, err := FetchURLContext(context.Background(), srv.URL, FetchOptions{Offset: 1, Limit: 100, UseCache: false})
	if err == nil {
		t.Fatal("expected SSRF guard to block loopback dial")
	}
	if !strings.Contains(err.Error(), "SSRF guard") {
		t.Fatalf("expected SSRF guard error, got: %v", err)
	}
}

func TestSSRFGuardBlocksRedirectToInternal(t *testing.T) {
	ClearCache()
	// Override the guard so the loopback httptest hop is permitted, but
	// link-local (cloud metadata) is still refused. This exercises the
	// redirect path: the initial request succeeds, then the 302 target is
	// blocked when the transport dials it.
	prev := dialControl
	dialControl = func(network, address string) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			host = address
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsLinkLocalUnicast() || ip.IsPrivate()) {
			return fmt.Errorf("SSRF guard: blocked %s", ip)
		}
		return nil
	}
	t.Cleanup(func() { dialControl = prev })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
	}))
	defer srv.Close()

	_, err := FetchURLContext(context.Background(), srv.URL, FetchOptions{Offset: 1, Limit: 100, UseCache: false})
	if err == nil {
		t.Fatal("expected redirect to internal address to be blocked")
	}
	if !strings.Contains(err.Error(), "SSRF guard") {
		t.Fatalf("expected SSRF guard error on redirect, got: %v", err)
	}
}

func TestDecodeDDGResultURL(t *testing.T) {
	cases := []struct {
		name string
		href string
		want string
	}{
		{
			name: "simple encoded url with rut tracking",
			href: "//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com&rut=abc123",
			want: "https://example.com",
		},
		{
			name: "encoded ampersand in target query must survive",
			href: "//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.com%2Fpath%3Fa%3D1%26b%3D2&rut=deadbeef",
			want: "https://example.com/path?a=1&b=2",
		},
		{
			name: "no rut param",
			href: "//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fx",
			want: "https://example.org/x",
		},
		{
			name: "direct http href",
			href: "https://direct.example.com/page",
			want: "https://direct.example.com/page",
		},
		{
			name: "non-uddg non-http",
			href: "/relative/path",
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decodeDDGResultURL(tc.href)
			if got != tc.want {
				t.Errorf("decodeDDGResultURL(%q) = %q, want %q", tc.href, got, tc.want)
			}
		})
	}
}

func TestSearchToMarkdownNumberingHonorsOffset(t *testing.T) {
	results := &SearchResults{
		Results: []SearchResult{
			{Title: "First", URL: "https://a.example"},
			{Title: "Second", URL: "https://b.example"},
		},
		Offset:      30,
		SearchQuery: "q",
	}
	md := SearchToMarkdown(results)
	if !strings.Contains(md, "### 31. First") {
		t.Errorf("expected offset-based numbering '### 31. First', got:\n%s", md)
	}
	if !strings.Contains(md, "### 32. Second") {
		t.Errorf("expected offset-based numbering '### 32. Second', got:\n%s", md)
	}
	if !strings.Contains(md, "results 31-32") {
		t.Errorf("expected 'results 31-32' summary, got:\n%s", md)
	}
}

// TestCacheTTLRace exercises SetCacheTTL swapping the global cache while other
// goroutines read and write it. Run with `go test -race`.
func TestCacheTTLRace(t *testing.T) {
	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Writers/readers hammering the current cache.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", id)
			for {
				select {
				case <-stop:
					return
				default:
					globalCache().Set(key, "value")
					_, _ = globalCache().Get(key)
				}
			}
		}(i)
	}

	// Swappers replacing the whole cache under them.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					SetCacheTTL(5 * time.Minute)
					ClearCache()
				}
			}
		}()
	}

	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()

	// Restore default TTL for other tests.
	SetCacheTTL(DefaultCacheTTL)
}

// TestConvertHTMLToMarkdownTable pins the GFM table plugin. Without it every
// <table> is flattened into one run-on paragraph of cell text, which is how
// web_fetch used to mangle any documentation page containing a table.
func TestConvertHTMLToMarkdownTable(t *testing.T) {
	html := `<table>
<thead><tr><th>Flag</th><th>Meaning</th></tr></thead>
<tbody>
<tr><td>-v</td><td>verbose</td></tr>
<tr><td>-q</td><td>quiet</td></tr>
</tbody></table>`

	md, err := ConvertHTMLToMarkdown(html)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	for _, want := range []string{"| Flag", "| Meaning", "| -v", "verbose", "| -q", "quiet"} {
		if !strings.Contains(md, want) {
			t.Errorf("converted table missing %q\ngot:\n%s", want, md)
		}
	}
	// A header separator row is what makes it a table rather than a list of
	// pipe-prefixed lines.
	if !strings.Contains(md, "---") {
		t.Errorf("converted table has no header separator row\ngot:\n%s", md)
	}
}

// TestConvertHTMLToMarkdownPreservesIndentation pins the cleanMarkdown fix.
// Leading whitespace carries meaning in Markdown — code indentation inside a
// fence, nesting in a sub-list — and TrimSpace-ing every line destroyed both.
// A fetched Python page came back syntactically wrong.
func TestConvertHTMLToMarkdownPreservesIndentation(t *testing.T) {
	html := `<pre><code>def f(x):
    if x:
        return 1
    return 0
</code></pre>`

	md, err := ConvertHTMLToMarkdown(html)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	for _, want := range []string{"    if x:", "        return 1", "    return 0"} {
		if !strings.Contains(md, want) {
			t.Errorf("indentation lost: missing %q\ngot:\n%s", want, md)
		}
	}
}

// TestCleanMarkdownWhitespace covers what cleanMarkdown must still do: strip
// trailing whitespace, collapse blank runs to one, and trim the ends.
func TestCleanMarkdownWhitespace(t *testing.T) {
	in := "\n\n# Title   \n\n\n\nbody\t\n    indented\n\n\n"
	want := "# Title\n\nbody\n    indented"
	if got := cleanMarkdown(in); got != want {
		t.Errorf("cleanMarkdown() =\n%q\nwant\n%q", got, want)
	}
}

// TestConvertHTMLToMarkdownDoesNotEscapeTildes pins the decision to leave the
// strikethrough plugin out: it escapes every tilde in the document, which
// mangles the far more common uses — approximations ("~5ms") and home-relative
// paths ("~/.llamington").
func TestConvertHTMLToMarkdownDoesNotEscapeTildes(t *testing.T) {
	md, err := ConvertHTMLToMarkdown(`<p>Takes ~5ms; config lives in ~/.llamington/config.json</p>`)
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if strings.Contains(md, `\~`) {
		t.Errorf("tildes were escaped: %q", md)
	}
	for _, want := range []string{"~5ms", "~/.llamington/config.json"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing %q in %q", want, md)
		}
	}
}
