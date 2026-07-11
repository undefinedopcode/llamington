package agent

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// maxHTTPRetries is the number of attempts for rate-limited provider requests.
const maxHTTPRetries = 3

// doRequestWithRetry issues an HTTP request, retrying on rate-limit statuses
// (429/529) with Retry-After backoff up to maxRetries attempts.
//
// mkReq must build a FRESH *http.Request on each call: the request body reader
// is consumed on every attempt, so it cannot be reused. Retry decisions are made
// solely from the response status code, before the body is read, so this wraps
// both non-streaming and streaming calls — on success the caller reads the
// returned response (or streams its body) exactly as before.
//
// On the final attempt the response is returned even if still rate-limited (with
// its body intact) so the caller surfaces the provider's error body.
func doRequestWithRetry(ctx context.Context, client *http.Client, maxRetries int, mkReq func() (*http.Request, error)) (*http.Response, error) {
	var resp *http.Response
	for attempt := 0; attempt < maxRetries; attempt++ {
		req, err := mkReq()
		if err != nil {
			return nil, err
		}
		resp, err = client.Do(req)
		if err != nil {
			return nil, err
		}
		if !isRetryableStatus(resp.StatusCode) || attempt == maxRetries-1 {
			return resp, nil
		}

		retryAfter := parseRetryAfter(resp.Header)
		resp.Body.Close()
		slog.Warn("provider rate limited, retrying", "status", resp.StatusCode, "retry_after", retryAfter, "attempt", attempt+1)
		if err := sleepWithContext(ctx, retryAfter); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// isRetryableStatus returns true for HTTP status codes that should be retried.
func isRetryableStatus(status int) bool {
	return status == 429 || status == 529
}

// parseRetryAfter extracts the retry delay from response headers.
// Falls back to 60 seconds if the header is missing or unparseable.
func parseRetryAfter(h http.Header) time.Duration {
	val := h.Get("Retry-After")
	if val == "" {
		return 60 * time.Second
	}
	if secs, err := strconv.Atoi(val); err == nil {
		return time.Duration(secs) * time.Second
	}
	return 60 * time.Second
}

// sleepWithContext sleeps for the given duration, returning early if ctx is cancelled.
func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
