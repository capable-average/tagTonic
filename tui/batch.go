package tui

import (
	"context"
	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"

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
	ctx := a.batchCtx
	if ctx == nil {
		ctx = context.Background()
	}
	batchID := a.batchID
	svc := a.batchService
	if svc == nil {
		geniusKey := ""
		if a.config != nil {
			geniusKey = a.config.GeniusAPIKey
		}
		httpClient := fetcher.NewSharedHTTPClient()
		svc = enrich.NewService(
			mp3.NewTagEditor(),
			fetcher.NewLyricsFetcherWithOptions(geniusKey, httpClient),
			fetcher.NewArtworkFetcherWithClient(httpClient),
		)
	}

	return func() tea.Msg {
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

	// Already present (skipped): do not count as updated.
	msg.Skipped = true
	return msg
}
