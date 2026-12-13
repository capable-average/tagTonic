package fetcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/h2non/filetype"
)

type ArtworkFetcher interface {
	Fetch(ctx context.Context, title, artist, album string) ([]byte, error)
}

type artworkFetcher struct {
	client        *http.Client
	deezerBaseURL string
	itunesBaseURL string
	mbBaseURL     string
	caaBaseURL    string

	mbLimiter       *providerLimiter
	itunesLimiter   *providerLimiter
	deezerLimiter   *providerLimiter
	downloadLimiter *providerLimiter
}

func NewArtworkFetcher() ArtworkFetcher {
	return NewArtworkFetcherWithClient(NewSharedHTTPClient())
}

// NewArtworkFetcherWithClient creates an ArtworkFetcher sharing the provided HTTP client.
func NewArtworkFetcherWithClient(client *http.Client) ArtworkFetcher {
	if client == nil {
		client = NewSharedHTTPClient()
	}
	return &artworkFetcher{
		client:          client,
		deezerBaseURL:   "https://api.deezer.com",
		itunesBaseURL:   "https://itunes.apple.com",
		mbBaseURL:       "https://musicbrainz.org",
		caaBaseURL:      "https://coverartarchive.org",
		mbLimiter:       newProviderLimiter(1, 1100*time.Millisecond),
		itunesLimiter:   newProviderLimiter(4, 100*time.Millisecond),
		deezerLimiter:   newProviderLimiter(4, 100*time.Millisecond),
		downloadLimiter: newProviderLimiter(6, 0),
	}
}

type artworkCandidate struct {
	source       string
	providerRank int // deterministic tie-breaker when scores are equal
	score        float64
	urls         []string
}

type artworkProvider struct {
	name string
	fn   func(context.Context, string, string, string) ([]artworkCandidate, error)
}

func (af *artworkFetcher) Fetch(ctx context.Context, title, artist, album string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) == "" && strings.TrimSpace(artist) == "" && strings.TrimSpace(album) == "" {
		return nil, fmt.Errorf("at least one of title, artist, or album is required")
	}

	// Tier 1: fast JSON APIs (iTunes + Deezer). Avoids hitting MusicBrainz's
	// 1.1s/req rate limiter when a confident match is already available.
	tier1 := []artworkProvider{
		{"itunes", af.searchITunes},
		{"deezer", af.searchDeezer},
	}
	if data, err := af.fetchFromProviders(ctx, title, artist, album, tier1); err == nil {
		return data, nil
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	} else {
		// Tier 2: rate-limited MusicBrainz + Cover Art Archive fallback.
		tier2 := []artworkProvider{
			{"musicbrainz", af.searchMusicBrainz},
		}
		if data2, err2 := af.fetchFromProviders(ctx, title, artist, album, tier2); err2 == nil {
			return data2, nil
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		} else {
			return nil, err2
		}
	}
}

func (af *artworkFetcher) fetchFromProviders(ctx context.Context, title, artist, album string, sources []artworkProvider) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	type providerResult struct {
		source     string
		candidates []artworkCandidate
		err        error
	}

	results := make(chan providerResult, len(sources))
	for _, s := range sources {
		go func(p artworkProvider) {
			cands, err := p.fn(reqCtx, title, artist, album)
			select {
			case results <- providerResult{source: p.name, candidates: cands, err: err}:
			case <-reqCtx.Done():
			}
		}(s)
	}

	var allCandidates []artworkCandidate
	var firstOpErr error

collectLoop:
	for i := 0; i < len(sources); i++ {
		select {
		case res := <-results:
			if res.err != nil {
				if !errors.Is(res.err, ErrNotFound) && firstOpErr == nil {
					firstOpErr = fmt.Errorf("%s: %w", res.source, res.err)
				}
				continue
			}
			allCandidates = append(allCandidates, res.candidates...)
		case <-reqCtx.Done():
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if firstOpErr == nil {
				firstOpErr = reqCtx.Err()
			}
			break collectLoop
		}
	}

	if len(allCandidates) == 0 {
		if firstOpErr != nil {
			return nil, fmt.Errorf("failed to fetch artwork: %w", firstOpErr)
		}
		return nil, fmt.Errorf("%w: no matching artwork found", ErrNotFound)
	}

	sort.SliceStable(allCandidates, func(i, j int) bool {
		if allCandidates[i].score != allCandidates[j].score {
			return allCandidates[i].score > allCandidates[j].score
		}
		return allCandidates[i].providerRank < allCandidates[j].providerRank
	})

	var downloadErr error
	for _, cand := range allCandidates {
		for _, u := range cand.urls {
			if u == "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			data, err := af.downloadImage(reqCtx, u)
			if err == nil && len(data) > 0 && filetype.IsImage(data) {
				return data, nil
			}
			if err != nil && !errors.Is(err, ErrNotFound) && downloadErr == nil {
				downloadErr = err
			}
		}
	}

	if downloadErr != nil {
		return nil, fmt.Errorf("failed to download matched artwork: %w", downloadErr)
	}
	return nil, fmt.Errorf("%w: matched releases had no downloadable artwork", ErrNotFound)
}

func (af *artworkFetcher) searchMusicBrainz(ctx context.Context, title, artist, album string) ([]artworkCandidate, error) {
	searchRelease := strings.TrimSpace(album)
	if searchRelease == "" {
		searchRelease = strings.TrimSpace(title)
	}
	if searchRelease == "" {
		return nil, fmt.Errorf("%w: no release term", ErrNotFound)
	}

	var queryParts []string
	if strings.TrimSpace(artist) != "" {
		queryParts = append(queryParts, fmt.Sprintf("artist:\"%s\"", sanitizeMBQuery(artist)))
	}
	queryParts = append(queryParts, fmt.Sprintf("release:\"%s\"", sanitizeMBQuery(searchRelease)))
	query := strings.Join(queryParts, " AND ")
	mbURL := fmt.Sprintf("%s/ws/2/release/?query=%s&fmt=json&limit=5", af.mbBaseURL, url.QueryEscape(query))

	resp, err := doWithRetry(ctx, af.client, af.mbLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", mbURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "github.com/capable-average/tagTonic/1.0 (https://github.com/capable-average/tagTonic)")
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "musicbrainz"); err != nil {
		return nil, err
	}

	body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return nil, err
	}

	var mb struct {
		Releases []struct {
			ID           string `json:"id"`
			Title        string `json:"title"`
			ArtistCredit []struct {
				Name   string `json:"name"`
				Artist struct {
					Name string `json:"name"`
				} `json:"artist"`
			} `json:"artist-credit"`
		} `json:"releases"`
	}
	if err := json.Unmarshal(body, &mb); err != nil {
		return nil, fmt.Errorf("failed to parse musicbrainz response: %w", err)
	}
	if len(mb.Releases) == 0 {
		return nil, fmt.Errorf("%w: no release match", ErrNotFound)
	}

	var candidates []artworkCandidate
	for _, rel := range mb.Releases {
		if rel.ID == "" {
			continue
		}
		var candArtistParts []string
		for _, ac := range rel.ArtistCredit {
			name := ac.Name
			if name == "" {
				name = ac.Artist.Name
			}
			if name != "" {
				candArtistParts = append(candArtistParts, name)
			}
		}
		candArtist := strings.Join(candArtistParts, " ")
		score, ok := scoreArtworkCandidate(title, artist, album, candArtist, rel.Title, rel.Title)
		if !ok {
			continue
		}
		candidates = append(candidates, artworkCandidate{
			source:       "musicbrainz",
			providerRank: 1,
			score:        score,
			urls: []string{
				fmt.Sprintf("%s/release/%s/front-500", af.caaBaseURL, rel.ID),
				fmt.Sprintf("%s/release/%s/front", af.caaBaseURL, rel.ID),
			},
		})
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no confident musicbrainz match", ErrNotFound)
	}
	return candidates, nil
}

func sanitizeMBQuery(s string) string {
	s = strings.ReplaceAll(s, "\"", "")
	s = strings.TrimSpace(s)
	return s
}

func (af *artworkFetcher) searchITunes(ctx context.Context, title, artist, album string) ([]artworkCandidate, error) {
	searchTerm := strings.TrimSpace(fmt.Sprintf("%s %s", cleanSearchQuery(artist), cleanSearchQuery(album)))
	if searchTerm == "" {
		searchTerm = cleanSearchQuery(title)
	}
	if searchTerm == "" {
		return nil, fmt.Errorf("%w: empty search term", ErrNotFound)
	}

	searchURL := fmt.Sprintf("%s/search?term=%s&entity=album&limit=5",
		af.itunesBaseURL, url.QueryEscape(searchTerm))

	resp, err := doWithRetry(ctx, af.client, af.itunesLimiter, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "iTunes"); err != nil {
		return nil, err
	}

	body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return nil, err
	}

	var response struct {
		ResultCount int `json:"resultCount"`
		Results     []struct {
			ArtistName     string `json:"artistName"`
			CollectionName string `json:"collectionName"`
			ArtworkURL100  string `json:"artworkUrl100"`
			ArtworkURL60   string `json:"artworkUrl60"`
		} `json:"results"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to parse iTunes response: %w", err)
	}

	if response.ResultCount == 0 || len(response.Results) == 0 {
		return nil, fmt.Errorf("%w: no results found in iTunes", ErrNotFound)
	}

	var candidates []artworkCandidate
	for _, res := range response.Results {
		artworkURL := res.ArtworkURL100
		if artworkURL == "" {
			artworkURL = res.ArtworkURL60
		}
		if artworkURL == "" {
			continue
		}

		score, ok := scoreArtworkCandidate(title, artist, album, res.ArtistName, res.CollectionName, res.CollectionName)
		if !ok {
			continue
		}

		largerURL := strings.Replace(artworkURL, "100x100", "500x500", 1)
		if largerURL == artworkURL {
			largerURL = strings.Replace(artworkURL, "60x60", "500x500", 1)
		}

		urls := []string{largerURL}
		if largerURL != artworkURL {
			urls = append(urls, artworkURL)
		}

		candidates = append(candidates, artworkCandidate{
			source:       "itunes",
			providerRank: 2,
			score:        score,
			urls:         urls,
		})
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no confident iTunes match", ErrNotFound)
	}
	return candidates, nil
}

func (af *artworkFetcher) searchDeezer(ctx context.Context, title, artist, album string) ([]artworkCandidate, error) {
	searchTerm := strings.TrimSpace(fmt.Sprintf("%s %s", cleanSearchQuery(artist), cleanSearchQuery(album)))
	if searchTerm == "" {
		searchTerm = cleanSearchQuery(title)
	}
	if searchTerm == "" {
		return nil, fmt.Errorf("%w: empty search term", ErrNotFound)
	}

	searchURL := fmt.Sprintf("%s/search?q=%s&limit=5",
		af.deezerBaseURL, url.QueryEscape(searchTerm))

	resp, err := doWithRetry(ctx, af.client, af.deezerLimiter, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "deezer"); err != nil {
		return nil, err
	}

	body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return nil, err
	}

	var response struct {
		Data []struct {
			Title  string `json:"title"`
			Artist struct {
				Name string `json:"name"`
			} `json:"artist"`
			Album struct {
				Title       string `json:"title"`
				Cover       string `json:"cover"`
				CoverMedium string `json:"cover_medium"`
				CoverBig    string `json:"cover_big"`
				CoverXL     string `json:"cover_xl"`
			} `json:"album"`
		} `json:"data"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("failed to parse deezer response: %w", err)
	}

	if len(response.Data) == 0 {
		return nil, fmt.Errorf("%w: no results found in Deezer", ErrNotFound)
	}

	var candidates []artworkCandidate
	for _, res := range response.Data {
		urls := []string{
			res.Album.CoverXL,
			res.Album.CoverBig,
			res.Album.CoverMedium,
			res.Album.Cover,
		}
		hasURL := false
		for _, u := range urls {
			if u != "" {
				hasURL = true
				break
			}
		}
		if !hasURL {
			continue
		}

		score, ok := scoreArtworkCandidate(title, artist, album, res.Artist.Name, res.Album.Title, res.Title)
		if !ok {
			continue
		}

		candidates = append(candidates, artworkCandidate{
			source:       "deezer",
			providerRank: 3,
			score:        score,
			urls:         urls,
		})
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("%w: no confident Deezer match", ErrNotFound)
	}
	return candidates, nil
}

func (af *artworkFetcher) downloadImage(ctx context.Context, imageURL string) ([]byte, error) {
	resp, err := doWithRetry(ctx, af.client, af.downloadLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", imageURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "github.com/capable-average/tagTonic/1.0 (https://github.com/capable-average/tagTonic)")
		return req, nil
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "artwork download"); err != nil {
		return nil, err
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if ct != "" && !strings.HasPrefix(ct, "image/") && !strings.HasPrefix(ct, "application/octet-stream") {
		return nil, fmt.Errorf("unexpected artwork content-type: %s", ct)
	}

	body, err := readBoundedBody(resp.Body, maxArtworkDownloadBytes)
	if err != nil {
		return nil, err
	}

	if !filetype.IsImage(body) {
		return nil, fmt.Errorf("downloaded payload is not a valid image")
	}

	return body, nil
}

var (
	bracketedRe = regexp.MustCompile(`\s*[\[(].*?[\])]`)
	editionRe   = regexp.MustCompile(`(?i)\b(remaster(?:ed)?|deluxe|expanded|anniversary|special\s+edition|bonus\s+track|live|karaoke|tribute|instrumental|remix(?:es)?|mono|stereo)\b`)
)

func cleanSearchQuery(s string) string {
	s = strings.TrimSpace(s)
	s = bracketedRe.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

// normalizeMetadata performs conservative normalization: lowercase, '&' -> 'and',
// strip punctuation, collapse whitespace.
func normalizeMetadata(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func stripEditionSuffix(s string) string {
	cleaned := bracketedRe.ReplaceAllString(s, "")
	return normalizeMetadata(cleaned)
}

func tokenOverlapScore(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 1.0
	}

	tokA := strings.Fields(a)
	tokB := strings.Fields(b)
	if len(tokA) == 0 || len(tokB) == 0 {
		return 0
	}

	setA := make(map[string]struct{}, len(tokA))
	for _, t := range tokA {
		setA[t] = struct{}{}
	}
	setB := make(map[string]struct{}, len(tokB))
	for _, t := range tokB {
		setB[t] = struct{}{}
	}

	matches := 0
	for t := range setA {
		if _, ok := setB[t]; ok {
			matches++
		}
	}

	if matches == 0 {
		return 0
	}

	// Symmetric Dice overlap over deduplicated token sets, bounded to [0, 1].
	return float64(2*matches) / float64(len(setA)+len(setB))
}

func bestFieldScore(query, candidate string) float64 {
	qNorm := normalizeMetadata(query)
	cNorm := normalizeMetadata(candidate)
	if qNorm == "" || cNorm == "" {
		return 0
	}
	if qNorm == cNorm {
		return 1.0
	}

	rawScore := tokenOverlapScore(qNorm, cNorm)

	qStripped := stripEditionSuffix(query)
	cStripped := stripEditionSuffix(candidate)
	if qStripped != "" && cStripped != "" && (qStripped != qNorm || cStripped != cNorm) {
		strippedScore := tokenOverlapScore(qStripped, cStripped)
		// Slightly discount stripped matches compared to exact edition matches.
		strippedScore *= 0.92
		if strippedScore > rawScore {
			rawScore = strippedScore
		}
	}

	return rawScore
}

func editionPenalty(query, candidate string) float64 {
	qTags := make(map[string]struct{})
	for _, m := range editionRe.FindAllString(strings.ToLower(query), -1) {
		qTags[m] = struct{}{}
	}
	cTags := editionRe.FindAllString(strings.ToLower(candidate), -1)
	penalty := 0.0
	for _, m := range cTags {
		if _, ok := qTags[m]; !ok {
			switch m {
			case "karaoke", "tribute":
				penalty += 0.50
			case "live", "instrumental", "remix", "remixes":
				penalty += 0.25
			default:
				// Remastered / deluxe / etc.: small penalty so exact edition wins,
				// but a clean remaster can still match if no exact match exists.
				penalty += 0.06
			}
		}
	}
	return penalty
}

// scoreArtworkCandidate evaluates whether a candidate matches the requested track/album.
// Returns (score, accepted).
func scoreArtworkCandidate(queryTitle, queryArtist, queryAlbum, candArtist, candAlbum, candTitle string) (float64, bool) {
	const minArtistScore = 0.60
	const minReleaseScore = 0.60

	hasArtist := strings.TrimSpace(queryArtist) != ""
	hasAlbum := strings.TrimSpace(queryAlbum) != ""
	hasTitle := strings.TrimSpace(queryTitle) != ""

	artistScore := 1.0
	if hasArtist {
		artistScore = bestFieldScore(queryArtist, candArtist)
		if artistScore < minArtistScore {
			return 0, false
		}
	}

	var releaseScore float64
	if hasAlbum {
		releaseScore = bestFieldScore(queryAlbum, candAlbum)
		releaseScore -= editionPenalty(queryAlbum, candAlbum)
	} else if hasTitle {
		// Fall back to matching title against candidate album or track title.
		sAlbum := bestFieldScore(queryTitle, candAlbum) - editionPenalty(queryTitle, candAlbum)
		sTitle := bestFieldScore(queryTitle, candTitle) - editionPenalty(queryTitle, candTitle)
		releaseScore = sAlbum
		if sTitle > releaseScore {
			releaseScore = sTitle
		}
	} else {
		// Only artist provided.
		releaseScore = 0.60
	}

	if releaseScore < minReleaseScore {
		return 0, false
	}

	if hasArtist {
		return artistScore*0.45 + releaseScore*0.55, true
	}
	return releaseScore, true
}
