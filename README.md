<div align="center">

# tagtonic

Edit MP3 and FLAC tags, pull lyrics and embed album art right from your terminal. Supports Kitty graphics protocol artwork rendering ₍^. .^₎⟆

[Article on dev.to](https://dev.to/capable_average/tagtonic-automating-10-years-of-messy-mp3-metadata-using-go-4b3j)

![tagtonic TUI](assets/main-1.png)

[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8?style=flat&logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

</div>

---

> **Renamed from `tagTonic` → `tagtonic`**: The CLI binary is now `tagtonic`. Existing configs at `~/.config/tagTonic/config.yaml` and `~/.tagTonic.yaml` still load automatically.

## Core Features

- **Interactive TUI** – Bubble Tea with bulk tag editing + Kitty protocol artwork preview
- **Batch Processing** – Concurrent worker pool with album-level artwork caching and rate limiting
- **Smart Fetching** – Grabs lyrics and album-matched artwork from multiple providers using MP3/FLAC metadata

---

## Install

**Prebuilt binaries:** Grab an archive for Linux, macOS, or Windows (`amd64` / `arm64`) from [Releases](https://github.com/capable-average/tagTonic/releases).

**With Go (`go install`):**

```bash
go install github.com/capable-average/tagTonic/cmd/tagtonic@latest
```

**From source:**

```bash
git clone https://github.com/capable-average/tagTonic.git
cd tagTonic
make build          # builds ./build/tagtonic
./build/tagtonic tui
```

![usage gif](assets/usage.gif)

---

## Quick Start

```bash
# Launch the TUI
tagtonic tui

# Edit tags manually
tagtonic edit song.mp3 --title "Song Title" --artist "Artist" --album "Album"

# Fetch lyrics and artwork for one track
tagtonic fetch song.mp3 --lyrics --artwork

# Batch process a music library
tagtonic batch --dir ./music --recursive --lyrics --artwork --workers 5

# Inspect tags (or JSON)
tagtonic show song.mp3 --json
```

---

## Commands Cheat Sheet

| Command | Action | Key Flags |
|---------|--------|-----------|
| `tui` | Launch the interactive UI | – |
| `edit` | Manually set/clear tags | `--title` `--artist` `--album` `--genre` `--year` `--lyrics` `--artwork` `--clear-lyrics` `--clear-artwork` |
| `fetch` | Auto-fetch from APIs | `--lyrics` `--artwork` `--force` `--clear-lyrics` `--clear-artwork` `--repair` |
| `batch` | Process multiple files | `--dir` `--recursive` `--pattern` `--lyrics` `--artwork` `--force` `--workers` `--no-progress` `--repair` |
| `show` | Display current metadata | `--json` `--artwork` |

Press `?` inside the TUI for all keyboard shortcuts, or run `tagtonic <cmd> --help` for CLI flags.

---

## Providers, Behaviour & Config

### Metadata Providers
- **Lyrics:** LRCLIB, Lyrics.ovh, Genius (with API token), ChartLyrics, AZLyrics
- **Artwork:** MusicBrainz (+ Cover Art Archive), iTunes, Deezer (scored by normalized artist/album match, not response speed)

### Skip, Force & Concurrency
- By default, `fetch` and `batch` **skip** lyrics or artwork if already present. Pass `--force` to overwrite.
- `batch` uses `--workers` (`1`–`20`, default `5`) and shares an in-memory album artwork cache + per-provider rate limiters across workers.
- **Exit codes (`batch` & `fetch`):**
  - `0`: Completed without operational errors (including skipped files or metadata genuinely unavailable from providers).
  - `1`: One or more operational errors occurred (invalid args, file read/write failure, or network/provider/parse error).

### Terminal Artwork Rendering
- Uses the **Kitty graphics protocol** in compatible terminals (Kitty, Ghostty, WezTerm, etc.) and falls back when unsupported.

### Configuration
Optional YAML config at `~/.config/tagtonic/config.yaml` (see [config.example.yaml](config.example.yaml)):
- `genius_api_key` – Genius API token (improves lyrics match rate and avoids rate limits)
- `default_directory` – Starting directory in TUI (default `"."`)
- `show_file_size` – Show file sizes in TUI browser (default `true`)
- `max_artwork_size` – Max width/height in px when resizing new artwork (default `500`)
- `enable_image_resize` – Resize new artwork before embedding (default `true`)

### Optional `ffmpeg` Dependency (`--repair`)
- Pass `--repair` to `fetch` or `batch` to losslessly remux MP3s with malformed headers before tagging. Requires `ffmpeg` in `PATH`.

---

## Development

```bash
make build      # Build ./build/tagtonic with version ldflags
make run        # Build + launch TUI
make test       # Run unit tests
make test-race  # Run unit tests with -race
make lint       # Run go vet
make fmt        # Format Go sources
make check      # fmt + lint + test-race
```

---

<div align="center">

## License

MIT © [capable-average](https://github.com/capable-average)
</div>
