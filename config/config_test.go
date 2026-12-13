package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndSaveConfig_PrimaryAndLegacyPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// Default config when no file exists.
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig default: %v", err)
	}
	if cfg.MaxArtworkSize != 500 || !cfg.EnableImageResize {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Legacy ~/.config/tagTonic/config.yaml fallback.
	legacyDir := filepath.Join(home, ".config", "tagTonic")
	if err := os.MkdirAll(legacyDir, 0755); err != nil {
		t.Fatalf("mkdir legacy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "config.yaml"), []byte("genius_api_key: legacy-key\n"), 0644); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	cfgLegacy, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig legacy: %v", err)
	}
	if cfgLegacy.GeniusAPIKey != "legacy-key" {
		t.Fatalf("expected legacy-key, got %q", cfgLegacy.GeniusAPIKey)
	}

	// SaveConfig writes to ~/.config/tagtonic/config.yaml and takes precedence.
	cfgLegacy.GeniusAPIKey = "new-key"
	cfgLegacy.MaxArtworkSize = 800
	if err := SaveConfig(cfgLegacy); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	cfgNew, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig new: %v", err)
	}
	if cfgNew.GeniusAPIKey != "new-key" || cfgNew.MaxArtworkSize != 800 {
		t.Fatalf("expected saved config to load, got %+v", cfgNew)
	}

	// LoadConfigFrom explicit path.
	customPath := filepath.Join(t.TempDir(), "custom.yaml")
	if err := os.WriteFile(customPath, []byte("genius_api_key: custom-key\nmax_artwork_size: 640\n"), 0644); err != nil {
		t.Fatalf("write custom: %v", err)
	}
	cfgCustom, err := LoadConfigFrom(customPath)
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if cfgCustom.GeniusAPIKey != "custom-key" || cfgCustom.MaxArtworkSize != 640 {
		t.Fatalf("unexpected custom config: %+v", cfgCustom)
	}
}

func TestValidateConfig(t *testing.T) {
	cfg := DefaultConfig()
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("expected default config to validate: %v", err)
	}

	badLog := DefaultConfig()
	badLog.LogLevel = "verbose"
	if err := ValidateConfig(badLog); err == nil {
		t.Fatalf("expected error for invalid log level")
	}

	badLyrics := DefaultConfig()
	badLyrics.PreferredLyricsSource = "unknown"
	if err := ValidateConfig(badLyrics); err == nil {
		t.Fatalf("expected error for invalid lyrics source")
	}

	badArt := DefaultConfig()
	badArt.PreferredArtworkSource = "unknown"
	if err := ValidateConfig(badArt); err == nil {
		t.Fatalf("expected error for invalid artwork source")
	}
}
