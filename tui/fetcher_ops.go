package tui

import (
	"context"
	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
	"github.com/capable-average/tagTonic/utils"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

func (a *App) beginSingleFetchContext() context.Context {
	if a.fetchCancel != nil {
		a.fetchCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.fetchCancel = cancel
	return ctx
}

func (a *App) currentFetchMetadata() (title, artist, album string) {
	fields := a.tagEditor.GetFields()
	for _, field := range fields {
		switch field.Name {
		case "Title":
			title = field.Value
		case "Artist":
			artist = field.Value
		case "Album":
			album = field.Value
		}
	}
	if strings.TrimSpace(title) == "" && a.currentFile != nil {
		title = utils.DeriveTitleFromFilename(a.currentFile.Path)
	}
	return title, artist, album
}

func (a *App) fetchBoth() tea.Cmd {
	if a.currentFile == nil {
		return nil
	}

	ctx := a.beginSingleFetchContext()
	title, artist, album := a.currentFetchMetadata()

	cmds := []tea.Cmd{
		a.mediaManager.FetchLyrics(ctx, a.currentFile.Path, title, artist),
		a.mediaManager.FetchArtwork(ctx, a.currentFile.Path, title, artist, album),
		a.setStatus("Fetching lyrics and artwork...", 2),
	}

	return tea.Batch(cmds...)
}

func (a *App) fetchLyricsOnly() tea.Cmd {
	if a.currentFile == nil {
		return nil
	}

	ctx := a.beginSingleFetchContext()
	title, artist, _ := a.currentFetchMetadata()

	return tea.Batch(
		a.mediaManager.FetchLyrics(ctx, a.currentFile.Path, title, artist),
		a.setStatus("Fetching lyrics...", 2),
	)
}

func (a *App) fetchArtworkOnly() tea.Cmd {
	if a.currentFile == nil {
		return nil
	}

	ctx := a.beginSingleFetchContext()
	title, artist, album := a.currentFetchMetadata()

	return tea.Batch(
		a.mediaManager.FetchArtwork(ctx, a.currentFile.Path, title, artist, album),
		a.setStatus("Fetching artwork...", 2),
	)
}

func (a *App) startBatchContext() {
	if a.batchCancel != nil {
		a.batchCancel()
	}
	a.batchID++
	a.batchCtx, a.batchCancel = context.WithCancel(context.Background())
	a.batchService = nil
}

func (a *App) initBatchService() {
	geniusKey := ""
	maxArtworkSize := 500
	enableResize := true
	if a.config != nil {
		geniusKey = a.config.GeniusAPIKey
		if a.config.MaxArtworkSize > 0 {
			maxArtworkSize = a.config.MaxArtworkSize
		}
		enableResize = a.config.EnableImageResize
	}

	httpClient := fetcher.NewSharedHTTPClient()
	te := mp3.NewTagEditorWithOptions(maxArtworkSize, enableResize)
	lf := fetcher.NewLyricsFetcherWithOptions(geniusKey, httpClient)
	af := fetcher.NewCachedArtworkFetcher(a.batchCtx, fetcher.NewArtworkFetcherWithClient(httpClient), 0)
	a.batchService = enrich.NewService(te, lf, af)
}

func (a *App) batchFetchLyrics() tea.Cmd {
	selectedFiles := a.fileBrowser.GetSelectedFiles()
	if len(selectedFiles) == 0 {
		return a.setStatus("No files selected", 2)
	}

	a.startBatchContext()
	a.initBatchService()
	a.isBatchProcessing = true
	a.batchTotal = len(selectedFiles)
	a.batchProcessed = 0
	a.batchSucceeded = 0
	a.batchSkipped = 0
	a.batchUnavailable = 0
	a.batchFailed = 0
	a.batchFilePaths = selectedFiles
	a.batchMode = "lyrics"

	return a.processBatchLyrics(selectedFiles, 0)
}

func (a *App) batchFetchArtwork() tea.Cmd {
	selectedFiles := a.fileBrowser.GetSelectedFiles()
	if len(selectedFiles) == 0 {
		return a.setStatus("No files selected", 2)
	}

	a.startBatchContext()
	a.initBatchService()
	a.isBatchProcessing = true
	a.batchTotal = len(selectedFiles)
	a.batchProcessed = 0
	a.batchSucceeded = 0
	a.batchSkipped = 0
	a.batchUnavailable = 0
	a.batchFailed = 0
	a.batchFilePaths = selectedFiles
	a.batchMode = "artwork"

	return a.processBatchArtwork(selectedFiles, 0)
}

func (a *App) batchFetchBoth() tea.Cmd {
	selectedFiles := a.fileBrowser.GetSelectedFiles()
	if len(selectedFiles) == 0 {
		return a.setStatus("No files selected", 2)
	}

	a.startBatchContext()
	a.initBatchService()
	a.isBatchProcessing = true
	a.batchTotal = len(selectedFiles)
	a.batchProcessed = 0
	a.batchSucceeded = 0
	a.batchSkipped = 0
	a.batchUnavailable = 0
	a.batchFailed = 0
	a.batchFilePaths = selectedFiles
	a.batchMode = "both"

	return a.processBatchBoth(selectedFiles, 0)
}

func (a *App) applyBulkTags() tea.Cmd {
	if !a.bulkTagEditor.HasEnabledFields() {
		return a.setStatus("No fields enabled for bulk editing", 2)
	}

	if a.bulkTagEditor.HasValidationErrors() {
		return a.setStatus("Cannot apply: validation errors present", 2)
	}

	selectedFiles := a.fileBrowser.GetSelectedFiles()
	if len(selectedFiles) == 0 {
		return a.setStatus("No files selected", 2)
	}

	a.startBatchContext()
	a.isBatchProcessing = true
	a.batchTotal = len(selectedFiles)
	a.batchProcessed = 0
	a.batchSucceeded = 0
	a.batchSkipped = 0
	a.batchUnavailable = 0
	a.batchFailed = 0
	a.batchFilePaths = selectedFiles

	return a.applyBulkTagsToFile(selectedFiles[0])
}

func (a *App) applyBulkTagsToFile(filePath string) tea.Cmd {
	batchID := a.batchID
	updates := a.bulkTagEditor.GetUpdates()
	return func() tea.Msg {
		te := mp3.NewTagEditor()

		err := te.EditTags(filePath, updates)
		if err != nil {
			return BatchTagAppliedMsg{
				BatchID:  batchID,
				FilePath: filePath,
				Success:  false,
				Error:    err,
			}
		}

		return BatchTagAppliedMsg{
			BatchID:  batchID,
			FilePath: filePath,
			Success:  true,
			Error:    nil,
		}
	}
}
