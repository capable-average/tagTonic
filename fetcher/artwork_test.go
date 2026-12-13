package fetcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestReadBoundedBody_RejectsOversized(t *testing.T) {
	data := strings.Repeat("a", 100)
	if _, err := readBoundedBody(strings.NewReader(data), 50); err == nil {
		t.Fatalf("expected error for oversized response body")
	}
	got, err := readBoundedBody(strings.NewReader(data), 100)
	if err != nil || len(got) != 100 {
		t.Fatalf("expected 100 bytes, got %d, err=%v", len(got), err)
	}
}

func TestScoreArtworkCandidate(t *testing.T) {
	tests := []struct {
		name       string
		qTitle     string
		qArtist    string
		qAlbum     string
		cArtist    string
		cAlbum     string
		cTitle     string
		wantAccept bool
	}{
		{
			name:       "exact match",
			qTitle:     "Paranoid Android",
			qArtist:    "Radiohead",
			qAlbum:     "OK Computer",
			cArtist:    "Radiohead",
			cAlbum:     "OK Computer",
			wantAccept: true,
		},
		{
			name:       "case punctuation and ampersand variation",
			qTitle:     "Track",
			qArtist:    "Simon & Garfunkel",
			qAlbum:     "Bridge Over Troubled Water",
			cArtist:    "Simon and Garfunkel",
			cAlbum:     "Bridge over Troubled Water!",
			wantAccept: true,
		},
		{
			name:       "remaster suffix variation",
			qTitle:     "Time",
			qArtist:    "Pink Floyd",
			qAlbum:     "The Dark Side of the Moon",
			cArtist:    "Pink Floyd",
			cAlbum:     "The Dark Side of the Moon (2011 Remastered)",
			wantAccept: true,
		},
		{
			name:       "reject wrong album",
			qTitle:     "Time",
			qArtist:    "Pink Floyd",
			qAlbum:     "The Dark Side of the Moon",
			cArtist:    "Pink Floyd",
			cAlbum:     "Wish You Were Here",
			wantAccept: false,
		},
		{
			name:       "reject wrong artist",
			qTitle:     "Hello",
			qArtist:    "Adele",
			qAlbum:     "25",
			cArtist:    "Lionel Richie",
			cAlbum:     "25",
			wantAccept: false,
		},
		{
			name:       "reject karaoke cover",
			qTitle:     "Bohemian Rhapsody",
			qArtist:    "Queen",
			qAlbum:     "A Night at the Opera",
			cArtist:    "Queen",
			cAlbum:     "A Night at the Opera (Karaoke Tribute)",
			wantAccept: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := scoreArtworkCandidate(tc.qTitle, tc.qArtist, tc.qAlbum, tc.cArtist, tc.cAlbum, tc.cTitle)
			if ok != tc.wantAccept {
				t.Fatalf("got accepted=%v, want %v", ok, tc.wantAccept)
			}
		})
	}
}

func TestTokenOverlapScore_Bounded(t *testing.T) {
	score := tokenOverlapScore("love love love", "love")
	if score < 0 || score > 1.0 {
		t.Fatalf("expected score in [0, 1], got %v", score)
	}
	if score != 1.0 {
		t.Fatalf("expected deduplicated set score 1.0, got %v", score)
	}
}

func TestArtworkFetch_SelectsByMatchQualityNotSpeed(t *testing.T) {
	goodImg := tinyPNG(t)
	badImg := append(tinyPNG(t), []byte("EXTRA")...)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search") && strings.Contains(r.URL.RawQuery, "q="):
			// Fast Deezer response with a mismatched album and a partial match.
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"data":[{"title":"Wrong","artist":{"name":"Someone Else"},"album":{"title":"Unrelated","cover_xl":"%s/img/bad"}}]}`, srv.URL)
		case strings.HasPrefix(r.URL.Path, "/search") && strings.Contains(r.URL.RawQuery, "entity=album"):
			// Slower iTunes response with exact match.
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"resultCount":1,"results":[{"artistName":"Daft Punk","collectionName":"Discovery","artworkUrl100":"%s/img/good100x100"}]}`, srv.URL)
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"releases":[]}`)
		case r.URL.Path == "/img/bad":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(badImg)
		case r.URL.Path == "/img/good500x500":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(goodImg)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	af := &artworkFetcher{
		client:        srv.Client(),
		deezerBaseURL: srv.URL,
		itunesBaseURL: srv.URL,
		mbBaseURL:     srv.URL,
		caaBaseURL:    srv.URL,
	}

	got, err := af.Fetch(context.Background(), "One More Time", "Daft Punk", "Discovery")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	if !bytes.Equal(got, goodImg) {
		t.Fatalf("expected exact-match image rather than fast mismatched image")
	}
}

func TestArtworkFetch_DistinguishesNotFoundVsOperationalError(t *testing.T) {
	srvNotFound := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"releases":[],"results":[],"data":[]}`))
	}))
	defer srvNotFound.Close()

	afNotFound := &artworkFetcher{
		client:        srvNotFound.Client(),
		deezerBaseURL: srvNotFound.URL,
		itunesBaseURL: srvNotFound.URL,
		mbBaseURL:     srvNotFound.URL,
		caaBaseURL:    srvNotFound.URL,
	}
	_, err := afNotFound.Fetch(context.Background(), "Song", "Artist", "Album")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srvErr.Close()

	afErr := &artworkFetcher{
		client:        srvErr.Client(),
		deezerBaseURL: srvErr.URL,
		itunesBaseURL: srvErr.URL,
		mbBaseURL:     srvErr.URL,
		caaBaseURL:    srvErr.URL,
	}
	_, err = afErr.Fetch(context.Background(), "Song", "Artist", "Album")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected operational error (not ErrNotFound), got %v", err)
	}
}

func TestArtworkFetch_ContextCancellationReachesHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	af := &artworkFetcher{
		client:        srv.Client(),
		deezerBaseURL: srv.URL,
		itunesBaseURL: srv.URL,
		mbBaseURL:     srv.URL,
		caaBaseURL:    srv.URL,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := af.Fetch(ctx, "Song", "Artist", "Album")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("Fetch did not abort promptly on context cancellation")
	}
}

func TestArtworkFetch_MalformedJSONAndOversizedImage(t *testing.T) {
	srvMalformed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{not-valid-json`))
	}))
	defer srvMalformed.Close()

	afMalformed := &artworkFetcher{
		client:        srvMalformed.Client(),
		deezerBaseURL: srvMalformed.URL,
		itunesBaseURL: srvMalformed.URL,
		mbBaseURL:     srvMalformed.URL,
		caaBaseURL:    srvMalformed.URL,
	}
	_, err := afMalformed.Fetch(context.Background(), "Song", "Artist", "Album")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected operational parse error on malformed JSON, got %v", err)
	}

	// Valid search match, but oversized artwork download (> maxArtworkDownloadBytes).
	var srvOversized *httptest.Server
	srvOversized = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search") && strings.Contains(r.URL.RawQuery, "entity=album"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"resultCount":1,"results":[{"artistName":"Artist","collectionName":"Album","artworkUrl100":"%s/img/huge100x100"}]}`, srvOversized.URL)
		case r.URL.Path == "/img/huge500x500" || r.URL.Path == "/img/huge100x100":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(bytes.Repeat([]byte("A"), int(maxArtworkDownloadBytes)+128))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"releases":[],"results":[],"data":[]}`))
		}
	}))
	defer srvOversized.Close()

	afOversized := &artworkFetcher{
		client:        srvOversized.Client(),
		deezerBaseURL: srvOversized.URL,
		itunesBaseURL: srvOversized.URL,
		mbBaseURL:     srvOversized.URL,
		caaBaseURL:    srvOversized.URL,
	}
	_, err = afOversized.Fetch(context.Background(), "Song", "Artist", "Album")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("expected operational size-limit error on oversized artwork, got %v", err)
	}
}

func TestArtworkFetch_TwoTierSkipsMusicBrainzAndFallsBack(t *testing.T) {
	goodImg := tinyPNG(t)
	var mbCalls int

	var srv1 *httptest.Server
	srv1 = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/search") && strings.Contains(r.URL.RawQuery, "entity=album"):
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"resultCount":1,"results":[{"artistName":"Daft Punk","collectionName":"Discovery","artworkUrl100":"%s/img/100x100"}]}`, srv1.URL)
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			mbCalls++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"releases":[]}`)
		case r.URL.Path == "/img/500x500":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(goodImg)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	defer srv1.Close()

	af1 := &artworkFetcher{
		client:        srv1.Client(),
		deezerBaseURL: srv1.URL,
		itunesBaseURL: srv1.URL,
		mbBaseURL:     srv1.URL,
		caaBaseURL:    srv1.URL,
	}
	got, err := af1.Fetch(context.Background(), "One More Time", "Daft Punk", "Discovery")
	if err != nil || !bytes.Equal(got, goodImg) {
		t.Fatalf("tier 1 fetch failed: err=%v", err)
	}
	if mbCalls != 0 {
		t.Fatalf("expected 0 MusicBrainz calls when Tier 1 matches, got %d", mbCalls)
	}

	// Now Tier 1 misses, so Tier 2 (MusicBrainz + Cover Art Archive) must run.
	var srv2 *httptest.Server
	srv2 = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/ws/2/release/"):
			mbCalls++
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"releases":[{"id":"rel-1","title":"Discovery","artist-credit":[{"name":"Daft Punk"}]}]}`)
		case r.URL.Path == "/release/rel-1/front-500":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(goodImg)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"resultCount":0,"results":[],"data":[]}`)
		}
	}))
	defer srv2.Close()

	af2 := &artworkFetcher{
		client:        srv2.Client(),
		deezerBaseURL: srv2.URL,
		itunesBaseURL: srv2.URL,
		mbBaseURL:     srv2.URL,
		caaBaseURL:    srv2.URL,
	}
	got2, err := af2.Fetch(context.Background(), "One More Time", "Daft Punk", "Discovery")
	if err != nil || !bytes.Equal(got2, goodImg) {
		t.Fatalf("tier 2 fallback failed: err=%v", err)
	}
	if mbCalls != 1 {
		t.Fatalf("expected 1 MusicBrainz fallback call, got %d", mbCalls)
	}
}
