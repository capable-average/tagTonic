package enrich

import (
	"strings"

	"github.com/capable-average/tagTonic/tags"
	"github.com/capable-average/tagTonic/utils"
)

// ResolvedField holds the resolved metadata value, its source frame/origin,
// and ordered search candidates for enrichment queries.
type ResolvedField struct {
	Value      string
	Source     string
	Candidates []string
}

// ResolvedMetadata holds resolved query fields for a single track.
type ResolvedMetadata struct {
	Title       ResolvedField
	Artist      ResolvedField
	AlbumArtist ResolvedField
	Album       ResolvedField
}

type fieldCandidate struct {
	value      string
	source     string
	isSort     bool
	skipCompil bool
}

// ResolveMetadata resolves query metadata from tags and filePath using
// fallback chains without mutating the underlying tags.Tags:
//   - Artist:       TPE1 -> TSOP -> TPE2 -> TSO2 (skipping compilation placeholders on TPE2/TSO2)
//   - AlbumArtist:  TPE2 -> TSO2 -> TPE1 -> TSOP
//   - Album:        TALB -> TSOA
//   - Title:        TIT2 -> TSOT -> filename
func ResolveMetadata(filePath string, audioTags *tags.Tags) ResolvedMetadata {
	if audioTags == nil {
		audioTags = &tags.Tags{}
	}

	derivedTitle := utils.DeriveTitleFromFilename(filePath)

	return ResolvedMetadata{
		Artist: resolveField(
			fieldCandidate{value: audioTags.Artist, source: "TPE1"},
			fieldCandidate{value: audioTags.ArtistSort, source: "TSOP", isSort: true},
			fieldCandidate{value: audioTags.AlbumArtist, source: "TPE2", skipCompil: true},
			fieldCandidate{value: audioTags.AlbumArtistSort, source: "TSO2", isSort: true, skipCompil: true},
		),
		AlbumArtist: resolveField(
			fieldCandidate{value: audioTags.AlbumArtist, source: "TPE2"},
			fieldCandidate{value: audioTags.AlbumArtistSort, source: "TSO2", isSort: true},
			fieldCandidate{value: audioTags.Artist, source: "TPE1"},
			fieldCandidate{value: audioTags.ArtistSort, source: "TSOP", isSort: true},
		),
		Album: resolveField(
			fieldCandidate{value: audioTags.Album, source: "TALB"},
			fieldCandidate{value: audioTags.AlbumSort, source: "TSOA", isSort: true},
		),
		Title: resolveField(
			fieldCandidate{value: audioTags.Title, source: "TIT2"},
			fieldCandidate{value: audioTags.TitleSort, source: "TSOT", isSort: true},
			fieldCandidate{value: derivedTitle, source: "filename"},
		),
	}
}

func resolveField(chain ...fieldCandidate) ResolvedField {
	for _, item := range chain {
		val := strings.TrimSpace(item.value)
		if val == "" {
			continue
		}
		if item.skipCompil && isCompilationPlaceholder(val) {
			continue
		}
		candidates := buildCandidates(val, item.isSort)
		primary := val
		if len(candidates) > 0 {
			primary = candidates[0]
		}
		return ResolvedField{
			Value:      primary,
			Source:     item.source,
			Candidates: candidates,
		}
	}
	return ResolvedField{}
}

func isCompilationPlaceholder(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "various artists", "various", "va", "v.a.":
		return true
	default:
		return false
	}
}

func buildCandidates(val string, isSort bool) []string {
	if !isSort || strings.Count(val, ",") != 1 {
		return []string{val}
	}

	parts := strings.SplitN(val, ",", 2)
	left := strings.TrimSpace(parts[0])
	right := strings.TrimSpace(parts[1])
	if left == "" || right == "" {
		return []string{val}
	}

	flipped := right + " " + left
	if flipped == val {
		return []string{val}
	}
	return []string{flipped, val}
}
