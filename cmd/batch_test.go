package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
)

type stubTagEditor struct {
	mu      sync.Mutex
	tags    *mp3.MP3Tags
	readErr error
	editErr error
	edited  []mp3.TagUpdates
}

func (s *stubTagEditor) ReadTags(filePath string) (*mp3.MP3Tags, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.tags, nil
}

func (s *stubTagEditor) EditTags(filePath string, updates mp3.TagUpdates) error {
	s.mu.Lock()
	s.edited = append(s.edited, updates)
	s.mu.Unlock()
	return s.editErr
}

func (s *stubTagEditor) ValidateArtwork(data []byte) error                   { return nil }
func (s *stubTagEditor) ResizeArtwork(data []byte, w, h int) ([]byte, error) { return data, nil }

type stubLyricsFetcher struct {
	lyrics string
	err    error
}

func (s stubLyricsFetcher) Fetch(_ context.Context, title, artist string) (string, error) {
	return s.lyrics, s.err
}

type stubArtworkFetcher struct {
	art []byte
	err error
}

func (s stubArtworkFetcher) Fetch(_ context.Context, title, artist, album string) ([]byte, error) {
	return s.art, s.err
}

func TestBatchEnrichService_PartialSuccessAndOutcomes(t *testing.T) {
	editor := &stubTagEditor{
		tags: &mp3.MP3Tags{Title: "Track", Artist: "Artist", Album: "Album"},
	}
	svc := enrich.NewService(
		editor,
		stubLyricsFetcher{lyrics: "la la la"},
		stubArtworkFetcher{err: errors.New("network timeout")},
	)

	res := svc.EnrichFile(context.Background(), "song.mp3", enrich.Options{Lyrics: true, Artwork: true})

	if res.LyricsOutcome != fetcher.OutcomeUpdated {
		t.Fatalf("expected lyrics OutcomeUpdated, got %v", res.LyricsOutcome)
	}
	if res.ArtworkOutcome != fetcher.OutcomeFetchFailed {
		t.Fatalf("expected artwork OutcomeFetchFailed, got %v", res.ArtworkOutcome)
	}
	if !res.HasOperationalError() || !res.WasUpdated() {
		t.Fatalf("expected both HasOperationalError and WasUpdated to be true")
	}
	if len(editor.edited) != 1 || editor.edited[0].Lyrics != "la la la" {
		t.Fatalf("expected successful lyrics update to still be written, got %+v", editor.edited)
	}
}

func TestBatchEnrichService_UnavailableIsNotOperationalError(t *testing.T) {
	editor := &stubTagEditor{
		tags: &mp3.MP3Tags{Title: "Obscure", Artist: "Unknown", Album: "None"},
	}
	svc := enrich.NewService(
		editor,
		stubLyricsFetcher{err: fetcher.ErrNotFound},
		stubArtworkFetcher{err: fetcher.ErrNotFound},
	)

	res := svc.EnrichFile(context.Background(), "obscure.mp3", enrich.Options{Lyrics: true, Artwork: true})

	if res.LyricsOutcome != fetcher.OutcomeUnavailable || res.ArtworkOutcome != fetcher.OutcomeUnavailable {
		t.Fatalf("unexpected outcomes: lyrics=%v artwork=%v", res.LyricsOutcome, res.ArtworkOutcome)
	}
	if res.HasOperationalError() {
		t.Fatalf("unavailable metadata should not be treated as operational error")
	}
	if len(editor.edited) != 0 {
		t.Fatalf("expected no EditTags calls when nothing was fetched")
	}
}

func TestProcessBatchConcurrently_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	stats := processBatchConcurrently(ctx, []string{"a.mp3", "b.mp3"}, BatchOptions{
		Workers:    2,
		Lyrics:     true,
		Artwork:    true,
		NoProgress: true,
	}, nil)

	if stats.processed != 0 {
		t.Fatalf("expected 0 processed files with pre-cancelled context, got %d", stats.processed)
	}
}

func TestRunBatchPool_MultiTrackAlbumCoalescesAndCountsAccurately(t *testing.T) {
	var artworkCalls atomic.Int32
	baseArt := stubArtworkFetcherFunc(func(_ context.Context, _, _, _ string) ([]byte, error) {
		artworkCalls.Add(1)
		return []byte{0x89, 'P', 'N', 'G', 1, 2}, nil
	})
	cachedArt := fetcher.NewCachedArtworkFetcher(context.Background(), baseArt, 1024*1024)
	ed := &stubTagEditor{
		tags: &mp3.MP3Tags{Title: "Track", Artist: "Artist", Album: "Shared Album"},
	}
	svc := enrich.NewService(ed, stubLyricsFetcher{}, cachedArt)

	files := make([]string, 10)
	for i := range files {
		files[i] = fmt.Sprintf("track-%02d.mp3", i+1)
	}

	stats := runBatchPool(context.Background(), files, 8, BatchOptions{
		Workers:    8,
		Artwork:    true,
		NoProgress: true,
	}, svc, nil)

	if stats.processed != 10 || stats.updated != 10 || stats.errors != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if artworkCalls.Load() != 1 {
		t.Fatalf("expected 1 artwork fetch for 10 tracks from same album, got %d", artworkCalls.Load())
	}
}

type stubArtworkFetcherFunc func(context.Context, string, string, string) ([]byte, error)

func (f stubArtworkFetcherFunc) Fetch(ctx context.Context, title, artist, album string) ([]byte, error) {
	return f(ctx, title, artist, album)
}

func TestFindMP3Files_RecursiveAndPattern(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "album")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, p := range []string{
		filepath.Join(root, "01.mp3"),
		filepath.Join(root, "cover.jpg"),
		filepath.Join(sub, "02.mp3"),
	} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	nonRec, err := findMP3Files(root, "*.mp3", false)
	if err != nil || len(nonRec) != 1 {
		t.Fatalf("expected 1 non-recursive mp3, got %v (err=%v)", nonRec, err)
	}

	rec, err := findMP3Files(root, "*.mp3", true)
	if err != nil || len(rec) != 2 {
		t.Fatalf("expected 2 recursive mp3s, got %v (err=%v)", rec, err)
	}
}
