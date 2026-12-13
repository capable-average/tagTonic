package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// maxAPIResponseBytes bounds JSON/XML API responses from metadata providers.
	maxAPIResponseBytes int64 = 2 * 1024 * 1024 // 2 MiB
	// maxHTMLResponseBytes bounds scraped HTML pages (Genius/AZLyrics).
	maxHTMLResponseBytes int64 = 4 * 1024 * 1024 // 4 MiB
	// maxArtworkDownloadBytes bounds downloaded artwork payloads before validation.
	maxArtworkDownloadBytes int64 = 10 * 1024 * 1024 // 10 MiB

	maxHTTPRetries    = 2
	maxRetryAfterWait = 10 * time.Second
)

// ErrNotFound indicates a provider responded cleanly but had no matching metadata.
var ErrNotFound = errors.New("metadata not found")

// NewSharedHTTPClient returns an HTTP client configured for connection reuse across batch workers.
func NewSharedHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   8,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: transport,
	}
}

// providerLimiter bounds concurrent in-flight requests and enforces a minimum
// interval between request starts for a single metadata provider.
type providerLimiter struct {
	sem         chan struct{}
	minInterval time.Duration
	mu          sync.Mutex
	lastReq     time.Time
}

func newProviderLimiter(maxConcurrent int, minInterval time.Duration) *providerLimiter {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &providerLimiter{
		sem:         make(chan struct{}, maxConcurrent),
		minInterval: minInterval,
	}
}

func (l *providerLimiter) acquire(ctx context.Context) error {
	if l == nil {
		return nil
	}
	select {
	case l.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}

	if l.minInterval <= 0 {
		return nil
	}

	l.mu.Lock()
	now := time.Now()
	prevLastReq := l.lastReq
	var wait time.Duration
	if !prevLastReq.IsZero() {
		wait = l.minInterval - now.Sub(prevLastReq)
		if wait < 0 {
			wait = 0
		}
	}
	scheduled := now.Add(wait)
	l.lastReq = scheduled
	l.mu.Unlock()

	if wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			l.mu.Lock()
			if l.lastReq.Equal(scheduled) {
				l.lastReq = prevLastReq
			}
			l.mu.Unlock()
			<-l.sem
			return ctx.Err()
		}
	}
	return nil
}

func (l *providerLimiter) release() {
	if l == nil {
		return
	}
	<-l.sem
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func parseRetryAfter(header string, attempt int) time.Duration {
	if s := strings.TrimSpace(header); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
			d := time.Duration(secs) * time.Second
			if d > maxRetryAfterWait {
				return maxRetryAfterWait
			}
			return d
		}
	}
	backoff := 300 * time.Millisecond << attempt
	if backoff > maxRetryAfterWait {
		return maxRetryAfterWait
	}
	return backoff
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// doWithRetry executes an HTTP request with provider rate-limiting and bounded
// retries for HTTP 429 (honoring Retry-After) and transient 502/503/504 responses.
func doWithRetry(ctx context.Context, client *http.Client, limiter *providerLimiter, buildReq func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; attempt <= maxHTTPRetries; attempt++ {
		if err := limiter.acquire(ctx); err != nil {
			return nil, err
		}

		req, err := buildReq()
		if err != nil {
			limiter.release()
			return nil, err
		}

		resp, err := client.Do(req)
		limiter.release()

		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if attempt < maxHTTPRetries {
				if sleepErr := sleepWithContext(ctx, 250*time.Millisecond<<attempt); sleepErr != nil {
					return nil, sleepErr
				}
				continue
			}
			return nil, err
		}

		if isRetryableStatus(resp.StatusCode) && attempt < maxHTTPRetries {
			wait := parseRetryAfter(resp.Header.Get("Retry-After"), attempt)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if sleepErr := sleepWithContext(ctx, wait); sleepErr != nil {
				return nil, sleepErr
			}
			continue
		}

		return resp, nil
	}
	return nil, fmt.Errorf("request failed after %d retries", maxHTTPRetries)
}

func readBoundedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("invalid max response size: %d", maxBytes)
	}
	limited := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response body exceeds maximum allowed size of %d bytes", maxBytes)
	}
	return data, nil
}

func checkHTTPStatus(resp *http.Response, provider string) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s returned status 404", ErrNotFound, provider)
	}
	return fmt.Errorf("%s returned status %d", provider, resp.StatusCode)
}
