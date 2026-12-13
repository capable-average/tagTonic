package tui

import (
	"context"
	"errors"
	"testing"

	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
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

func (m mockLyrics) Fetch(_ context.Context, _, _ string) (string, error) { return m.lyrics, m.err }

type mockArtwork struct {
	data []byte
	err  error
}

func (m mockArtwork) Fetch(_ context.Context, _, _, _ string) ([]byte, error) { return m.data, m.err }

func TestRunBatchFile_PartialSuccessAndUnavailable(t *testing.T) {
	ed := &mockEditor{tags: &mp3.MP3Tags{Title: "Song", Artist: "Artist"}}
	svc := enrich.NewService(ed, mockLyrics{lyrics: "hello"}, mockArtwork{err: errors.New("502 bad gateway")})
	msg := runBatchFile(context.Background(), "song.mp3", svc, enrich.Options{Lyrics: true, Artwork: true})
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
	svc2 := enrich.NewService(ed2, mockLyrics{err: fetcher.ErrNotFound}, mockArtwork{err: fetcher.ErrNotFound})
	msg2 := runBatchFile(context.Background(), "song.mp3", svc2, enrich.Options{Lyrics: true, Artwork: true})
	if !msg2.Unavailable || msg2.Success || msg2.Error != nil {
		t.Fatalf("expected Unavailable=true, Success=false, Error=nil; got %+v", msg2)
	}

	ed3 := &mockEditor{tags: &mp3.MP3Tags{Title: "Song", Artist: "Artist", Lyrics: "existing", Artwork: []byte{1, 2}}}
	svc3 := enrich.NewService(ed3, mockLyrics{lyrics: "new"}, mockArtwork{data: []byte{3}})
	msg3 := runBatchFile(context.Background(), "song.mp3", svc3, enrich.Options{Lyrics: true, Artwork: true})
	if !msg3.Skipped || msg3.Success || msg3.Unavailable || msg3.Error != nil {
		t.Fatalf("expected Skipped=true, Success=false, Unavailable=false, Error=nil; got %+v", msg3)
	}
}

func TestAppUpdate_IgnoresStaleAsyncMessages(t *testing.T) {
	app := NewApp(".")
	app.currentFile = &FileEntry{Path: "/music/b.mp3", Name: "b.mp3"}
	app.loadRequestID = 2
	app.tagEditor.LoadTags(&mp3.MP3Tags{Title: "Current B", Lyrics: "keep B"})

	// Stale lyrics fetch from file A must not overwrite file B's tags.
	app.Update(LyricsFetchedMsg{
		FilePath: "/music/a.mp3",
		Lyrics:   "stale A",
	})
	if app.mediaManager.GetLyricsPanel().GetLyrics() == "stale A" {
		t.Fatalf("stale LyricsFetchedMsg corrupted current file state")
	}

	// Stale FileLoadedMsg for the same path (A -> B -> A) with old RequestID must be ignored.
	app.Update(FileLoadedMsg{
		RequestID: 1,
		FilePath:  "/music/b.mp3",
		Tags:      &mp3.MP3Tags{Title: "Stale B"},
	})
	if app.tagEditor.GetFields()[0].Value != "Current B" {
		t.Fatalf("stale FileLoadedMsg overwrote current tags: got %q", app.tagEditor.GetFields()[0].Value)
	}

	// Stale batch message from a previous/cancelled batch must be ignored.
	app.isBatchProcessing = true
	app.batchID = 2
	app.Update(BatchProcessMsg{
		BatchID:  1,
		FilePath: "/music/a.mp3",
		Success:  true,
	})
	if app.batchProcessed != 0 {
		t.Fatalf("stale BatchProcessMsg incremented batchProcessed to %d", app.batchProcessed)
	}

	// Stale BatchTagAppliedMsg from a cancelled bulk edit must be ignored.
	app.cancelBatch()
	_, cmd := app.Update(BatchTagAppliedMsg{
		BatchID:  2,
		FilePath: "/music/a.mp3",
		Success:  true,
	})
	if cmd != nil || app.batchProcessed != 0 {
		t.Fatalf("cancelled BatchTagAppliedMsg should be ignored")
	}
}
