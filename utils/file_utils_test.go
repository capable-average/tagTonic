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

func TestValidateAudioAndMP3File(t *testing.T) {
	dir := t.TempDir()
	mp3Path := filepath.Join(dir, "song.mp3")
	if err := os.WriteFile(mp3Path, []byte("data"), 0644); err != nil {
		t.Fatalf("write mp3: %v", err)
	}
	mixedCasePath := filepath.Join(dir, "track.Mp3")
	if err := os.WriteFile(mixedCasePath, []byte("data"), 0644); err != nil {
		t.Fatalf("write mixed-case mp3: %v", err)
	}
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("data"), 0644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	subDir := filepath.Join(dir, "fake.mp3")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	for _, p := range []string{mp3Path, mixedCasePath} {
		if err := ValidateMP3File(p); err != nil {
			t.Fatalf("ValidateMP3File(%q): %v", p, err)
		}
		if err := ValidateAudioFile(p); err != nil {
			t.Fatalf("ValidateAudioFile(%q): %v", p, err)
		}
	}

	for _, bad := range []string{filepath.Join(dir, "missing.mp3"), txtPath, subDir} {
		if err := ValidateMP3File(bad); err == nil {
			t.Fatalf("expected ValidateMP3File(%q) error", bad)
		}
		if err := ValidateAudioFile(bad); err == nil {
			t.Fatalf("expected ValidateAudioFile(%q) error", bad)
		}
	}
}
