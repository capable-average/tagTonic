package cmd

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"tagTonic/config"
	"tagTonic/enrich"
	"tagTonic/fetcher"
	"tagTonic/mp3"

	"github.com/schollz/progressbar/v3"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

var (
	batchDir        string
	batchPattern    string
	batchLyrics     bool
	batchArtwork    bool
	batchRecursive  bool
	batchForce      bool
	batchWorkers    int
	batchNoProgress bool
)

// BatchOptions configures a CLI batch enrichment run without reading global flags.
type BatchOptions struct {
	Workers    int
	Lyrics     bool
	Artwork    bool
	Force      bool
	NoProgress bool
}

var batchCmd = &cobra.Command{
	Use:   "batch",
	Short: "Batch process MP3 files",
	Long: `Process multiple MP3 files in a directory.

Exit codes:
  0  All files processed without operational errors (including files with
     existing metadata or metadata genuinely unavailable from providers).
  1  One or more operational errors occurred (invalid arguments, file
     read/write failures, or provider/network/parse errors).

Examples:
  tagTonic batch --dir ./music/ --lyrics --artwork
  tagTonic batch --dir ./music/ --pattern "*.mp3" --lyrics
  tagTonic batch --dir ./music/ --recursive --artwork`,
	Run: func(cmd *cobra.Command, args []string) {
		if !batchLyrics && !batchArtwork {
			logrus.Info("No action flags provided (use --lyrics and/or --artwork)")
			return
		}
		if batchDir == "" {
			logrus.Fatal("Directory is required. Use --dir flag")
		}

		if _, err := os.Stat(batchDir); os.IsNotExist(err) {
			logrus.Fatalf("Directory does not exist: %s", batchDir)
		}

		files, err := findMP3Files(batchDir, batchPattern, batchRecursive)
		if err != nil {
			logrus.Fatalf("Failed to find MP3 files: %v", err)
		}

		if len(files) == 0 {
			logrus.Info("No MP3 files found")
			return
		}

		logrus.Infof("Found %d MP3 files to process with %d workers", len(files), batchWorkers)

		var bar *progressbar.ProgressBar
		if !batchNoProgress {
			bar = progressbar.NewOptions(len(files),
				progressbar.OptionSetDescription("Processing MP3 files"),
				progressbar.OptionSetWidth(50),
				progressbar.OptionShowCount(),
				progressbar.OptionShowIts(),
				progressbar.OptionSetItsString("files"),
				progressbar.OptionThrottle(100),
				progressbar.OptionShowElapsedTimeOnFinish(),
				progressbar.OptionSetRenderBlankState(true),
			)
		}

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		opts := BatchOptions{
			Workers:    batchWorkers,
			Lyrics:     batchLyrics,
			Artwork:    batchArtwork,
			Force:      batchForce,
			NoProgress: batchNoProgress,
		}

		stats := processBatchConcurrently(ctx, files, opts, bar)

		if bar != nil {
			bar.Finish()
		}

		logrus.Infof("Batch complete: processed=%d updated=%d skipped=%d unavailable=%d errors=%d",
			stats.processed, stats.updated, stats.skipped, stats.unavailable, stats.errors)

		if stats.errors > 0 || ctx.Err() != nil {
			os.Exit(1)
		}
	},
}

func init() {
	rootCmd.AddCommand(batchCmd)

	batchCmd.Flags().StringVar(&batchDir, "dir", "", "Directory containing MP3 files")
	batchCmd.Flags().StringVar(&batchPattern, "pattern", "*.mp3", "File pattern to match")
	batchCmd.Flags().BoolVar(&batchLyrics, "lyrics", false, "Fetch lyrics for all files")
	batchCmd.Flags().BoolVar(&batchArtwork, "artwork", false, "Fetch artwork for all files")
	batchCmd.Flags().BoolVar(&batchRecursive, "recursive", false, "Search recursively in subdirectories")
	batchCmd.Flags().BoolVar(&batchForce, "force", false, "Force overwrite existing lyrics or artwork")
	batchCmd.Flags().IntVar(&batchWorkers, "workers", 5, "Number of concurrent workers (1-20)")
	batchCmd.Flags().BoolVar(&batchNoProgress, "no-progress", false, "Disable progress bar and show detailed logs")

	batchCmd.MarkFlagRequired("dir")
}

func findMP3Files(dir, pattern string, recursive bool) ([]string, error) {
	var files []string

	walkFunc := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() && !recursive && path != dir {
			return filepath.SkipDir
		}

		if !info.IsDir() {
			matched, err := filepath.Match(pattern, info.Name())
			if err != nil {
				return err
			}
			if matched {
				files = append(files, path)
			}
		}

		return nil
	}

	err := filepath.Walk(dir, walkFunc)
	return files, err
}

type BatchStats struct {
	processed   int
	updated     int
	skipped     int
	unavailable int
	errors      int
	mu          sync.Mutex
}

func (s *BatchStats) incrementProcessed() {
	s.mu.Lock()
	s.processed++
	s.mu.Unlock()
}

func (s *BatchStats) incrementUpdated() {
	s.mu.Lock()
	s.updated++
	s.mu.Unlock()
}

func (s *BatchStats) incrementSkipped() {
	s.mu.Lock()
	s.skipped++
	s.mu.Unlock()
}

func (s *BatchStats) incrementUnavailable() {
	s.mu.Lock()
	s.unavailable++
	s.mu.Unlock()
}

func (s *BatchStats) incrementErrors() {
	s.mu.Lock()
	s.errors++
	s.mu.Unlock()
}

type FileJob struct {
	filepath string
}

func processBatchConcurrently(ctx context.Context, files []string, opts BatchOptions, bar *progressbar.ProgressBar) *BatchStats {
	numWorkers := opts.Workers
	if numWorkers < 1 {
		numWorkers = 1
	}
	if numWorkers > 20 {
		numWorkers = 20
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		logrus.Debugf("Failed to load config, using defaults: %v", err)
		cfg = config.DefaultConfig()
	}

	stats := &BatchStats{}
	jobs := make(chan FileJob, len(files))
	results := make(chan enrich.Result, len(files))

	enrichOpts := enrich.Options{
		Lyrics:  opts.Lyrics,
		Artwork: opts.Artwork,
		Force:   opts.Force,
	}

	var wg sync.WaitGroup
	for i := 0; i < numWorkers; i++ {
		wg.Add(1)
		go worker(ctx, jobs, results, &wg, cfg, enrichOpts)
	}

	go func() {
		defer close(jobs)
		for _, file := range files {
			select {
			case jobs <- FileJob{filepath: file}:
			case <-ctx.Done():
				return
			}
		}
	}()

	go func() {
		wg.Wait()
		close(results)
	}()

	for result := range results {
		stats.incrementProcessed()

		if bar != nil {
			bar.Add(1)
		}

		if result.HasOperationalError() {
			stats.incrementErrors()
			if result.WasUpdated() {
				stats.incrementUpdated()
			}
			if bar != nil {
				bar.Describe(filepath.Base(result.FilePath) + " - ERROR")
			} else {
				logrus.Errorf("Failed to process %s: %v", filepath.Base(result.FilePath), result.CombinedError())
			}
		} else if result.WasUpdated() {
			stats.incrementUpdated()
			if bar != nil && logrus.GetLevel() >= logrus.DebugLevel {
				bar.Describe(filepath.Base(result.FilePath) + " - UPDATED")
			} else if bar == nil {
				logrus.Infof("Updated: %s (lyrics=%s, artwork=%s)",
					filepath.Base(result.FilePath), result.LyricsOutcome, result.ArtworkOutcome)
			}
		} else if result.HasUnavailable() {
			stats.incrementUnavailable()
			if bar != nil && logrus.GetLevel() >= logrus.DebugLevel {
				bar.Describe(filepath.Base(result.FilePath) + " - UNAVAILABLE")
			} else if bar == nil {
				logrus.Infof("Unavailable: %s (lyrics=%s, artwork=%s)",
					filepath.Base(result.FilePath), result.LyricsOutcome, result.ArtworkOutcome)
			}
		} else {
			stats.incrementSkipped()
			if bar != nil && logrus.GetLevel() >= logrus.DebugLevel {
				bar.Describe(filepath.Base(result.FilePath) + " - SKIPPED")
			} else if bar == nil {
				logrus.Debugf("Skipped: %s", filepath.Base(result.FilePath))
			}
		}
	}

	return stats
}

func worker(ctx context.Context, jobs <-chan FileJob, results chan<- enrich.Result, wg *sync.WaitGroup, cfg *config.Config, opts enrich.Options) {
	defer wg.Done()

	editor := mp3.NewTagEditor()

	var lyricsFetcher fetcher.LyricsFetcher
	if cfg.GeniusAPIKey != "" {
		lyricsFetcher = fetcher.NewLyricsFetcherWithConfig(cfg.GeniusAPIKey)
	} else {
		lyricsFetcher = fetcher.NewLyricsFetcher()
	}

	artworkFetcher := fetcher.NewArtworkFetcher()
	svc := enrich.NewService(editor, lyricsFetcher, artworkFetcher)

	for job := range jobs {
		if ctx.Err() != nil {
			return
		}
		results <- svc.EnrichFile(ctx, job.filepath, opts)
	}
}
