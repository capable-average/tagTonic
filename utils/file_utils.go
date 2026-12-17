package utils

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func DeriveTitleFromFilename(filePath string) string {
	base := strings.TrimSuffix(filepath.Base(filePath), filepath.Ext(filePath))
	base = regexp.MustCompile(`(?i)^[0-9]{1,3}[-_. ]+`).ReplaceAllString(base, "")
	base = strings.NewReplacer("_", " ", "-", " ").Replace(base)
	fields := strings.Fields(base)
	if len(fields) == 0 {
		return base
	}
	return strings.Join(fields, " ")
}

// SupportedAudioExtensions lists the lowercase file extensions supported by tagtonic.
var SupportedAudioExtensions = []string{".mp3", ".flac"}

// IsSupportedAudioExt reports whether filePath has a supported audio extension
// (matched case-insensitively).
func IsSupportedAudioExt(filePath string) bool {
	ext := strings.ToLower(filepath.Ext(filePath))
	for _, supported := range SupportedAudioExtensions {
		if ext == supported {
			return true
		}
	}
	return false
}

// ValidateAudioFile checks that filePath exists, is a regular file (not a directory),
// and has a supported audio extension.
func ValidateAudioFile(filePath string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file does not exist: %s", filePath)
		}
		return fmt.Errorf("failed to inspect file %s: %w", filePath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("path is a directory, not an audio file: %s", filePath)
	}
	if !IsSupportedAudioExt(filePath) {
		return fmt.Errorf("unsupported audio file %s (supported: %s)", filePath, strings.Join(SupportedAudioExtensions, ", "))
	}
	return nil
}

// ValidateMP3File checks that filePath exists and has a .mp3 extension (case-insensitive).
func ValidateMP3File(filePath string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("file does not exist: %s", filePath)
		}
		return fmt.Errorf("failed to inspect file %s: %w", filePath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("path is a directory, not an MP3: %s", filePath)
	}
	if !strings.EqualFold(filepath.Ext(filePath), ".mp3") {
		return fmt.Errorf("file is not an MP3: %s", filePath)
	}
	return nil
}
