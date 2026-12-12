package cmd

import (
	"errors"
	"testing"

	"tagTonic/fetcher"
	"tagTonic/mp3"
)

type stubTagEditor struct {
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
	s.edited = append(s.edited, updates)
	return s.editErr
}

func (s *stubTagEditor) ValidateArtwork(data []byte) error                   { return nil }
func (s *stubTagEditor) ResizeArtwork(data []byte, w, h int) ([]byte, error) { return data, nil }

type stubLyricsFetcher struct {
	lyrics string
	err    error
}

func (s stubLyricsFetcher) Fetch(title, artist string) (string, error) {
	return s.lyrics, s.err
}

type stubArtworkFetcher struct {
	art []byte
	err error
}

func (s stubArtworkFetcher) Fetch(title, artist, album string) ([]byte, error) {
	return s.art, s.err
}

func TestProcessFile_PartialSuccessAndOutcomes(t *testing.T) {
	editor := &stubTagEditor{
		tags: &mp3.MP3Tags{Title: "Track", Artist: "Artist", Album: "Album"},
	}
	lf := stubLyricsFetcher{lyrics: "la la la"}
	af := stubArtworkFetcher{err: errors.New("network timeout")}

	res := processFile("song.mp3", editor, lf, af, true, true, false)

	if res.lyricsOutcome != fetcher.OutcomeUpdated {
		t.Fatalf("expected lyrics OutcomeUpdated, got %v", res.lyricsOutcome)
	}
	if res.artworkOutcome != fetcher.OutcomeFetchFailed {
		t.Fatalf("expected artwork OutcomeFetchFailed, got %v", res.artworkOutcome)
	}
	if !res.hasOperationalError() || !res.wasUpdated() {
		t.Fatalf("expected both hasOperationalError and wasUpdated to be true")
	}
	if len(editor.edited) != 1 || editor.edited[0].Lyrics != "la la la" {
		t.Fatalf("expected successful lyrics update to still be written, got %+v", editor.edited)
	}
}

func TestProcessFile_UnavailableIsNotOperationalError(t *testing.T) {
	editor := &stubTagEditor{
		tags: &mp3.MP3Tags{Title: "Obscure", Artist: "Unknown", Album: "None"},
	}
	lf := stubLyricsFetcher{err: fetcher.ErrNotFound}
	af := stubArtworkFetcher{err: fetcher.ErrNotFound}

	res := processFile("obscure.mp3", editor, lf, af, true, true, false)

	if res.lyricsOutcome != fetcher.OutcomeUnavailable || res.artworkOutcome != fetcher.OutcomeUnavailable {
		t.Fatalf("unexpected outcomes: lyrics=%v artwork=%v", res.lyricsOutcome, res.artworkOutcome)
	}
	if res.hasOperationalError() {
		t.Fatalf("unavailable metadata should not be treated as operational error")
	}
	if len(editor.edited) != 0 {
		t.Fatalf("expected no EditTags calls when nothing was fetched")
	}
}

func TestProcessFile_WriteFailureMarksUpdatedAsWriteFailed(t *testing.T) {
	editor := &stubTagEditor{
		tags:    &mp3.MP3Tags{Title: "Track", Artist: "Artist"},
		editErr: errors.New("disk full"),
	}
	lf := stubLyricsFetcher{lyrics: "words"}
	af := stubArtworkFetcher{}

	res := processFile("song.mp3", editor, lf, af, true, false, false)
	if res.lyricsOutcome != fetcher.OutcomeWriteFailed {
		t.Fatalf("expected OutcomeWriteFailed, got %v", res.lyricsOutcome)
	}
	if !res.hasOperationalError() {
		t.Fatalf("expected operational error on write failure")
	}
}
