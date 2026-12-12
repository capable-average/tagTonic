package tui

import (
	"errors"
	"testing"

	"tagTonic/fetcher"
	"tagTonic/mp3"
)

type mockEditor struct {
	tags    *mp3.MP3Tags
	editErr error
	edited  []mp3.TagUpdates
}

func (m *mockEditor) ReadTags(string) (*mp3.MP3Tags, error) { return m.tags, nil }
func (m *mockEditor) EditTags(_ string, u mp3.TagUpdates) error {
	m.edited = append(m.edited, u)
	return m.editErr
}
func (m *mockEditor) ValidateArtwork([]byte) error                     { return nil }
func (m *mockEditor) ResizeArtwork(d []byte, _, _ int) ([]byte, error) { return d, nil }

type mockLyrics struct {
	lyrics string
	err    error
}

func (m mockLyrics) Fetch(string, string) (string, error) { return m.lyrics, m.err }

type mockArtwork struct {
	data []byte
	err  error
}

func (m mockArtwork) Fetch(string, string, string) ([]byte, error) { return m.data, m.err }

func TestRunBatchFile_PartialSuccessAndUnavailable(t *testing.T) {
	ed := &mockEditor{tags: &mp3.MP3Tags{Title: "Song", Artist: "Artist"}}
	msg := runBatchFile("song.mp3", ed, mockLyrics{lyrics: "hello"}, mockArtwork{err: errors.New("502 bad gateway")}, true, true)
	if msg.Success {
		t.Fatalf("expected Success=false when artwork fetch failed")
	}
	if msg.LyricsOutcome != fetcher.OutcomeUpdated || msg.ArtworkOutcome != fetcher.OutcomeFetchFailed {
		t.Fatalf("unexpected outcomes: lyrics=%v artwork=%v", msg.LyricsOutcome, msg.ArtworkOutcome)
	}
	if len(ed.edited) != 1 || ed.edited[0].Lyrics != "hello" {
		t.Fatalf("expected partial lyrics update to be written")
	}

	ed2 := &mockEditor{tags: &mp3.MP3Tags{Title: "Song", Artist: "Artist"}}
	msg2 := runBatchFile("song.mp3", ed2, mockLyrics{err: fetcher.ErrNotFound}, mockArtwork{err: fetcher.ErrNotFound}, true, true)
	if !msg2.Unavailable || msg2.Success || msg2.Error != nil {
		t.Fatalf("expected Unavailable=true, Success=false, Error=nil; got %+v", msg2)
	}
}
