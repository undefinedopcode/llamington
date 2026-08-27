// Package web provides utilities for fetching, searching, and converting web content.
package web

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"github.com/PuerkitoBio/goquery"
)

// DefaultCacheTTL is the default time-to-live for cached pages (15 minutes)
const DefaultCacheTTL = 15 * time.Minute

// DefaultLimit is the default maximum lines to return
const DefaultLimit = 2000

// SearchDefaultLimit is the default number of search results
const SearchDefaultLimit = 10

// CacheEntry holds a cached page and its expiration time
type CacheEntry struct {
	Markdown   string
	Expiration time.Time
}

// URLCache is an in-memory cache for fetched URLs
type URLCache struct {
	mu    sync.RWMutex
	items map[string]CacheEntry
	ttl   time.Duration
}

// NewURLCache creates a new URL cache with the specified TTL
func NewURLCache(ttl time.Duration) *URLCache {
	return &URLCache{
		items: make(map[string]CacheEntry),
		ttl:   ttl,
	}
}

// Get retrieves a cached URL if it exists and hasn't expired
func (c *URLCache) Get(url string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entry, ok := c.items[url]
	if !ok {
		return "", false
	}

	if time.Now().After(entry.Expiration) {
		return "", false
	}

	return entry.Markdown, true
}

// Set stores a URL in the cache
func (c *URLCache) Set(url, markdown string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.items[url] = CacheEntry{
		Markdown:   markdown,
		Expiration: time.Now().Add(c.ttl),
	}
}

// Clear removes all entries from the cache
func (c *URLCache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.items = make(map[string]CacheEntry)
}

// globalCachePtr holds the process-wide cache behind an atomic pointer so that
// SetCacheTTL can swap it out without racing concurrent Get/Set callers.
var globalCachePtr atomic.Pointer[URLCache]

func init() {
	globalCachePtr.Store(NewURLCache(DefaultCacheTTL))
}

// globalCache returns the current process-wide cache.
func globalCache() *URLCache {
	return globalCachePtr.Load()
}

// SetCacheTTL replaces the global cache with a fresh one using the given TTL.
// The swap is atomic, so it is safe to call while other goroutines are reading
// from or writing to the cache.
func SetCacheTTL(ttl time.Duration) {
	globalCachePtr.Store(NewURLCache(ttl))
}

// Fetch limits.
const (
	// FetchTimeout bounds a single web_fetch, including redirects and body read.
	FetchTimeout = 30 * time.Second
	// MaxFetchBytes caps how much of a response body is read into memory (3 MiB).
	MaxFetchBytes = 3 << 20
)

// fetchUserAgent is sent with fetch requests so origins that reject empty
// user agents still serve content.
const fetchUserAgent = "Mozilla/5.0 (compatible; ollama-acp/0.1; +https://github.com/undefinedopcode/ollama-acp)"

// dialControl is the SSRF guard invoked by the fetch transport for every
// connection attempt, including each redirect hop. It receives the concrete
// resolved address (post-DNS) the dialer is about to connect to, so a public
// URL that 3xx-redirects to an internal address is still blocked. Tests may
// override it to permit loopback (httptest) or to narrow what is blocked.
var dialControl = defaultDialControl

// defaultDialControl rejects dials to loopback, private, link-local, and
// unspecified addresses.
func defaultDialControl(network, address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// The Dialer's Control hook always receives a resolved IP literal; if
		// somehow not, fail open rather than block legitimate traffic.
		return nil
	}
	if reason := blockedIPReason(ip); reason != "" {
		return fmt.Errorf("SSRF guard: refusing to connect to %s (%s)", ip, reason)
	}
	return nil
}

// blockedIPReason returns a non-empty reason if the IP is not a public,
// routable destination and should not be dialed by web_fetch.
func blockedIPReason(ip net.IP) string {
	switch {
	case ip.IsLoopback():
		return "loopback address"
	case ip.IsUnspecified():
		return "unspecified address"
	case ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast():
		return "link-local address"
	case ip.IsPrivate():
		return "private address"
	}
	return ""
}

// fetchClient is the shared HTTP client used for web_fetch. It enforces the
// overall timeout and routes every dial through the SSRF guard.
var fetchClient = &http.Client{
	Timeout: FetchTimeout,
	Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				return dialControl(network, address)
			},
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: FetchTimeout,
		ForceAttemptHTTP2:     true,
	},
}

// allowedFetchContentType reports whether a response Content-Type header names
// a text-like format web_fetch knows how to convert. It accepts text/*,
// application/json, application/xml, and any subtype with a +json or +xml
// suffix (e.g. application/xhtml+xml, application/atom+xml).
func allowedFetchContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json", "application/xml":
		return true
	}
	return strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml")
}

// FetchOptions contains options for fetching a URL
type FetchOptions struct {
	// Offset is the 1-based line number to start from (default: 1)
	Offset int
	// Limit is the maximum number of lines to return (default: 2000)
	Limit int
	// UseCache whether to use the global cache (default: true)
	UseCache bool
	// CacheTTL sets a custom cache TTL for this fetch
	CacheTTL time.Duration
}

// DefaultFetchOptions returns the default fetch options
func DefaultFetchOptions() FetchOptions {
	return FetchOptions{
		Offset:   1,
		Limit:    DefaultLimit,
		UseCache: true,
	}
}

// FetchResult contains the result of a fetch operation
type FetchResult struct {
	// Markdown is the converted content
	Markdown string
	// TotalLines is the total number of lines in the full document
	TotalLines int
	// Truncated indicates if the content was truncated
	Truncated bool
	// Cached indicates if the result was served from cache
	Cached bool
}

// FetchURL fetches a URL and converts its HTML content to Markdown.
//
// It uses a 15-minute cache by default. Use options to control caching
// and to specify offset/limit for pagination.
//
// FetchURL uses a background context; prefer FetchURLContext to plumb the
// caller's context (for cancellation/deadlines) through the request.
func FetchURL(rawURL string, opts ...FetchOptions) (*FetchResult, error) {
	return FetchURLContext(context.Background(), rawURL, opts...)
}

// FetchURLContext fetches a URL and converts its HTML content to Markdown,
// using the supplied context for cancellation and deadlines.
//
// It enforces a request timeout, an SSRF guard on the resolved (post-redirect)
// address, a response-body size cap (MaxFetchBytes), and a content-type
// allowlist. Unsupported content types return an error rather than being fed
// to the HTML-to-Markdown converter.
func FetchURLContext(ctx context.Context, rawURL string, opts ...FetchOptions) (*FetchResult, error) {
	options := DefaultFetchOptions()
	if len(opts) > 0 {
		options = opts[0]
	}

	// Check cache first
	if options.UseCache {
		if cached, ok := globalCache().Get(rawURL); ok {
			result := applyOffsetLimit(cached, options.Offset, options.Limit)
			result.Cached = true
			return result, nil
		}
	}

	// Build the request with the caller's context.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("User-Agent", fetchUserAgent)

	// Fetch the URL through the guarded, timeout-bounded client.
	resp, err := fetchClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch URL: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP error: %s", resp.Status)
	}

	// Reject content types we cannot meaningfully convert (images, archives,
	// binaries). A missing header is allowed and treated as text.
	if ct := resp.Header.Get("Content-Type"); ct != "" && !allowedFetchContentType(ct) {
		return nil, fmt.Errorf("unsupported content type: %q (web_fetch supports HTML, plain text, JSON, and XML)", ct)
	}

	// Read the body, capped to MaxFetchBytes.
	html, err := io.ReadAll(io.LimitReader(resp.Body, MaxFetchBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	// Convert to markdown
	markdown, err := ConvertHTMLToMarkdown(string(html))
	if err != nil {
		return nil, fmt.Errorf("failed to convert HTML to markdown: %w", err)
	}

	// Cache the result
	if options.UseCache {
		globalCache().Set(rawURL, markdown)
	}

	// Apply offset/limit
	result := applyOffsetLimit(markdown, options.Offset, options.Limit)
	return result, nil
}

// applyOffsetLimit applies offset and limit to markdown content
func applyOffsetLimit(markdown string, offset, limit int) *FetchResult {
	lines := strings.Split(markdown, "\n")
	totalLines := len(lines)

	// Adjust offset to be 1-based
	if offset < 1 {
		offset = 1
	}

	// Calculate start and end indices (0-based, offset converts to 0-based)
	startIdx := offset - 1
	if startIdx >= totalLines {
		return &FetchResult{
			Markdown:   "",
			TotalLines: totalLines,
			Truncated:  false,
			Cached:     false,
		}
	}

	// Calculate end index
	endIdx := startIdx + limit
	if endIdx > totalLines {
		endIdx = totalLines
	}

	// Extract the requested slice
	selectedLines := lines[startIdx:endIdx]
	resultMarkdown := strings.Join(selectedLines, "\n")

	// Determine if truncated
	truncated := endIdx < totalLines

	return &FetchResult{
		Markdown:   resultMarkdown,
		TotalLines: totalLines,
		Truncated:  truncated,
		Cached:     false,
	}
}

// FetchURLSimple is a convenience function that matches the old signature
// for simple use cases without options
func FetchURLSimple(rawURL string) (string, error) {
	result, err := FetchURL(rawURL)
	if err != nil {
		return "", err
	}
	return result.Markdown, nil
}

// SearchResult represents a single search result
type SearchResult struct {
	Title   string
	URL     string
	Snippet string
}

// SearchResults contains the results of a search
type SearchResults struct {
	Results     []SearchResult
	Total       int
	Offset      int
	SearchQuery string
}

// decodeDDGResultURL extracts the real target URL from a DuckDuckGo HTML
// redirect href of the form //duckduckgo.com/l/?uddg=<encoded>&rut=<hash>.
//
// It strips the trailing &rut=... tracking parameter from the ENCODED value
// before percent-decoding. Decoding first would turn an encoded %26 inside the
// target's own query string into a literal & and then split the URL there,
// silently dropping everything after the first query parameter.
func decodeDDGResultURL(href string) string {
	if strings.Contains(href, "uddg=") {
		parts := strings.SplitN(href, "uddg=", 2)
		encoded := parts[1]
		// Cut DuckDuckGo's own trailing parameters (e.g. &rut=...) off the
		// still-encoded value; the target URL's own separators are percent
		// encoded, so the first literal '&' can only be DDG's boundary.
		if idx := strings.IndexByte(encoded, '&'); idx >= 0 {
			encoded = encoded[:idx]
		}
		if decoded, err := url.QueryUnescape(encoded); err == nil {
			return decoded
		}
		return encoded
	}
	if strings.HasPrefix(href, "http") {
		return href
	}
	return ""
}

// Search performs a web search using DuckDuckGo and returns results in markdown format.
//
// The query parameter is the search query string.
// Offset specifies the starting result (0-indexed).
// Limit specifies the maximum number of results to return (default: 10).
func Search(query string, offset int, limit int) (*SearchResults, error) {
	if limit <= 0 {
		limit = SearchDefaultLimit
	}

	// Build the DuckDuckGo search URL. Using the HTML version for easier
	// parsing. DuckDuckGo's HTML endpoint paginates via the `s=` parameter
	// (the number of results to skip), so pass the offset through for real
	// pagination instead of re-returning the same first page renumbered.
	params := url.Values{}
	params.Set("q", query)
	if offset > 0 {
		params.Set("s", strconv.Itoa(offset))
	}
	searchURL := "https://html.duckduckgo.com/html/?" + params.Encode()

	// Create request with user agent
	req, err := http.NewRequest("GET", searchURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36")

	// Make request
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to perform search: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search failed with status: %s", resp.Status)
	}

	// Parse HTML with goquery
	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse search results: %w", err)
	}

	// Extract results
	var results []SearchResult

	// Find result elements - DuckDuckGo HTML version uses .result class
	doc.Find(".result").EachWithBreak(func(i int, s *goquery.Selection) bool {
		// Skip if we've reached the limit
		if len(results) >= limit {
			return false
		}

		// Find title - the result__a link contains the title
		titleSel := s.Find(".result__a")
		title := titleSel.Text()
		resultURL := ""

		// Extract URL from the href attribute
		if href, ok := titleSel.Attr("href"); ok {
			resultURL = decodeDDGResultURL(href)
		}

		// Find snippet
		snippet := s.Find(".result__snippet").Text()

		// If we have at least a title, add the result
		if title != "" {
			results = append(results, SearchResult{
				Title:   strings.TrimSpace(title),
				URL:     strings.TrimSpace(resultURL),
				Snippet: strings.TrimSpace(snippet),
			})
		}

		return true
	})

	// If no results found with .result class, try alternative selectors
	if len(results) == 0 {
		doc.Find(".web-result").EachWithBreak(func(i int, s *goquery.Selection) bool {
			if len(results) >= limit {
				return false
			}

			title := s.Find(".result-title").Text()
			snippet := s.Find(".result-snippet").Text()

			var resultURL string
			if href, ok := s.Find("a").First().Attr("href"); ok {
				resultURL = decodeDDGResultURL(href)
			}

			if title != "" {
				results = append(results, SearchResult{
					Title:   strings.TrimSpace(title),
					URL:     strings.TrimSpace(resultURL),
					Snippet: strings.TrimSpace(snippet),
				})
			}
			return true
		})
	}

	// Calculate total (approximate)
	total := offset + len(results)
	if len(results) == limit {
		// Assume more results exist if we hit the limit
		total = offset + limit + 1 // placeholder for "more"
	}

	return &SearchResults{
		Results:     results,
		Total:       total,
		Offset:      offset,
		SearchQuery: query,
	}, nil
}

// SearchToMarkdown converts search results to a markdown formatted string
func SearchToMarkdown(results *SearchResults) string {
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("## Search Results for: %s\n\n", results.SearchQuery))

	if len(results.Results) == 0 {
		sb.WriteString("No results found.\n")
		return sb.String()
	}

	for i, r := range results.Results {
		// Calculate result number (1-based)
		resultNum := results.Offset + i + 1
		sb.WriteString(fmt.Sprintf("### %d. %s\n", resultNum, r.Title))
		sb.WriteString(fmt.Sprintf("- URL: %s\n", r.URL))
		if r.Snippet != "" {
			sb.WriteString(fmt.Sprintf("- %s\n", r.Snippet))
		}
		sb.WriteString("\n")
	}

	sb.WriteString(fmt.Sprintf("---\n"))
	sb.WriteString(fmt.Sprintf("*Showing %d results (results %d-%d)*",
		len(results.Results), results.Offset+1, results.Offset+len(results.Results)))

	return sb.String()
}

// ConvertHTMLToMarkdown converts HTML string to Markdown.
func ConvertHTMLToMarkdown(html string) (string, error) {
	// Create a converter with plugins.
	//
	// The table plugin is separate from commonmark (a GFM extension, not core
	// Markdown) and must be registered explicitly. Without it every <table> is
	// flattened into a single run-on paragraph of cell text — unreadable, and
	// common enough in real documentation pages to matter.
	//
	// The sibling strikethrough plugin is deliberately NOT registered. It
	// renders <del> as ~~text~~, but to do so it escapes every tilde in the
	// document: "~1 day" becomes "\~1 day" and "~/.llamington" becomes
	// "\~/.llamington". Tildes in prose (approximations, home-directory
	// paths) are far more common in the pages this converts than <del> is,
	// so the escaping costs more than the feature is worth. Without the
	// plugin, struck-through text still converts — just unmarked.
	conv := converter.NewConverter(
		converter.WithPlugins(
			base.NewBasePlugin(),
			commonmark.NewCommonmarkPlugin(),
			table.NewTablePlugin(),
		),
	)

	// Convert to markdown
	markdown, err := conv.ConvertString(html)
	if err != nil {
		return "", fmt.Errorf("conversion failed: %w", err)
	}

	// Clean up the output - remove excessive whitespace
	markdown = cleanMarkdown(markdown)

	return markdown, nil
}

// cleanMarkdown removes excessive whitespace from markdown: it collapses runs
// of blank lines to one and strips trailing whitespace, leaving the leading
// whitespace of each line alone.
//
// Leading whitespace is load-bearing in Markdown and must survive: it is the
// indentation of code inside a fenced block and the nesting of a sub-list.
// This function used to TrimSpace every line, which flattened both — 58% of
// the code lines in the local artifact corpus lost their indentation, and a
// fetched Python or YAML page came back syntactically wrong. Only trailing
// whitespace is safe to remove.
func cleanMarkdown(markdown string) string {
	// Split into lines
	lines := strings.Split(markdown, "\n")

	var result []string
	var lastEmpty bool

	for _, line := range lines {
		// Trailing whitespace only — see the note above on why leading
		// whitespace is preserved.
		trimmed := strings.TrimRight(line, " \t\r")

		// Skip empty lines but only add one consecutive empty line
		if strings.TrimSpace(trimmed) == "" {
			if !lastEmpty {
				result = append(result, "")
				lastEmpty = true
			}
			continue
		}

		result = append(result, trimmed)
		lastEmpty = false
	}

	// Remove leading and trailing empty lines
	for len(result) > 0 && result[0] == "" {
		result = result[1:]
	}
	for len(result) > 0 && result[len(result)-1] == "" {
		result = result[:len(result)-1]
	}

	return strings.Join(result, "\n")
}

// ClearCache clears the global URL cache
func ClearCache() {
	globalCache().Clear()
}

// ParseOffset parses an offset value from various input types
func ParseOffset(v any, defaultVal int) int {
	switch val := v.(type) {
	case float64:
		if val > 0 {
			return int(val)
		}
	case string:
		if val != "" {
			if i, err := strconv.Atoi(val); err == nil && i > 0 {
				return i
			}
		}
	}
	return defaultVal
}

// ParseLimit parses a limit value from various input types
func ParseLimit(v any, defaultVal, maxVal int) int {
	switch val := v.(type) {
	case float64:
		if val > 0 {
			limit := int(val)
			if limit > maxVal {
				limit = maxVal
			}
			return limit
		}
	case string:
		if val != "" {
			if i, err := strconv.Atoi(val); err == nil && i > 0 {
				limit := i
				if limit > maxVal {
					limit = maxVal
				}
				return limit
			}
		}
	}
	return defaultVal
}
