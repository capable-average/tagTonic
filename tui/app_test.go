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
