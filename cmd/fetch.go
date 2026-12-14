package cmd

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/capable-average/tagTonic/config"
	"github.com/capable-average/tagTonic/enrich"
	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
	"github.com/capable-average/tagTonic/utils"

	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

var (
	fetchLyrics       bool
	fetchArtwork      bool
	force             bool
	clearLyricsFetch  bool
	clearArtworkFetch bool
	fetchRepair       bool
)

var fetchCmd = &cobra.Command{
	Use:   "fetch [file]",
	Short: "Fetch lyrics and artwork from APIs",
	Long: `Fetch lyrics and artwork from various APIs and embed them into MP3 files.
	
Examples:
  tagtonic fetch song.mp3 --lyrics --artwork
  tagtonic fetch song.mp3 --lyrics
  tagtonic fetch song.mp3 --artwork --force`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		filePath := args[0]

		if err := utils.ValidateMP3File(filePath); err != nil {
			logrus.Fatal(err)
		}
		if fetchRepair {
			if err := mp3.CheckFFmpeg(); err != nil {
				logrus.Fatal(err)
			}
		}

		cfg, err := config.LoadConfigFrom(cfgFile)
		if err != nil {
			logrus.Debugf("Failed to load config, using defaults: %v", err)
			cfg = config.DefaultConfig()
		}

		editor := mp3.NewTagEditorWithOptions(cfg.MaxArtworkSize, cfg.EnableImageResize)

		var lyricsFetcher fetcher.LyricsFetcher
		if cfg.GeniusAPIKey != "" {
			lyricsFetcher = fetcher.NewLyricsFetcherWithConfig(cfg.GeniusAPIKey)
			logrus.Debug("Using Genius API with authentication")
		} else {
			lyricsFetcher = fetcher.NewLyricsFetcher()
			logrus.Debug("Using Genius API without authentication (limited access)")
		}

		artworkFetcher := fetcher.NewArtworkFetcher()
		svc := enrich.NewService(editor, lyricsFetcher, artworkFetcher)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		res := svc.EnrichFile(ctx, filePath, enrich.Options{
			Lyrics:       fetchLyrics,
			Artwork:      fetchArtwork,
			Force:        force,
			ClearLyrics:  clearLyricsFetch,
			ClearArtwork: clearArtworkFetch,
			Repair:       fetchRepair,
		})

		if res.ReadErr != nil {
			logrus.Fatalf("Failed to read current tags: %v", res.ReadErr)
		}

		if fetchLyrics {
			switch res.LyricsOutcome {
			case fetcher.OutcomeAlreadyPresent:
				logrus.Info("Lyrics already present (use --force to overwrite)")
			case fetcher.OutcomeUpdated:
				logrus.Info("Lyrics fetched successfully")
			case fetcher.OutcomeUnavailable:
				logrus.Warnf("Lyrics unavailable: %v", res.LyricsErr)
			case fetcher.OutcomeFetchFailed:
				logrus.Warnf("Failed to fetch lyrics: %v", res.LyricsErr)
			}
		}

		if fetchArtwork {
			switch res.ArtworkOutcome {
			case fetcher.OutcomeAlreadyPresent:
				logrus.Info("Artwork already present (use --force to overwrite)")
			case fetcher.OutcomeUpdated:
				logrus.Info("Artwork fetched successfully")
			case fetcher.OutcomeUnavailable:
				logrus.Warnf("Artwork unavailable: %v", res.ArtworkErr)
			case fetcher.OutcomeFetchFailed:
				logrus.Warnf("Failed to fetch artwork: %v", res.ArtworkErr)
			}
		}

		if res.WriteErr != nil {
			logrus.Fatalf("Failed to update tags: %v", res.WriteErr)
		}

		if res.WasUpdated() || clearLyricsFetch || clearArtworkFetch {
			logrus.Infof("Successfully updated %s", filepath.Base(filePath))
		} else {
			logrus.Info("No new content to update")
		}

		if res.HasOperationalError() {
			os.Exit(1)
		}
	},
}

func init() {
	rootCmd.AddCommand(fetchCmd)

	fetchCmd.Flags().BoolVar(&fetchLyrics, "lyrics", false, "Fetch lyrics")
	fetchCmd.Flags().BoolVar(&fetchArtwork, "artwork", false, "Fetch artwork")
	fetchCmd.Flags().BoolVar(&force, "force", false, "Force overwrite existing content")
	fetchCmd.Flags().BoolVar(&clearLyricsFetch, "clear-lyrics", false, "Remove existing lyrics (no fetch)")
	fetchCmd.Flags().BoolVar(&clearArtworkFetch, "clear-artwork", false, "Remove existing artwork (no fetch)")
	fetchCmd.Flags().BoolVar(&fetchRepair, "repair", false, "Repair malformed MP3 headers losslessly with ffmpeg before tagging")
}
