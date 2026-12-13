package fetcher

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countingArtworkFetcher struct {
	calls atomic.Int32
	fn    func(ctx context.Context, title, artist, album string) ([]byte, error)
}

func (c *countingArtworkFetcher) Fetch(ctx context.Context, title, artist, album string) ([]byte, error) {
	c.calls.Add(1)
	return c.fn(ctx, title, artist, album)
}

func TestCachedArtworkFetcher_MultiTrackAlbumCoalescesAndHitsCache(t *testing.T) {
	img := []byte{0x89, 'P', 'N', 'G', 1, 2, 3, 4}
	base := &countingArtworkFetcher{
		fn: func(ctx context.Context, title, artist, album string) ([]byte, error) {
			time.Sleep(25 * time.Millisecond)
			return img, nil
		},
	}

	cache := NewCachedArtworkFetcher(context.Background(), base, 1024*1024)

	// 10 concurrent tracks from the same album should coalesce into 1 fetch.
	var wg sync.WaitGroup
	results := make([][]byte, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			got, err := cache.Fetch(context.Background(), "Track", "Daft Punk", "Discovery")
			if err != nil {
				t.Errorf("concurrent fetch %d failed: %v", idx, err)
				return
			}
			results[idx] = got
		}(i)
	}
	wg.Wait()

	if base.calls.Load() != 1 {
		t.Fatalf("expected 1 coalesced provider fetch for 10 concurrent tracks, got %d", base.calls.Load())
	}

	// Mutating a returned slice must not corrupt cached bytes.
	results[0][0] = 0x00
	again, err := cache.Fetch(context.Background(), "Another Track", "daft punk", "Discovery")
	if err != nil {
		t.Fatalf("cache hit fetch failed: %v", err)
	}
	if !bytes.Equal(again, img) {
		t.Fatalf("cached artwork was mutated by caller")
	}
	if base.calls.Load() != 1 {
		t.Fatalf("expected cache hit with still 1 total fetch, got %d", base.calls.Load())
	}
}

func TestCachedArtworkFetcher_EditionsAndEmptyAlbumNotConflated(t *testing.T) {
	base := &countingArtworkFetcher{
		fn: func(_ context.Context, title, _, album string) ([]byte, error) {
			return []byte(album + ":" + title), nil
		},
	}
	cache := NewCachedArtworkFetcher(context.Background(), base, 1024*1024)

	a, _ := cache.Fetch(context.Background(), "T1", "Artist", "Album")
	b, _ := cache.Fetch(context.Background(), "T1", "Artist", "Album (Deluxe)")
	if bytes.Equal(a, b) {
		t.Fatalf("different album editions should not share cache entries")
	}
	if base.calls.Load() != 2 {
		t.Fatalf("expected 2 fetches for different editions, got %d", base.calls.Load())
	}

	// Empty album must bypass album cache.
	s1, _ := cache.Fetch(context.Background(), "Single A", "Artist", "")
	s2, _ := cache.Fetch(context.Background(), "Single B", "Artist", "")
	if bytes.Equal(s1, s2) || base.calls.Load() != 4 {
		t.Fatalf("empty album singles must not share cache; calls=%d", base.calls.Load())
	}

	// Empty artist must also bypass album cache to avoid conflating generic album names.
	g1, _ := cache.Fetch(context.Background(), "Track 1", "", "Greatest Hits")
	g2, _ := cache.Fetch(context.Background(), "Track 2", "", "Greatest Hits")
	if bytes.Equal(g1, g2) || base.calls.Load() != 6 {
		t.Fatalf("empty artist albums must not share cache; calls=%d", base.calls.Load())
	}
}

func TestCachedArtworkFetcher_ErrorsNotCachedAndLRUBounded(t *testing.T) {
	var failFirst atomic.Bool
	failFirst.Store(true)

	base := &countingArtworkFetcher{
		fn: func(_ context.Context, _, _, album string) ([]byte, error) {
			if failFirst.Swap(false) {
				return nil, errors.New("transient 503")
			}
			return bytes.Repeat([]byte(album[:1]), 60), nil
		},
	}

	// Max 100 bytes: can hold 1 entry of 60 bytes, evicting on the second.
	cache := NewCachedArtworkFetcher(context.Background(), base, 100)

	if _, err := cache.Fetch(context.Background(), "T1", "A", "Album1"); err == nil {
		t.Fatalf("expected first call to fail")
	}
	if cache.Len() != 0 {
		t.Fatalf("failed fetch must not be cached")
	}

	if _, err := cache.Fetch(context.Background(), "T1", "A", "Album1"); err != nil {
		t.Fatalf("expected retry after transient failure to succeed: %v", err)
	}
	if _, err := cache.Fetch(context.Background(), "T2", "A", "Album2"); err != nil {
		t.Fatalf("expected second album to succeed: %v", err)
	}
	if cache.Bytes() > 100 || cache.Len() != 1 {
		t.Fatalf("expected LRU cache bounded to <=100 bytes (1 entry), got %d bytes (%d entries)", cache.Bytes(), cache.Len())
	}
}

func TestCachedArtworkFetcher_SingleflightCallerCancelIsolation(t *testing.T) {
	started := make(chan struct{})
	base := &countingArtworkFetcher{
		fn: func(ctx context.Context, _, _, _ string) ([]byte, error) {
			close(started)
			select {
			case <-time.After(60 * time.Millisecond):
				return []byte{1, 2, 3}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	cache := NewCachedArtworkFetcher(context.Background(), base, 1024)

	ctx1, cancel1 := context.WithCancel(context.Background())
	var err1 error
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, err1 = cache.Fetch(ctx1, "T1", "Artist", "Album")
	}()
	go func() {
		defer wg.Done()
		<-started
		cancel1()
		got, err2 := cache.Fetch(context.Background(), "T2", "Artist", "Album")
		if err2 != nil || !bytes.Equal(got, []byte{1, 2, 3}) {
			t.Errorf("second caller failed despite batchCtx still active: got=%v err=%v", got, err2)
		}
	}()

	wg.Wait()
	if !errors.Is(err1, context.Canceled) {
		t.Fatalf("expected cancelled caller 1 to get context.Canceled, got %v", err1)
	}
}

func TestProviderLimiter_BoundsConcurrencyAndRetries429(t *testing.T) {
	limiter := newProviderLimiter(2, 0)
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var totalCalls atomic.Int32

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlight.Add(-1)

			n := totalCalls.Add(1)
			if n == 1 {
				h := make(http.Header)
				h.Set("Retry-After", "1")
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Body:       io.NopCloser(strings.NewReader("rate limited")),
					Header:     h,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := doWithRetry(context.Background(), client, limiter, func() (*http.Request, error) {
				return http.NewRequestWithContext(context.Background(), "GET", "http://example.test", nil)
			})
			if err != nil {
				t.Errorf("doWithRetry failed: %v", err)
				return
			}
			resp.Body.Close()
		}()
	}
	wg.Wait()

	if maxInFlight.Load() > 2 {
		t.Fatalf("expected max simultaneous requests <= 2, observed %d", maxInFlight.Load())
	}
	if totalCalls.Load() != 7 {
		t.Fatalf("expected 6 requests + 1 retry on 429 = 7 calls, got %d", totalCalls.Load())
	}
}

func TestProviderLimiter_CancelledWaitDoesNotAdvanceLastReq(t *testing.T) {
	limiter := newProviderLimiter(1, 500*time.Millisecond)

	if err := limiter.acquire(context.Background()); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	limiter.release()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := limiter.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on second acquire, got %v", err)
	}

	limiter.mu.Lock()
	afterCancel := limiter.lastReq
	limiter.mu.Unlock()
	if time.Until(afterCancel) > 50*time.Millisecond {
		t.Fatalf("cancelled acquire left lastReq pushed into the future: %v", time.Until(afterCancel))
	}
}
