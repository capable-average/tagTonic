package tui

import (
	"testing"

	"github.com/capable-average/tagTonic/mp3"
	tea "github.com/charmbracelet/bubbletea"
)

func TestAppModeTransitions(t *testing.T) {
	app := NewApp(t.TempDir())
	if app.currentMode != FileBrowserMode {
		t.Fatalf("expected initial FileBrowserMode, got %v", app.currentMode)
	}

	// '?' toggles HelpMode, 'esc' returns to previous mode.
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if app.currentMode != HelpMode {
		t.Fatalf("expected HelpMode after '?', got %v", app.currentMode)
	}
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.currentMode != FileBrowserMode {
		t.Fatalf("expected FileBrowserMode after Esc, got %v", app.currentMode)
	}

	// 'e' in TagEditMode opens FieldEditMode, Esc cancels.
	app.currentMode = TagEditMode
	app.tagEditor.LoadTags(&mp3.MP3Tags{Title: "Song", Artist: "Artist"})
	app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	if app.currentMode != FieldEditMode {
		t.Fatalf("expected FieldEditMode after 'e', got %v", app.currentMode)
	}
	app.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if app.currentMode != TagEditMode {
		t.Fatalf("expected TagEditMode after Esc, got %v", app.currentMode)
	}
}

func TestTagEditor_UndoRedoAndValidation(t *testing.T) {
	te := NewTagEditor()
	te.LoadTags(&mp3.MP3Tags{Title: "Original", Artist: "Artist", Year: 2020})

	te.StartEditing(FieldTitle)
	te.UpdateEditBuffer("Updated")
	te.StopEditing()

	if te.GetFields()[0].Value != "Updated" || !te.IsDirty() {
		t.Fatalf("expected Updated and dirty")
	}
	if !te.Undo() || te.GetFields()[0].Value != "Original" {
		t.Fatalf("expected Undo to restore Original")
	}
	if !te.Redo() || te.GetFields()[0].Value != "Updated" {
		t.Fatalf("expected Redo to restore Updated")
	}

	te.StartEditing(FieldYear)
	te.UpdateEditBuffer("not-a-year")
	te.StopEditing()
	if !te.HasValidationErrors() {
		t.Fatalf("expected validation error for non-numeric year")
	}
}

func TestTagEditor_SaveTagsClearsFields(t *testing.T) {
	stub := &stubSingleEditor{}
	te := &TagEditor{
		validationErrs: make(map[string]string),
		tagEditor:      stub,
	}
	te.LoadTags(&mp3.MP3Tags{
		Title:  "Old Title",
		Artist: "Keep Artist",
		Year:   2022,
		Lyrics: "Old Lyrics",
	})

	te.StartEditing(FieldTitle)
	te.UpdateEditBuffer("")
	te.StopEditing()

	te.StartEditing(FieldYear)
	te.UpdateEditBuffer("")
	te.StopEditing()

	te.UpdateLyrics("")

	if err := te.SaveTags("song.mp3"); err != nil {
		t.Fatalf("SaveTags: %v", err)
	}
	if len(stub.saved) != 1 {
		t.Fatalf("expected 1 EditTags call, got %d", len(stub.saved))
	}
	u := stub.saved[0]
	if !u.ClearTitle || !u.ClearYear || !u.ClearLyrics || u.ClearArtist {
		t.Fatalf("unexpected clear flags: %+v", u)
	}
}

type stubSingleEditor struct {
	saved []mp3.TagUpdates
}

func (s *stubSingleEditor) ReadTags(string) (*mp3.MP3Tags, error) { return &mp3.MP3Tags{}, nil }
func (s *stubSingleEditor) EditTags(_ string, u mp3.TagUpdates) error {
	s.saved = append(s.saved, u)
	return nil
}
func (s *stubSingleEditor) ValidateArtwork([]byte) error                     { return nil }
func (s *stubSingleEditor) ResizeArtwork(d []byte, _, _ int) ([]byte, error) { return d, nil }

func TestBulkTagEditor_GetUpdatesClearsEnabledEmptyFields(t *testing.T) {
	bte := NewBulkTagEditor()
	bte.title = ""
	bte.enabledFields[FieldTitle] = true
	bte.artist = "<multiple values>"
	bte.enabledFields[FieldArtist] = true
	bte.album = "Keep Album"
	bte.enabledFields[FieldAlbum] = false
	bte.year = 0
	bte.enabledFields[FieldYear] = true

	u := bte.GetUpdates()
	if !u.ClearTitle || !u.ClearYear {
		t.Fatalf("expected ClearTitle and ClearYear to be true, got %+v", u)
	}
	if u.ClearArtist || u.Artist != "" || u.ClearAlbum || u.Album != "" {
		t.Fatalf("unexpected updates for <multiple values> or disabled fields: %+v", u)
	}
}
