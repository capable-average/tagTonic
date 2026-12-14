package enrich

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/capable-average/tagTonic/fetcher"
	"github.com/capable-average/tagTonic/mp3"
)

func TestResolveMetadata(t *testing.T) {
	tests := []struct {
		name     string
		filePath string
		tags     *mp3.MP3Tags
		want     ResolvedMetadata
	}{
		{
			name:     "primary frames take precedence",
			filePath: "/music/01 - Ignored.mp3",
			tags: &mp3.MP3Tags{
				Title:           "Track Title",
				TitleSort:       "Title, Track",
				Artist:          "Track Artist",
				ArtistSort:      "Artist, Track",
				AlbumArtist:     "Main Album Artist",
				AlbumArtistSort: "Artist, Main Album",
				Album:           "Main Album",
				AlbumSort:       "Album, Main",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "Track Title", Source: "TIT2", Candidates: []string{"Track Title"}},
				Artist:      ResolvedField{Value: "Track Artist", Source: "TPE1", Candidates: []string{"Track Artist"}},
				AlbumArtist: ResolvedField{Value: "Main Album Artist", Source: "TPE2", Candidates: []string{"Main Album Artist"}},
				Album:       ResolvedField{Value: "Main Album", Source: "TALB", Candidates: []string{"Main Album"}},
			},
		},
		{
			name:     "sweet adeline case: TPE2 fallback for artist",
			filePath: "/music/01 - Sweet Adeline.mp3",
			tags: &mp3.MP3Tags{
				Title:       "Sweet Adeline",
				AlbumArtist: "Elliott Smith",
				Album:       "XO",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "Sweet Adeline", Source: "TIT2", Candidates: []string{"Sweet Adeline"}},
				Artist:      ResolvedField{Value: "Elliott Smith", Source: "TPE2", Candidates: []string{"Elliott Smith"}},
				AlbumArtist: ResolvedField{Value: "Elliott Smith", Source: "TPE2", Candidates: []string{"Elliott Smith"}},
				Album:       ResolvedField{Value: "XO", Source: "TALB", Candidates: []string{"XO"}},
			},
		},
		{
			name:     "pretty mary k case: TSO2 candidates and filename title",
			filePath: "/music/21 - Pretty Mary K (other version).mp3",
			tags: &mp3.MP3Tags{
				Album:           "New Moon",
				AlbumArtistSort: "Smith, Elliott",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "Pretty Mary K (other version)", Source: "filename", Candidates: []string{"Pretty Mary K (other version)"}},
				Artist:      ResolvedField{Value: "Elliott Smith", Source: "TSO2", Candidates: []string{"Elliott Smith", "Smith, Elliott"}},
				AlbumArtist: ResolvedField{Value: "Elliott Smith", Source: "TSO2", Candidates: []string{"Elliott Smith", "Smith, Elliott"}},
				Album:       ResolvedField{Value: "New Moon", Source: "TALB", Candidates: []string{"New Moon"}},
			},
		},
		{
			name:     "artist skips compilation placeholders on TPE2 and TSO2",
			filePath: "/music/03 - Track.mp3",
			tags: &mp3.MP3Tags{
				Title:       "Track",
				AlbumArtist: "Various Artists",
				Album:       "Comp",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "Track", Source: "TIT2", Candidates: []string{"Track"}},
				Artist:      ResolvedField{},
				AlbumArtist: ResolvedField{Value: "Various Artists", Source: "TPE2", Candidates: []string{"Various Artists"}},
				Album:       ResolvedField{Value: "Comp", Source: "TALB", Candidates: []string{"Comp"}},
			},
		},
		{
			name:     "sort frames fallback chain TSOP TSOA TSOT",
			filePath: "/music/01 - Ignored.mp3",
			tags: &mp3.MP3Tags{
				TitleSort:  "Song, The",
				ArtistSort: "Beatles, The",
				AlbumSort:  "White Album, The",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "The Song", Source: "TSOT", Candidates: []string{"The Song", "Song, The"}},
				Artist:      ResolvedField{Value: "The Beatles", Source: "TSOP", Candidates: []string{"The Beatles", "Beatles, The"}},
				AlbumArtist: ResolvedField{Value: "The Beatles", Source: "TSOP", Candidates: []string{"The Beatles", "Beatles, The"}},
				Album:       ResolvedField{Value: "The White Album", Source: "TSOA", Candidates: []string{"The White Album", "White Album, The"}},
			},
		},
		{
			name:     "multi-comma sort frame is not split",
			filePath: "/music/01 - Track.mp3",
			tags: &mp3.MP3Tags{
				Title:      "Track",
				ArtistSort: "Crosby, Stills, Nash & Young",
			},
			want: ResolvedMetadata{
				Title:       ResolvedField{Value: "Track", Source: "TIT2", Candidates: []string{"Track"}},
				Artist:      ResolvedField{Value: "Crosby, Stills, Nash & Young", Source: "TSOP", Candidates: []string{"Crosby, Stills, Nash & Young"}},
				AlbumArtist: ResolvedField{Value: "Crosby, Stills, Nash & Young", Source: "TSOP", Candidates: []string{"Crosby, Stills, Nash & Young"}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveMetadata(tc.filePath, tc.tags)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ResolveMetadata() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestEnrichFile_SortCandidateFallbackOnNotFound(t *testing.T) {
	ed := &fakeEditor{
		tags: &mp3.MP3Tags{
			Title:      "Earfquake",
			ArtistSort: "Tyler, The Creator",
		},
	}
	var attempts []string
	svc := NewService(
		ed,
		fakeLyrics{fn: func(_ context.Context, title, artist string) (string, error) {
			attempts = append(attempts, artist)
			if artist == "Tyler, The Creator" {
				return "real lyrics", nil
			}
			return "", fetcher.ErrNotFound
		}},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) { return nil, nil }},
	)

	res := svc.EnrichFile(context.Background(), "earfquake.mp3", Options{Lyrics: true})
	if res.LyricsOutcome != fetcher.OutcomeUpdated {
		t.Fatalf("expected OutcomeUpdated, got %v (err=%v)", res.LyricsOutcome, res.LyricsErr)
	}
	wantAttempts := []string{"The Creator Tyler", "Tyler, The Creator"}
	if !reflect.DeepEqual(attempts, wantAttempts) {
		t.Fatalf("attempts = %v, want %v", attempts, wantAttempts)
	}
}

func TestEnrichFile_StopsCandidatesOnTransientError(t *testing.T) {
	ed := &fakeEditor{
		tags: &mp3.MP3Tags{
			Title:           "Pretty Mary K",
			AlbumArtistSort: "Smith, Elliott",
		},
	}
	calls := 0
	transientErr := errors.New("upstream 503")
	svc := NewService(
		ed,
		fakeLyrics{fn: func(_ context.Context, _, _ string) (string, error) {
			calls++
			return "", transientErr
		}},
		fakeArtwork{fn: func(context.Context, string, string, string) ([]byte, error) { return nil, nil }},
	)

	res := svc.EnrichFile(context.Background(), "track.mp3", Options{Lyrics: true})
	if res.LyricsOutcome != fetcher.OutcomeFetchFailed {
		t.Fatalf("expected OutcomeFetchFailed, got %v", res.LyricsOutcome)
	}
	if calls != 1 {
		t.Fatalf("expected 1 lyrics call (no retry on transient error), got %d", calls)
	}
}
