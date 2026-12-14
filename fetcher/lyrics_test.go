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
		geniusAPIKey: "test-token",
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

	// Oversized HTML response on AZLyrics must be rejected.
	lfOversized := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Host, "azlyrics.com") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", int(maxHTMLResponseBytes)+100))),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	_, err = lfOversized.Fetch(context.Background(), "Track", "Artist")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected operational error on oversized HTML, got %v", err)
	}
}

func TestLyricsFetch_ProvidersSuccess(t *testing.T) {
	tests := []struct {
		name string
		host string
		body string
		want string
	}{
		{
			name: "lyrics.ovh JSON",
			host: "api.lyrics.ovh",
			body: `{"lyrics":"Line one\nLine two\nLine three"}`,
			want: "Line one\nLine two\nLine three",
		},
		{
			name: "chartlyrics XML",
			host: "api.chartlyrics.com",
			body: `<GetLyricResult><Lyric>Hello world! Next line.</Lyric></GetLyricResult>`,
			want: "Hello world!\nNext line.",
		},
		{
			name: "azlyrics HTML",
			host: "www.azlyrics.com",
			body: `<html><!-- Usage of azlyrics.com content --><div>First line of the song<br>Second line of the song</div></html>`,
			want: "First line of the song\nSecond line of the song",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lf := &lyricsFetcher{
				client: &http.Client{
					Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
						if strings.Contains(r.URL.Host, tc.host) {
							return &http.Response{
								StatusCode: http.StatusOK,
								Body:       io.NopCloser(strings.NewReader(tc.body)),
								Header:     make(http.Header),
							}, nil
						}
						return &http.Response{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader("")),
							Header:     make(http.Header),
						}, nil
					}),
				},
			}
			got, err := lf.Fetch(context.Background(), "Track", "Artist")
			if err != nil {
				t.Fatalf("Fetch failed: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestScrapeGeniusLyrics_NestedDivsAndHeaderStripped(t *testing.T) {
	geniusHTML := `<html><body>
<div data-lyrics-container="true">
  <div data-exclude-from-selection="true" class="LyricsHeader__Container">
    <div>Translations</div><div>Italiano</div>
  </div>
  [Verse 1]<br>
  <div>In this nested div</div>
  Wait then and now<br>
  [Outro]<br>
  We'd go out and get forties<br>
  Then we'd go to some party
</div>
</body></html>`

	lf := &lyricsFetcher{
		geniusAPIKey: "test-token",
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Host, "api.genius.com") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"meta":{"status":200},"response":{"hits":[{"result":{"id":1,"title":"12:51","primary_artist":{"name":"The Strokes"},"url":"https://genius.com/The-strokes-1251-lyrics"}}]}}`)),
						Header:     make(http.Header),
					}, nil
				}
				if strings.Contains(r.URL.Host, "genius.com") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(geniusHTML)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	got, err := lf.Fetch(context.Background(), "12:51", "The Strokes")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if strings.Contains(got, "Translations") || strings.Contains(got, "Italiano") {
		t.Fatalf("expected header/translations to be stripped, got %q", got)
	}
	if !strings.Contains(got, "[Verse 1]") || !strings.Contains(got, "We'd go out and get forties") {
		t.Fatalf("expected full lyrics across nested divs, got %q", got)
	}
}

func TestLyricsFetch_LRCLIBAndSkipsGeniusWithoutToken(t *testing.T) {
	var geniusCalled atomic.Bool
	var scraperCalled atomic.Bool
	lf := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Host, "api.genius.com") {
					geniusCalled.Store(true)
				}
				if strings.Contains(r.URL.Host, "azlyrics.com") || strings.Contains(r.URL.Host, "chartlyrics.com") {
					scraperCalled.Store(true)
				}
				if strings.Contains(r.URL.Host, "lrclib.net") && strings.HasPrefix(r.URL.Path, "/api/get") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"plainLyrics":"Clean LRCLIB lyrics","instrumental":false}`)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	got, err := lf.Fetch(context.Background(), "Song", "Artist")
	if err != nil || got != "Clean LRCLIB lyrics" {
		t.Fatalf("expected LRCLIB lyrics, got %q (err=%v)", got, err)
	}
	if geniusCalled.Load() {
		t.Fatalf("expected api.genius.com to be skipped when geniusAPIKey is empty")
	}
	if scraperCalled.Load() {
		t.Fatalf("expected Tier 2 scrapers/XML to be skipped when Tier 1 (LRCLIB) succeeds")
	}

	// Instrumental track on LRCLIB should resolve cleanly to ErrNotFound.
	lfInstr := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Host, "lrclib.net") && strings.HasPrefix(r.URL.Path, "/api/get") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"plainLyrics":"","instrumental":true}`)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}
	_, err = lfInstr.Fetch(context.Background(), "Tekka", "Sweet Trip")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for instrumental track, got %v", err)
	}
}

func TestLyricsFetch_LRCLIBSearchValidatesMatch(t *testing.T) {
	lf := &lyricsFetcher{
		client: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Host, "lrclib.net") && strings.HasPrefix(r.URL.Path, "/api/search") {
					body := `[
						{"trackName":"Different Song","artistName":"Other Artist","plainLyrics":"Wrong lyrics"},
						{"trackName":"12:51","artistName":"The Strokes","plainLyrics":"Right lyrics"}
					]`
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(body)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	got, err := lf.Fetch(context.Background(), "12:51", "The Strokes")
	if err != nil || got != "Right lyrics" {
		t.Fatalf("expected matching LRCLIB search result, got %q (err=%v)", got, err)
	}
}

func TestExtractChartLyricsXML_MalformedAndEmpty(t *testing.T) {
	if _, err := extractChartLyricsXML([]byte(`<GetLyricResult><Lyric>unclosed`)); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected parse error for malformed XML, got %v", err)
	}
	if _, err := extractChartLyricsXML([]byte(`<GetLyricResult><Lyric/></GetLyricResult>`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for empty <Lyric/>, got %v", err)
	}
	if _, err := extractChartLyricsXML([]byte(`<GetLyricResult><Other>x</Other></GetLyricResult>`)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound when <Lyric> missing, got %v", err)
	}
}
