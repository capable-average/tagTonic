package fetcher

import (
	"errors"
	"fmt"
	"io"
	"net/http"
)

const (
	// maxAPIResponseBytes bounds JSON/XML API responses from metadata providers.
	maxAPIResponseBytes int64 = 2 * 1024 * 1024 // 2 MiB
	// maxHTMLResponseBytes bounds scraped HTML pages (Genius/AZLyrics).
	maxHTMLResponseBytes int64 = 4 * 1024 * 1024 // 4 MiB
	// maxArtworkDownloadBytes bounds downloaded artwork payloads before validation.
	maxArtworkDownloadBytes int64 = 10 * 1024 * 1024 // 10 MiB
)

// ErrNotFound indicates a provider responded cleanly but had no matching metadata.
var ErrNotFound = errors.New("metadata not found")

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
