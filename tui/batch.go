package tui

import (
	"errors"
	"fmt"
	"strings"
	"tagTonic/fetcher"
	"tagTonic/mp3"
	"tagTonic/utils"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) processBatchLyrics(filePaths []string, index int) tea.Cmd {
	if index >= len(filePaths) {
		return nil
	}
	return a.processBatchFile(filePaths[index], true, false)
}

func (a *App) processBatchArtwork(filePaths []string, index int) tea.Cmd {
	if index >= len(filePaths) {
		return nil
	}
	return a.processBatchFile(filePaths[index], false, true)
}

func (a *App) processBatchBoth(filePaths []string, index int) tea.Cmd {
	if index >= len(filePaths) {
		return nil
	}
	return a.processBatchFile(filePaths[index], true, true)
}

func (a *App) processBatchFile(filePath string, wantLyrics, wantArtwork bool) tea.Cmd {
	geniusKey := ""
	if a.config != nil {
		geniusKey = a.config.GeniusAPIKey
	}

	return func() tea.Msg {
		te := mp3.NewTagEditor()
		var lf fetcher.LyricsFetcher
		if geniusKey != "" {
			lf = fetcher.NewLyricsFetcherWithConfig(geniusKey)
		} else {
			lf = fetcher.NewLyricsFetcher()
		}
		af := fetcher.NewArtworkFetcher()

		return runBatchFile(filePath, te, lf, af, wantLyrics, wantArtwork)
	}
}

func runBatchFile(filePath string, te mp3.TagEditor, lf fetcher.LyricsFetcher, af fetcher.ArtworkFetcher, wantLyrics, wantArtwork bool) BatchProcessMsg {
	msg := BatchProcessMsg{
		FilePath:       filePath,
		LyricsOutcome:  fetcher.OutcomeNotRequested,
		ArtworkOutcome: fetcher.OutcomeNotRequested,
	}

	tags, err := te.ReadTags(filePath)
	if err != nil {
		msg.Error = err
		return msg
	}

	sourceTitle := tags.Title
	if strings.TrimSpace(sourceTitle) == "" {
		sourceTitle = utils.DeriveTitleFromFilename(filePath)
	}

	updates := mp3.TagUpdates{}
	var errs []error

	if wantLyrics {
		lyrics, lErr := lf.Fetch(sourceTitle, tags.Artist)
		if lErr == nil && lyrics != "" {
			updates.Lyrics = lyrics
			msg.LyricsOutcome = fetcher.OutcomeUpdated
		} else if errors.Is(lErr, fetcher.ErrNotFound) || (lErr == nil && lyrics == "") {
			msg.LyricsOutcome = fetcher.OutcomeUnavailable
		} else {
			msg.LyricsOutcome = fetcher.OutcomeFetchFailed
			errs = append(errs, fmt.Errorf("lyrics: %w", lErr))
		}
	}

	if wantArtwork {
		artwork, aErr := af.Fetch(sourceTitle, tags.Artist, tags.Album)
		if aErr == nil && len(artwork) > 0 {
			updates.Artwork = artwork
			msg.ArtworkOutcome = fetcher.OutcomeUpdated
		} else if errors.Is(aErr, fetcher.ErrNotFound) || (aErr == nil && len(artwork) == 0) {
			msg.ArtworkOutcome = fetcher.OutcomeUnavailable
		} else {
			msg.ArtworkOutcome = fetcher.OutcomeFetchFailed
			errs = append(errs, fmt.Errorf("artwork: %w", aErr))
		}
	}

	if updates.Lyrics != "" || len(updates.Artwork) > 0 {
		if wErr := te.EditTags(filePath, updates); wErr != nil {
			if msg.LyricsOutcome == fetcher.OutcomeUpdated {
				msg.LyricsOutcome = fetcher.OutcomeWriteFailed
			}
			if msg.ArtworkOutcome == fetcher.OutcomeUpdated {
				msg.ArtworkOutcome = fetcher.OutcomeWriteFailed
			}
			errs = append(errs, fmt.Errorf("write: %w", wErr))
		}
	}

	if len(errs) > 0 {
		msg.Error = errors.Join(errs...)
		msg.Success = false
		return msg
	}

	if msg.LyricsOutcome == fetcher.OutcomeUpdated || msg.ArtworkOutcome == fetcher.OutcomeUpdated {
		msg.Success = true
		return msg
	}

	msg.Unavailable = true
	return msg
}
