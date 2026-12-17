package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileBrowser_ListsMixedMP3AndFLACCaseInsensitively(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"01.mp3", "02.Mp3", "03.flac", "04.FLAC", "cover.jpg", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	fb := NewFileBrowser(dir)
	var audioNames []string
	for _, e := range fb.entries {
		if e.IsDir {
			continue
		}
		if !e.IsAudio {
			t.Fatalf("unexpected non-audio file in browser entries: %+v", e)
		}
		audioNames = append(audioNames, e.Name)
	}

	want := []string{"01.mp3", "02.Mp3", "03.flac", "04.FLAC"}
	if len(audioNames) != len(want) {
		t.Fatalf("got audio entries %v, want %v", audioNames, want)
	}
	for i := range want {
		if audioNames[i] != want[i] {
			t.Fatalf("audioNames[%d] = %q, want %q", i, audioNames[i], want[i])
		}
	}
}
