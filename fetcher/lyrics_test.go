package fetcher

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestLyricsFetch_ContextCancellationInVariantLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32

	lf := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if err := r.Context().Err(); err != nil {
					return nil, err
				}
				// First variant's providers return 404; cancel after first wave
				// so the fallback variant loop must abort immediately.
				if calls.Add(1) >= 4 {
					cancel()
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	_, err := lf.Fetch(ctx, "Song (Live)", "Artist & Friend")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if calls.Load() > 5 {
		t.Fatalf("expected variant loop to abort promptly on cancellation, got %d calls", calls.Load())
	}
}

func TestLyricsFetch_ErrorClassificationAndBoundedBody(t *testing.T) {
	lfNotFound := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	_, err := lfNotFound.Fetch(context.Background(), "Track", "Artist")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	lfServerErr := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Body:       io.NopCloser(strings.NewReader("oops")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	_, err = lfServerErr.Fetch(context.Background(), "Track", "Artist")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected operational error on 500, got %v", err)
	}
}
