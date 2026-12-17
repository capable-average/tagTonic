package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bogem/id3v2"
	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/flac"
	"github.com/capable-average/tagTonic/mp3"
	"github.com/capable-average/tagTonic/tags"
	"github.com/go-flac/flacvorbis/v2"
	goflac "github.com/go-flac/go-flac/v2"
)

type stubTagEditor struct {
	mu      sync.Mutex
	tags    *tags.Tags
	readErr error
	editErr error
	edited  []tags.TagUpdates
}

func (s *stubTagEditor) ReadTags(filePath string) (*tags.Tags, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.tags, nil
}

func (s *stubTagEditor) EditTags(filePath string, updates tags.TagUpdates) error {
	s.mu.Lock()
	s.edited = append(s.edited, updates)
	s.mu.Unlock()
	return s.editErr
}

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
		tags: &tags.Tags{Title: "Track", Artist: "Artist", Album: "Album"},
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
		tags: &tags.Tags{Title: "Obscure", Artist: "Unknown", Album: "None"},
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
		tags: &tags.Tags{Title: "Track", Artist: "Artist", Album: "Shared Album"},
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

func TestFindAudioFiles_RecursiveAndCaseInsensitivePattern(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "album")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, p := range []string{
		filepath.Join(root, "01.mp3"),
		filepath.Join(root, "03.Mp3"),
		filepath.Join(root, "04.flac"),
		filepath.Join(root, "cover.jpg"),
		filepath.Join(sub, "02.MP3"),
		filepath.Join(sub, "05.FLAC"),
	} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	nonRec, err := findAudioFiles(root, "", false)
	if err != nil || len(nonRec) != 3 {
		t.Fatalf("expected 3 non-recursive audio files, got %v (err=%v)", nonRec, err)
	}

	recDefault, err := findAudioFiles(root, "", true)
	if err != nil || len(recDefault) != 5 {
		t.Fatalf("expected 5 recursive audio files with default pattern, got %v (err=%v)", recDefault, err)
	}

	recGlob, err := findAudioFiles(root, "*.mp3", true)
	if err != nil || len(recGlob) != 3 {
		t.Fatalf("expected 3 recursive mp3s with case-insensitive *.mp3, got %v (err=%v)", recGlob, err)
	}
}

func TestRunBatchPool_MixedMP3AndFLACRoundTrip(t *testing.T) {
	dir := t.TempDir()

	// Create minimal valid MP3.
	mp3Path := filepath.Join(dir, "01.Mp3")
	mp3Tag := id3v2.NewEmptyTag()
	mp3Tag.SetTitle("Track One")
	mp3Tag.SetArtist("Artist")
	mp3Tag.SetAlbum("Album")
	var mp3Buf bytes.Buffer
	if _, err := mp3Tag.WriteTo(&mp3Buf); err != nil {
		t.Fatalf("mp3 write tag: %v", err)
	}
	mp3Buf.Write([]byte{0xFF, 0xFB, 0x90, 0x00})
	if err := os.WriteFile(mp3Path, mp3Buf.Bytes(), 0644); err != nil {
		t.Fatalf("write mp3: %v", err)
	}

	// Create minimal valid FLAC.
	flacPath := filepath.Join(dir, "02.FLAC")
	var rawFlac bytes.Buffer
	rawFlac.WriteString("fLaC")
	rawFlac.Write([]byte{0x80, 0x00, 0x00, 34})
	rawFlac.Write(make([]byte, 34))
	rawFlac.Write([]byte{0xFF, 0xF8, 0x69, 0x00})
	parsedFlac, err := goflac.ParseBytes(bytes.NewReader(rawFlac.Bytes()))
	if err != nil {
		t.Fatalf("parse minimal flac: %v", err)
	}
	cmt := flacvorbis.New()
	_ = cmt.Add("TITLE", "Track Two")
	_ = cmt.Add("ARTIST", "Artist")
	_ = cmt.Add("ALBUM", "Album")
	cmtBlk := cmt.Marshal()
	parsedFlac.Meta = append(parsedFlac.Meta, &cmtBlk)
	var flacOut bytes.Buffer
	if _, err := parsedFlac.WriteTo(&flacOut); err != nil {
		t.Fatalf("flac WriteTo: %v", err)
	}
	_ = parsedFlac.Close()
	if err := os.WriteFile(flacPath, flacOut.Bytes(), 0644); err != nil {
		t.Fatalf("write flac: %v", err)
	}

	// Encode a small valid JPEG for artwork.
	var imgBuf bytes.Buffer
	if err := jpeg.Encode(&imgBuf, image.NewRGBA(image.Rect(0, 0, 16, 16)), &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}

	router := tags.NewRouter(map[string]tags.Editor{
		".mp3":  mp3.NewTagEditor(),
		".flac": flac.NewTagEditor(),
	})
	svc := enrich.NewService(
		router,
		stubLyricsFetcher{lyrics: "mixed format lyrics"},
		stubArtworkFetcherFunc(func(context.Context, string, string, string) ([]byte, error) {
			return imgBuf.Bytes(), nil
		}),
	)

	files, err := findAudioFiles(dir, "", false)
	if err != nil || len(files) != 2 {
		t.Fatalf("findAudioFiles = %v (err=%v), want 2 files", files, err)
	}

	stats := runBatchPool(context.Background(), files, 2, BatchOptions{
		Lyrics:  true,
		Artwork: true,
	}, svc, nil)
	if stats.processed != 2 || stats.updated != 2 || stats.errors != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	for _, p := range []string{mp3Path, flacPath} {
		got, err := router.ReadTags(p)
		if err != nil {
			t.Fatalf("ReadTags(%s): %v", p, err)
		}
		if got.Lyrics != "mixed format lyrics" || len(got.Artwork) == 0 {
			t.Fatalf("expected enriched lyrics & artwork for %s, got lyrics=%q artLen=%d", p, got.Lyrics, len(got.Artwork))
		}
	}
}
