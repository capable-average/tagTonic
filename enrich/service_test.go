package enrich

import (
	"context"
	"errors"
	"testing"

	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
)

type fakeEditor struct {
	tags    *mp3.MP3Tags
	readErr error
	editErr error
	edited  []mp3.TagUpdates
}

func (f *fakeEditor) ReadTags(string) (*mp3.MP3Tags, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	return f.tags, nil
}

func (f *fakeEditor) EditTags(_ string, u mp3.TagUpdates) error {
	f.edited = append(f.edited, u)
	return f.editErr
}

func (f *fakeEditor) ValidateArtwork([]byte) error                     { return nil }
func (f *fakeEditor) ResizeArtwork(d []byte, _, _ int) ([]byte, error) { return d, nil }

type fakeLyrics struct {
	fn func(ctx context.Context, title, artist string) (string, error)
}

func (f fakeLyrics) Fetch(ctx context.Context, title, artist string) (string, error) {
	return f.fn(ctx, title, artist)
}

type fakeArtwork struct {
	fn func(ctx context.Context, title, artist, album string) ([]byte, error)
}

func (f fakeArtwork) Fetch(ctx context.Context, title, artist, album string) ([]byte, error) {
	return f.fn(ctx, title, artist, album)
}

func TestEnrichFile_SkipExistingAndForce(t *testing.T) {
	ed := &fakeEditor{
		tags: &mp3.MP3Tags{
			Title:   "Track",
			Artist:  "Artist",
			Lyrics:  "existing lyrics",
			Artwork: []byte{1, 2, 3},
		},
	}
	lyricsCalled := false
	artworkCalled := false
	svc := NewService(
		ed,
		fakeLyrics{fn: func(context.Context, string, string) (string, error) {
			lyricsCalled = true
			return "new lyrics", nil
		}},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) {
			artworkCalled = true
			return []byte{4, 5}, nil
		}},
	)

	res := svc.EnrichFile(context.Background(), "song.mp3", Options{Lyrics: true, Artwork: true, Force: false})
	if lyricsCalled || artworkCalled || len(ed.edited) != 0 {
		t.Fatalf("expected skip-existing to avoid fetching and writing")
	}
	if res.LyricsOutcome != fetcher.OutcomeAlreadyPresent || res.ArtworkOutcome != fetcher.OutcomeAlreadyPresent {
		t.Fatalf("unexpected outcomes: lyrics=%v artwork=%v", res.LyricsOutcome, res.ArtworkOutcome)
	}

	resForce := svc.EnrichFile(context.Background(), "song.mp3", Options{Lyrics: true, Artwork: true, Force: true})
	if !lyricsCalled || !artworkCalled || len(ed.edited) != 1 {
		t.Fatalf("expected force=true to fetch and write")
	}
	if resForce.LyricsOutcome != fetcher.OutcomeUpdated || resForce.ArtworkOutcome != fetcher.OutcomeUpdated {
		t.Fatalf("unexpected force outcomes: lyrics=%v artwork=%v", resForce.LyricsOutcome, resForce.ArtworkOutcome)
	}
}

func TestEnrichFile_PartialSuccessAndDerivesTitle(t *testing.T) {
	ed := &fakeEditor{
		tags: &mp3.MP3Tags{Artist: "Daft Punk", Album: "Discovery"},
	}
	var gotTitle string
	svc := NewService(
		ed,
		fakeLyrics{fn: func(_ context.Context, title, _ string) (string, error) {
			gotTitle = title
			return "one more time", nil
		}},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) {
			return nil, errors.New("timeout")
		}},
	)

	res := svc.EnrichFile(context.Background(), "/music/01 - One More Time.mp3", Options{Lyrics: true, Artwork: true})
	if gotTitle != "One More Time" {
		t.Fatalf("expected derived title 'One More Time', got %q", gotTitle)
	}
	if res.LyricsOutcome != fetcher.OutcomeUpdated || res.ArtworkOutcome != fetcher.OutcomeFetchFailed {
		t.Fatalf("unexpected outcomes: lyrics=%v artwork=%v", res.LyricsOutcome, res.ArtworkOutcome)
	}
	if !res.HasOperationalError() || !res.WasUpdated() {
		t.Fatalf("expected partial success with operational error")
	}
	if len(ed.edited) != 1 || ed.edited[0].Lyrics != "one more time" {
		t.Fatalf("expected lyrics to be written despite artwork error")
	}
}

func TestEnrichFile_ContextCancellationPreventsWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	ed := &fakeEditor{
		tags: &mp3.MP3Tags{Title: "Song", Artist: "Artist"},
	}
	svc := NewService(
		ed,
		fakeLyrics{fn: func(context.Context, string, string) (string, error) {
			cancel() // cancel mid-flight before write
			return "lyrics", nil
		}},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) {
			return nil, fetcher.ErrNotFound
		}},
	)

	res := svc.EnrichFile(ctx, "song.mp3", Options{Lyrics: true, Artwork: true})
	if len(ed.edited) != 0 {
		t.Fatalf("expected no EditTags write after context cancellation")
	}
	if res.LyricsOutcome != fetcher.OutcomeWriteFailed || !errors.Is(res.WriteErr, context.Canceled) {
		t.Fatalf("expected OutcomeWriteFailed with context.Canceled, got outcome=%v err=%v", res.LyricsOutcome, res.WriteErr)
	}
}

func TestEnrichFile_PrefersAlbumArtistForArtwork(t *testing.T) {
	ed := &fakeEditor{
		tags: &mp3.MP3Tags{
			Title:       "Song",
			Artist:      "Track Artist feat. Guest",
			AlbumArtist: "Main Album Artist",
			Album:       "Compilation",
		},
	}
	var gotArtworkArtist string
	svc := NewService(
		ed,
		fakeLyrics{fn: func(context.Context, string, string) (string, error) { return "", nil }},
		fakeArtwork{fn: func(_ context.Context, _, artist, _ string) ([]byte, error) {
			gotArtworkArtist = artist
			return []byte{1, 2, 3}, nil
		}},
	)

	res := svc.EnrichFile(context.Background(), "song.mp3", Options{Artwork: true})
	if res.ArtworkOutcome != fetcher.OutcomeUpdated {
		t.Fatalf("expected OutcomeUpdated, got %v", res.ArtworkOutcome)
	}
	if gotArtworkArtist != "Main Album Artist" {
		t.Fatalf("expected AlbumArtist 'Main Album Artist', got %q", gotArtworkArtist)
	}
}

func TestEnrichFile_RepairRetriesReadAndWrite(t *testing.T) {
	// Case 1: ReadTags fails until repaired.
	repaired := false
	ed := &repairableEditor{
		failReadUntilRepaired: true,
		repaired:              &repaired,
		tags:                  &mp3.MP3Tags{Title: "Song", Artist: "Artist"},
	}
	svc := NewService(
		ed,
		fakeLyrics{fn: func(context.Context, string, string) (string, error) { return "words", nil }},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) { return nil, nil }},
	)
	repairCalls := 0
	svc.repairer = func(context.Context, string) error {
		repairCalls++
		repaired = true
		return nil
	}

	res := svc.EnrichFile(context.Background(), "bad.mp3", Options{Lyrics: true, Repair: true})
	if repairCalls != 1 || res.LyricsOutcome != fetcher.OutcomeUpdated || res.HasOperationalError() {
		t.Fatalf("expected 1 repair call and OutcomeUpdated, got repairCalls=%d res=%+v", repairCalls, res)
	}

	// Case 2: EditTags fails with non-file-open error ("invalid artwork") -> must NOT invoke repairer.
	repairCalls = 0
	ed2 := &fakeEditor{
		tags:    &mp3.MP3Tags{Title: "Song", Artist: "Artist"},
		editErr: errors.New("invalid artwork: too large"),
	}
	svc2 := NewService(
		ed2,
		fakeLyrics{fn: func(context.Context, string, string) (string, error) { return "words", nil }},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) { return nil, nil }},
	)
	svc2.repairer = func(context.Context, string) error {
		repairCalls++
		return nil
	}
	res2 := svc2.EnrichFile(context.Background(), "song.mp3", Options{Lyrics: true, Repair: true})
	if repairCalls != 0 || res2.LyricsOutcome != fetcher.OutcomeWriteFailed {
		t.Fatalf("expected no repair on artwork validation error, got repairCalls=%d outcome=%v", repairCalls, res2.LyricsOutcome)
	}
}

type repairableEditor struct {
	failReadUntilRepaired bool
	repaired              *bool
	tags                  *mp3.MP3Tags
	edited                []mp3.TagUpdates
}

func (r *repairableEditor) ReadTags(string) (*mp3.MP3Tags, error) {
	if r.failReadUntilRepaired && !*r.repaired {
		return nil, errors.New("corrupt header")
	}
	return r.tags, nil
}

func (r *repairableEditor) EditTags(_ string, u mp3.TagUpdates) error {
	r.edited = append(r.edited, u)
	return nil
}

func (r *repairableEditor) ValidateArtwork([]byte) error                     { return nil }
func (r *repairableEditor) ResizeArtwork(d []byte, _, _ int) ([]byte, error) { return d, nil }
