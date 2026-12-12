package tui

import (
	"context"
	"tagTonic/enrich"
	"tagTonic/fetcher"
	"tagTonic/mp3"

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
	ctx := a.batchCtx
	if ctx == nil {
		ctx = context.Background()
	}
	batchID := a.batchID

	return func() tea.Msg {
		te := mp3.NewTagEditor()
		var lf fetcher.LyricsFetcher
		if geniusKey != "" {
			lf = fetcher.NewLyricsFetcherWithConfig(geniusKey)
		} else {
			lf = fetcher.NewLyricsFetcher()
		}
		af := fetcher.NewArtworkFetcher()
		svc := enrich.NewService(te, lf, af)

		msg := runBatchFile(ctx, filePath, svc, enrich.Options{
			Lyrics:  wantLyrics,
			Artwork: wantArtwork,
			Force:   false,
		})
		msg.BatchID = batchID
		return msg
	}
}

func runBatchFile(ctx context.Context, filePath string, svc *enrich.Service, opts enrich.Options) BatchProcessMsg {
	res := svc.EnrichFile(ctx, filePath, opts)
	msg := BatchProcessMsg{
		FilePath:       res.FilePath,
		LyricsOutcome:  res.LyricsOutcome,
		ArtworkOutcome: res.ArtworkOutcome,
	}

	if res.HasOperationalError() {
		msg.Error = res.CombinedError()
		msg.Success = false
		return msg
	}

	if res.WasUpdated() {
		msg.Success = true
		return msg
	}

	if res.HasUnavailable() {
		msg.Unavailable = true
		return msg
	}

	// Already present (skipped): treat as non-error completion in TUI batch.
	msg.Success = true
	return msg
}
