package enrich

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
	"github.com/capable-average/tagTonic/utils"

	"github.com/sirupsen/logrus"
)

// Options configures a metadata enrichment operation for a single file.
type Options struct {
	Lyrics       bool
	Artwork      bool
	Force        bool
	ClearLyrics  bool
	ClearArtwork bool
	Repair       bool
}

// Result describes the per-field outcomes and any errors for an enriched file.
type Result struct {
	FilePath       string
	LyricsOutcome  fetcher.MetadataOutcome
	ArtworkOutcome fetcher.MetadataOutcome
	ReadErr        error
	WriteErr       error
	LyricsErr      error
	ArtworkErr     error
}

// HasOperationalError reports whether reading, fetching, or writing failed operationally.
func (r Result) HasOperationalError() bool {
	return r.ReadErr != nil || r.WriteErr != nil ||
		r.LyricsOutcome.IsFailure() || r.ArtworkOutcome.IsFailure()
}

// WasUpdated reports whether at least one metadata field was written to the file.
func (r Result) WasUpdated() bool {
	return r.LyricsOutcome == fetcher.OutcomeUpdated || r.ArtworkOutcome == fetcher.OutcomeUpdated
}

// HasUnavailable reports whether at least one requested metadata field was unavailable.
func (r Result) HasUnavailable() bool {
	return r.LyricsOutcome == fetcher.OutcomeUnavailable || r.ArtworkOutcome == fetcher.OutcomeUnavailable
}

// CombinedError joins any operational errors encountered while processing the file.
func (r Result) CombinedError() error {
	var errs []error
	if r.ReadErr != nil {
		errs = append(errs, fmt.Errorf("read: %w", r.ReadErr))
	}
	if r.LyricsOutcome.IsFailure() && r.LyricsErr != nil {
		errs = append(errs, fmt.Errorf("lyrics: %w", r.LyricsErr))
	}
	if r.ArtworkOutcome.IsFailure() && r.ArtworkErr != nil {
		errs = append(errs, fmt.Errorf("artwork: %w", r.ArtworkErr))
	}
	if r.WriteErr != nil {
		errs = append(errs, fmt.Errorf("write: %w", r.WriteErr))
	}
	return errors.Join(errs...)
}

// Service coordinates reading tags, fetching missing metadata, and writing updates.
type Service struct {
	editor   mp3.TagEditor
	lyrics   fetcher.LyricsFetcher
	artwork  fetcher.ArtworkFetcher
	repairer func(context.Context, string) error
}

// NewService creates a metadata enrichment Service with injected dependencies.
func NewService(editor mp3.TagEditor, lyrics fetcher.LyricsFetcher, artwork fetcher.ArtworkFetcher) *Service {
	return &Service{
		editor:   editor,
		lyrics:   lyrics,
		artwork:  artwork,
		repairer: mp3.RepairMP3,
	}
}

// EnrichFile reads tags from filePath, fetches requested metadata, and writes updates.
func (s *Service) EnrichFile(ctx context.Context, filePath string, opts Options) Result {
	if ctx == nil {
		ctx = context.Background()
	}

	result := Result{
		FilePath:       filePath,
		LyricsOutcome:  fetcher.OutcomeNotRequested,
		ArtworkOutcome: fetcher.OutcomeNotRequested,
	}

	if err := ctx.Err(); err != nil {
		result.ReadErr = err
		return result
	}

	repaired := false
	tags, err := s.editor.ReadTags(filePath)
	if err != nil && opts.Repair && ctx.Err() == nil && s.repairer != nil {
		if rErr := s.repairer(ctx, filePath); rErr == nil {
			repaired = true
			tags, err = s.editor.ReadTags(filePath)
		} else {
			err = fmt.Errorf("%w (repair failed: %v)", err, rErr)
		}
	}
	if err != nil {
		result.ReadErr = err
		return result
	}

	updates := mp3.TagUpdates{
		ClearLyrics:  opts.ClearLyrics,
		ClearArtwork: opts.ClearArtwork,
	}

	sourceTitle := tags.Title
	if strings.TrimSpace(sourceTitle) == "" {
		sourceTitle = utils.DeriveTitleFromFilename(filePath)
		logrus.Debugf("Derived title from filename (%s): %s", filepath.Base(filePath), sourceTitle)
	}
	sourceArtist := tags.Artist

	var fetchWg sync.WaitGroup
	var lyricsText string
	var lyricsErr error
	var artworkData []byte
	var artworkErr error

	needLyrics := opts.Lyrics && (opts.Force || tags.Lyrics == "")
	if opts.Lyrics && !needLyrics {
		result.LyricsOutcome = fetcher.OutcomeAlreadyPresent
		logrus.Debugf("Lyrics already present for %s (skip; force to overwrite)", filepath.Base(filePath))
	}

	needArtwork := opts.Artwork && (opts.Force || len(tags.Artwork) == 0)
	if opts.Artwork && !needArtwork {
		result.ArtworkOutcome = fetcher.OutcomeAlreadyPresent
		logrus.Debugf("Artwork already present for %s (skip; force to overwrite)", filepath.Base(filePath))
	}

	if needLyrics {
		fetchWg.Add(1)
		go func() {
			defer fetchWg.Done()
			lyricsText, lyricsErr = s.lyrics.Fetch(ctx, sourceTitle, sourceArtist)
		}()
	}

	if needArtwork {
		artworkArtist := sourceArtist
		if strings.TrimSpace(tags.AlbumArtist) != "" {
			artworkArtist = tags.AlbumArtist
		}
		fetchWg.Add(1)
		go func() {
			defer fetchWg.Done()
			artworkData, artworkErr = s.artwork.Fetch(ctx, sourceTitle, artworkArtist, tags.Album)
		}()
	}

	fetchWg.Wait()

	if needLyrics {
		if lyricsErr == nil && lyricsText != "" {
			updates.Lyrics = lyricsText
			result.LyricsOutcome = fetcher.OutcomeUpdated
		} else if errors.Is(lyricsErr, fetcher.ErrNotFound) || (lyricsErr == nil && lyricsText == "") {
			result.LyricsOutcome = fetcher.OutcomeUnavailable
			result.LyricsErr = lyricsErr
		} else {
			result.LyricsOutcome = fetcher.OutcomeFetchFailed
			result.LyricsErr = lyricsErr
		}
	}

	if needArtwork {
		if artworkErr == nil && len(artworkData) > 0 {
			updates.Artwork = artworkData
			result.ArtworkOutcome = fetcher.OutcomeUpdated
		} else if errors.Is(artworkErr, fetcher.ErrNotFound) || (artworkErr == nil && len(artworkData) == 0) {
			result.ArtworkOutcome = fetcher.OutcomeUnavailable
			result.ArtworkErr = artworkErr
		} else {
			result.ArtworkOutcome = fetcher.OutcomeFetchFailed
			result.ArtworkErr = artworkErr
		}
	}

	if updates.Lyrics != "" || len(updates.Artwork) > 0 || updates.ClearLyrics || updates.ClearArtwork {
		// Never perform file mutations if the caller's context was cancelled.
		if err := ctx.Err(); err != nil {
			result.WriteErr = err
			if result.LyricsOutcome == fetcher.OutcomeUpdated {
				result.LyricsOutcome = fetcher.OutcomeWriteFailed
			}
			if result.ArtworkOutcome == fetcher.OutcomeUpdated {
				result.ArtworkOutcome = fetcher.OutcomeWriteFailed
			}
			return result
		}

		err := s.editor.EditTags(filePath, updates)
		if err != nil && opts.Repair && !repaired && ctx.Err() == nil && s.repairer != nil && strings.Contains(err.Error(), "failed to open file:") {
			if rErr := s.repairer(ctx, filePath); rErr == nil {
				repaired = true
				err = s.editor.EditTags(filePath, updates)
			} else {
				err = fmt.Errorf("%w (repair failed: %v)", err, rErr)
			}
		}
		if err != nil {
			result.WriteErr = err
			if result.LyricsOutcome == fetcher.OutcomeUpdated {
				result.LyricsOutcome = fetcher.OutcomeWriteFailed
			}
			if result.ArtworkOutcome == fetcher.OutcomeUpdated {
				result.ArtworkOutcome = fetcher.OutcomeWriteFailed
			}
			return result
		}
	}

	return result
}
