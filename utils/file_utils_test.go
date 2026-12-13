package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDeriveTitleFromFilename(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/music/01 - One More Time.mp3", "One More Time"},
		{"/music/02_Aerodynamic_Mix.mp3", "Aerodynamic Mix"},
		{"/music/123.Digital-Love.mp3", "Digital Love"},
		{"/music/PlainSong.mp3", "PlainSong"},
		{"/music/01 - .mp3", ""},
	}

	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			if got := DeriveTitleFromFilename(tc.path); got != tc.want {
				t.Fatalf("DeriveTitleFromFilename(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestValidateMP3File(t *testing.T) {
	dir := t.TempDir()
	mp3Path := filepath.Join(dir, "song.mp3")
	if err := os.WriteFile(mp3Path, []byte("data"), 0644); err != nil {
		t.Fatalf("write mp3: %v", err)
	}
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("data"), 0644); err != nil {
		t.Fatalf("write txt: %v", err)
	}

	if err := ValidateMP3File(mp3Path); err != nil {
		t.Fatalf("expected valid mp3, got %v", err)
	}
	if err := ValidateMP3File(filepath.Join(dir, "missing.mp3")); err == nil {
		t.Fatalf("expected error for missing file")
	}
	if err := ValidateMP3File(txtPath); err == nil {
		t.Fatalf("expected error for non-mp3 extension")
	}
}
