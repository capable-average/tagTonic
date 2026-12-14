package fetcher

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type LyricsFetcher interface {
	Fetch(ctx context.Context, title, artist string) (string, error)
}

type lyricsFetcher struct {
	client       *http.Client
	geniusAPIKey string

	lrclibLimiter      *providerLimiter
	geniusLimiter      *providerLimiter
	azLimiter          *providerLimiter
	lyricsOvhLimiter   *providerLimiter
	chartLyricsLimiter *providerLimiter
}

func NewLyricsFetcher() LyricsFetcher {
	return NewLyricsFetcherWithOptions("", nil)
}

func NewLyricsFetcherWithConfig(geniusAPIKey string) LyricsFetcher {
	return NewLyricsFetcherWithOptions(geniusAPIKey, nil)
}

// NewLyricsFetcherWithOptions creates a LyricsFetcher sharing the provided HTTP client.
func NewLyricsFetcherWithOptions(geniusAPIKey string, client *http.Client) LyricsFetcher {
	if client == nil {
		client = NewSharedHTTPClient()
	}
	return &lyricsFetcher{
		client:             client,
		geniusAPIKey:       geniusAPIKey,
		lrclibLimiter:      newProviderLimiter(4, 100*time.Millisecond),
		geniusLimiter:      newProviderLimiter(3, 150*time.Millisecond),
		azLimiter:          newProviderLimiter(2, 250*time.Millisecond),
		lyricsOvhLimiter:   newProviderLimiter(4, 100*time.Millisecond),
		chartLyricsLimiter: newProviderLimiter(2, 200*time.Millisecond),
	}
}

type lyricsProvider struct {
	name string
	fn   func(context.Context, string, string) (string, error)
}

func (lf *lyricsFetcher) Fetch(ctx context.Context, title, artist string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if title == "" || artist == "" {
		return "", fmt.Errorf("title and artist are required")
	}

	searchVariants := lf.generateSearchVariants(title, artist)

	// Tier 1: fast, no-scraping JSON APIs.
	tier1 := []lyricsProvider{
		{"LRCLIB", lf.fetchFromLRCLIB},
		{"Lyrics.ovh", lf.fetchFromLyricsOvh},
	}

	// Tier 2: fallback providers (authenticated Genius API + scrapers/XML).
	tier2 := []lyricsProvider{
		{"ChartLyrics", lf.fetchFromChartLyrics},
		{"AZLyrics", lf.fetchFromAZLyrics},
	}
	if lf.geniusAPIKey != "" {
		tier2 = append([]lyricsProvider{{"Genius", lf.fetchFromGenius}}, tier2...)
	}

	var operationalErr error
	for _, tier := range [][]lyricsProvider{tier1, tier2} {
		for _, variant := range searchVariants {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			lyrics, err := lf.fetchConcurrently(ctx, variant.title, variant.artist, tier)
			if lyrics != "" {
				return lyrics, nil
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if err != nil && !errors.Is(err, ErrNotFound) && operationalErr == nil {
				operationalErr = err
			}
		}
	}

	if operationalErr != nil {
		return "", fmt.Errorf("failed to fetch lyrics: %w", operationalErr)
	}
	return "", fmt.Errorf("%w: no lyrics found across providers", ErrNotFound)
}

func (lf *lyricsFetcher) fetchConcurrently(ctx context.Context, title, artist string, sources []lyricsProvider) (string, error) {
	type result struct {
		lyrics string
		err    error
		source string
	}

	results := make(chan result, len(sources))
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	for _, s := range sources {
		go func(p lyricsProvider) {
			lyrics, err := p.fn(reqCtx, title, artist)
			select {
			case results <- result{lyrics: lyrics, err: err, source: p.name}:
			case <-reqCtx.Done():
			}
		}(s)
	}

	var firstOpErr error
	for i := 0; i < len(sources); i++ {
		select {
		case res := <-results:
			if res.err == nil && res.lyrics != "" {
				return res.lyrics, nil
			}
			if res.err != nil && !errors.Is(res.err, ErrNotFound) && firstOpErr == nil {
				firstOpErr = fmt.Errorf("%s: %w", res.source, res.err)
			}
		case <-reqCtx.Done():
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", reqCtx.Err()
		}
	}

	if firstOpErr != nil {
		return "", firstOpErr
	}
	return "", ErrNotFound
}

type searchVariant struct {
	title  string
	artist string
}

func (lf *lyricsFetcher) generateSearchVariants(title, artist string) []searchVariant {
	variants := []searchVariant{{title, artist}}

	cleanTitle := lf.normalizeForSearch(lf.removeFeaturing(title))
	cleanArtist := lf.normalizeForSearch(lf.getMainArtist(artist))
	if cleanTitle != "" && cleanArtist != "" &&
		(cleanTitle != strings.ToLower(strings.TrimSpace(title)) || cleanArtist != strings.ToLower(strings.TrimSpace(artist))) {
		variants = append(variants, searchVariant{cleanTitle, cleanArtist})
	}

	return variants
}

// Helpers
func (lf *lyricsFetcher) normalizeForSearch(s string) string {
	s = strings.ToLower(s)
	s = strings.TrimSpace(s)

	s = regexp.MustCompile(`['"''""„"«»]`).ReplaceAllString(s, "")
	s = regexp.MustCompile(`[.!?]$`).ReplaceAllString(s, "")

	s = regexp.MustCompile(`\s+`).ReplaceAllString(s, " ")

	return strings.TrimSpace(s)
}

func (lf *lyricsFetcher) removeFeaturing(title string) string {
	patterns := []string{
		`\s*[\[(].*?(feat|ft|featuring).*?[\])]`,
		`\s*[-–—]\s*(feat|ft|featuring).*$`,
		`\s+(feat|ft|featuring)\.?\s+.*$`,
	}

	result := title
	for _, pattern := range patterns {
		re := regexp.MustCompile(`(?i)` + pattern)
		result = re.ReplaceAllString(result, "")
	}

	return strings.TrimSpace(result)
}

func (lf *lyricsFetcher) getMainArtist(artist string) string {
	patterns := []string{
		`\s*[\[(].*?(feat|ft|featuring).*?[\])]`,
		`\s*[,&]\s*(feat|ft|featuring).*$`,
		`\s+(feat|ft|featuring)\.?\s+.*$`,
	}

	result := artist
	for _, pattern := range patterns {
		re := regexp.MustCompile(`(?i)` + pattern)
		result = re.ReplaceAllString(result, "")
	}

	if strings.Contains(result, " & ") {
		parts := strings.Split(result, " & ")
		result = strings.TrimSpace(parts[0])
	}

	return strings.TrimSpace(result)
}

// LRCLIB
func (lf *lyricsFetcher) fetchFromLRCLIB(ctx context.Context, title, artist string) (string, error) {
	getURL := fmt.Sprintf("https://lrclib.net/api/get?artist_name=%s&track_name=%s",
		url.QueryEscape(artist), url.QueryEscape(title))

	resp, err := doWithRetry(ctx, lf.client, lf.lrclibLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", getURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "tagtonic/1.0 (https://github.com/capable-average/tagTonic)")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
		if err != nil {
			return "", err
		}
		var item struct {
			PlainLyrics  string `json:"plainLyrics"`
			Instrumental bool   `json:"instrumental"`
		}
		if err := json.Unmarshal(body, &item); err != nil {
			return "", fmt.Errorf("failed to parse lrclib response: %w", err)
		}
		if strings.TrimSpace(item.PlainLyrics) != "" {
			return strings.TrimSpace(item.PlainLyrics), nil
		}
		if item.Instrumental {
			return "", fmt.Errorf("%w: lrclib marked track instrumental", ErrNotFound)
		}
	} else if resp.StatusCode != http.StatusNotFound {
		return "", checkHTTPStatus(resp, "lrclib")
	}

	// Fallback to LRCLIB search endpoint when exact /api/get misses.
	searchURL := fmt.Sprintf("https://lrclib.net/api/search?track_name=%s&artist_name=%s",
		url.QueryEscape(title), url.QueryEscape(artist))

	sResp, err := doWithRetry(ctx, lf.client, lf.lrclibLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "tagtonic/1.0 (https://github.com/capable-average/tagTonic)")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer sResp.Body.Close()

	if err := checkHTTPStatus(sResp, "lrclib search"); err != nil {
		return "", err
	}

	sBody, err := readBoundedBody(sResp.Body, maxAPIResponseBytes)
	if err != nil {
		return "", err
	}

	var items []struct {
		PlainLyrics  string `json:"plainLyrics"`
		Instrumental bool   `json:"instrumental"`
	}
	if err := json.Unmarshal(sBody, &items); err != nil {
		return "", fmt.Errorf("failed to parse lrclib search response: %w", err)
	}
	for _, it := range items {
		if strings.TrimSpace(it.PlainLyrics) != "" {
			return strings.TrimSpace(it.PlainLyrics), nil
		}
	}
	return "", fmt.Errorf("%w: no lyrics on lrclib", ErrNotFound)
}

// Genius
func (lf *lyricsFetcher) fetchFromGenius(ctx context.Context, title, artist string) (string, error) {
	searchURL := fmt.Sprintf("https://api.genius.com/search?q=%s",
		url.QueryEscape(fmt.Sprintf("%s %s", artist, title)))

	resp, err := doWithRetry(ctx, lf.client, lf.geniusLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
		if lf.geniusAPIKey != "" {
			req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", lf.geniusAPIKey))
		}
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "genius"); err != nil {
		return "", err
	}

	body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return "", err
	}

	var searchResp struct {
		Meta struct {
			Status  int    `json:"status"`
			Message string `json:"message"`
		} `json:"meta"`
		Response struct {
			Hits []struct {
				Result struct {
					ID            int    `json:"id"`
					Title         string `json:"title"`
					PrimaryArtist struct {
						Name string `json:"name"`
					} `json:"primary_artist"`
					URL string `json:"url"`
				} `json:"result"`
			} `json:"hits"`
		} `json:"response"`
	}

	if err := json.Unmarshal(body, &searchResp); err != nil {
		return "", fmt.Errorf("failed to parse genius search response: %w", err)
	}
	if searchResp.Meta.Status != 200 {
		if searchResp.Meta.Message != "" {
			return "", fmt.Errorf("genius API error: %s (status: %d)", searchResp.Meta.Message, searchResp.Meta.Status)
		}
		return "", fmt.Errorf("genius API returned status: %d", searchResp.Meta.Status)
	}

	if len(searchResp.Response.Hits) == 0 {
		return "", fmt.Errorf("%w: no results found on genius", ErrNotFound)
	}

	bestMatch := lf.findBestGeniusMatch(title, artist, searchResp.Response.Hits)
	if bestMatch == nil {
		return "", fmt.Errorf("%w: no suitable match found on genius", ErrNotFound)
	}

	return lf.scrapeGeniusLyrics(ctx, bestMatch.Result.URL)
}

func (lf *lyricsFetcher) findBestGeniusMatch(targetTitle, targetArtist string, hits []struct {
	Result struct {
		ID            int    `json:"id"`
		Title         string `json:"title"`
		PrimaryArtist struct {
			Name string `json:"name"`
		} `json:"primary_artist"`
		URL string `json:"url"`
	} `json:"result"`
}) *struct {
	Result struct {
		ID            int    `json:"id"`
		Title         string `json:"title"`
		PrimaryArtist struct {
			Name string `json:"name"`
		} `json:"primary_artist"`
		URL string `json:"url"`
	} `json:"result"`
} {
	if len(hits) == 0 {
		return nil
	}

	targetTitleNorm := lf.normalizeForSearch(targetTitle)
	targetArtistNorm := lf.normalizeForSearch(targetArtist)

	bestScore := 0.0
	var bestMatch *struct {
		Result struct {
			ID            int    `json:"id"`
			Title         string `json:"title"`
			PrimaryArtist struct {
				Name string `json:"name"`
			} `json:"primary_artist"`
			URL string `json:"url"`
		} `json:"result"`
	}

	for i := range hits {
		hit := &hits[i]
		hitTitleNorm := lf.normalizeForSearch(hit.Result.Title)
		hitArtistNorm := lf.normalizeForSearch(hit.Result.PrimaryArtist.Name)

		titleScore := lf.calculateSimilarity(targetTitleNorm, hitTitleNorm)
		artistScore := lf.calculateSimilarity(targetArtistNorm, hitArtistNorm)

		score := titleScore*0.7 + artistScore*0.3

		if score > bestScore {
			bestScore = score
			bestMatch = hit
		}
	}

	if bestScore > 0.4 {
		return bestMatch
	}

	return nil
}

func (lf *lyricsFetcher) calculateSimilarity(s1, s2 string) float64 {
	if s1 == s2 {
		return 1.0
	}

	s1Lower := strings.ToLower(s1)
	s2Lower := strings.ToLower(s2)

	if strings.Contains(s1Lower, s2Lower) || strings.Contains(s2Lower, s1Lower) {
		shorter := len(s1)
		longer := len(s2)
		if len(s2) < len(s1) {
			shorter = len(s2)
			longer = len(s1)
		}
		return float64(shorter) / float64(longer)
	}

	words1 := strings.Fields(s1Lower)
	words2 := strings.Fields(s2Lower)

	commonWords := 0
	for _, w1 := range words1 {
		for _, w2 := range words2 {
			if w1 == w2 {
				commonWords++
				break
			}
		}
	}

	if len(words1) == 0 || len(words2) == 0 {
		return 0.0
	}

	return float64(commonWords) / float64(max(len(words1), len(words2)))
}

func (lf *lyricsFetcher) scrapeGeniusLyrics(ctx context.Context, geniusURL string) (string, error) {
	resp, err := doWithRetry(ctx, lf.client, lf.geniusLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", geniusURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "genius page"); err != nil {
		return "", err
	}

	body, err := readBoundedBody(resp.Body, maxHTMLResponseBytes)
	if err != nil {
		return "", err
	}

	html := string(body)

	containerRe := regexp.MustCompile(`(?i)<div[^>]*data-lyrics-container="true"[^>]*>`)
	headerRe := regexp.MustCompile(`(?i)<div[^>]*(?:data-exclude-from-selection="true"|class="[^"]*LyricsHeader[^"]*")[^>]*>`)

	if blocks := extractBalancedDivs(html, containerRe); len(blocks) > 0 {
		var combined strings.Builder
		for _, block := range blocks {
			cleanedBlock := stripBalancedDivs(block, headerRe)
			combined.WriteString(cleanedBlock)
			combined.WriteByte('\n')
		}
		lyrics := lf.cleanHTMLLyrics(combined.String())
		if len(strings.TrimSpace(lyrics)) > 50 {
			return lyrics, nil
		}
	}

	fallbackPatterns := []string{
		`(?i)<div[^>]*class="[^"]*lyrics[^"]*"[^>]*>`,
		`(?i)<div[^>]*id="lyrics-root"[^>]*>`,
	}
	for _, pat := range fallbackPatterns {
		if blocks := extractBalancedDivs(html, regexp.MustCompile(pat)); len(blocks) > 0 {
			lyrics := lf.cleanHTMLLyrics(strings.Join(blocks, "\n"))
			if len(strings.TrimSpace(lyrics)) > 50 {
				return lyrics, nil
			}
		}
	}

	return "", fmt.Errorf("%w: could not extract lyrics from genius page", ErrNotFound)
}

var divTagRe = regexp.MustCompile(`(?i)</?div(?:\s[^>]*)?>`)

// extractBalancedDivs returns the inner HTML of every <div> matching openRe,
// tracking nested <div>...</div> pairs so nested tags do not truncate content.
func extractBalancedDivs(html string, openRe *regexp.Regexp) []string {
	var blocks []string
	searchFrom := 0
	for searchFrom < len(html) {
		loc := openRe.FindStringIndex(html[searchFrom:])
		if loc == nil {
			break
		}
		start := searchFrom + loc[1]
		end := findMatchingDivEnd(html, start)
		if end == -1 {
			break
		}
		blocks = append(blocks, html[start:end])
		searchFrom = end + len("</div>")
	}
	return blocks
}

func stripBalancedDivs(html string, openRe *regexp.Regexp) string {
	var out strings.Builder
	pos := 0
	for pos < len(html) {
		loc := openRe.FindStringIndex(html[pos:])
		if loc == nil {
			out.WriteString(html[pos:])
			break
		}
		out.WriteString(html[pos : pos+loc[0]])
		end := findMatchingDivEnd(html, pos+loc[1])
		if end == -1 {
			out.WriteString(html[pos+loc[0]:])
			break
		}
		pos = end + len("</div>")
	}
	return out.String()
}

func findMatchingDivEnd(html string, contentStart int) int {
	depth := 1
	pos := contentStart
	for pos < len(html) {
		loc := divTagRe.FindStringIndex(html[pos:])
		if loc == nil {
			return -1
		}
		tag := strings.ToLower(html[pos+loc[0] : pos+loc[1]])
		if strings.HasPrefix(tag, "</div") {
			depth--
			if depth == 0 {
				return pos + loc[0]
			}
		} else if !strings.HasSuffix(tag, "/>") {
			depth++
		}
		pos += loc[1]
	}
	return -1
}

func (lf *lyricsFetcher) cleanHTMLLyrics(html string) string {
	html = regexp.MustCompile(`(?i)<br\s*/?\s*>`).ReplaceAllString(html, "\n")

	html = regexp.MustCompile(`(?i)</?(div|p)[^>]*>`).ReplaceAllString(html, "\n")

	html = regexp.MustCompile(`<[^>]*>`).ReplaceAllString(html, "")

	replacements := map[string]string{
		"&amp;":   "&",
		"&lt;":    "<",
		"&gt;":    ">",
		"&quot;":  "\"",
		"&#x27;":  "'",
		"&#39;":   "'",
		"&nbsp;":  " ",
		"&#8217;": "'",
		"&#8220;": "\"",
		"&#8221;": "\"",
	}

	for entity, replacement := range replacements {
		html = strings.ReplaceAll(html, entity, replacement)
	}

	lines := strings.Split(html, "\n")
	var cleanLines []string

	for _, line := range lines {
		line = strings.TrimSpace(line)

		if line == "" {
			continue
		}

		if regexp.MustCompile(`^\d+\s*(Contributor|Translation|Embed|Share)`).MatchString(line) {
			continue
		}

		if regexp.MustCompile(`^\d+\s*Contributors?$`).MatchString(line) {
			continue
		}

		cleanLines = append(cleanLines, line)
	}

	return strings.Join(cleanLines, "\n")
}

// AZLyrics
func (lf *lyricsFetcher) fetchFromAZLyrics(ctx context.Context, title, artist string) (string, error) {
	artistSlug := lf.createAZLyricsSlug(artist)
	titleSlug := lf.createAZLyricsSlug(title)

	azURL := fmt.Sprintf("https://www.azlyrics.com/lyrics/%s/%s.html", artistSlug, titleSlug)

	resp, err := doWithRetry(ctx, lf.client, lf.azLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", azURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "azlyrics"); err != nil {
		return "", err
	}

	body, err := readBoundedBody(resp.Body, maxHTMLResponseBytes)
	if err != nil {
		return "", err
	}

	html := string(body)

	startMarker := `<!-- Usage of azlyrics.com content by any third-party lyrics provider is prohibited by our licensing agreement. Sorry about that. -->`

	startIdx := strings.Index(html, startMarker)
	if startIdx == -1 {
		startMarker = `<!-- Usage of azlyrics.com content`
		startIdx = strings.Index(html, startMarker)
		if startIdx == -1 {
			return "", fmt.Errorf("%w: could not find lyrics start marker", ErrNotFound)
		}
	}

	commentEnd := strings.Index(html[startIdx:], "-->")
	if commentEnd == -1 {
		return "", fmt.Errorf("%w: could not find comment end", ErrNotFound)
	}

	lyricsStart := startIdx + commentEnd + 3

	divEnd := strings.Index(html[lyricsStart:], "</div>")
	if divEnd == -1 {
		return "", fmt.Errorf("%w: could not find lyrics end", ErrNotFound)
	}

	lyricsHTML := html[lyricsStart : lyricsStart+divEnd]

	lyrics := lf.cleanHTMLLyrics(lyricsHTML)

	if len(strings.TrimSpace(lyrics)) < 20 {
		return "", fmt.Errorf("%w: lyrics too short, probably not found", ErrNotFound)
	}

	return lyrics, nil
}

func (lf *lyricsFetcher) createAZLyricsSlug(s string) string {
	s = strings.ToLower(s)
	s = strings.TrimPrefix(s, "the ")

	re := regexp.MustCompile(`[^a-z0-9]`)
	s = re.ReplaceAllString(s, "")

	return s
}

func (lf *lyricsFetcher) fetchFromLyricsOvh(ctx context.Context, title, artist string) (string, error) {
	cleanTitle := lf.normalizeForSearch(title)
	cleanArtist := lf.normalizeForSearch(artist)

	searchURL := fmt.Sprintf("https://api.lyrics.ovh/v1/%s/%s",
		url.QueryEscape(cleanArtist),
		url.QueryEscape(cleanTitle))

	resp, err := doWithRetry(ctx, lf.client, lf.lyricsOvhLimiter, func() (*http.Request, error) {
		return http.NewRequestWithContext(ctx, "GET", searchURL, nil)
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "lyrics.ovh"); err != nil {
		return "", err
	}

	body, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return "", err
	}

	var response struct {
		Lyrics string `json:"lyrics"`
		Error  string `json:"error"`
	}

	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("failed to parse response: %w", err)
	}

	if response.Error != "" {
		return "", fmt.Errorf("%w: lyrics.ovh error: %s", ErrNotFound, response.Error)
	}

	if response.Lyrics == "" {
		return "", fmt.Errorf("%w: no lyrics found", ErrNotFound)
	}

	return response.Lyrics, nil
}

func (lf *lyricsFetcher) fetchFromChartLyrics(ctx context.Context, title, artist string) (string, error) {
	t := lf.normalizeForSearch(title)
	a := lf.normalizeForSearch(artist)
	if t == "" || a == "" {
		return "", fmt.Errorf("missing terms")
	}

	searchURL := fmt.Sprintf("http://api.chartlyrics.com/apiv1.asmx/SearchLyricDirect?artist=%s&song=%s",
		url.QueryEscape(a), url.QueryEscape(t))

	resp, err := doWithRetry(ctx, lf.client, lf.chartLyricsLimiter, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", searchURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "github.com/capable-average/tagTonic/1.0")
		return req, nil
	})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if err := checkHTTPStatus(resp, "chartlyrics"); err != nil {
		return "", err
	}

	data, err := readBoundedBody(resp.Body, maxAPIResponseBytes)
	if err != nil {
		return "", err
	}

	xml := string(data)

	xmlLower := strings.ToLower(xml)
	start := strings.Index(xmlLower, "<lyric>")
	end := strings.Index(xmlLower, "</lyric>")
	if start == -1 || end == -1 || end <= start+7 {
		return "", fmt.Errorf("%w: no lyrics tag", ErrNotFound)
	}

	lyric := xml[start+7 : end]
	lyric = strings.TrimSpace(lyric)
	if lyric == "" {
		return "", fmt.Errorf("%w: empty lyric", ErrNotFound)
	}

	replacer := strings.NewReplacer(
		"&quot;", "\"",
		"&amp;", "&",
		"&apos;", "'",
		"&lt;", "<",
		"&gt;", ">",
	)
	lyric = replacer.Replace(lyric)
	lyric = regexp.MustCompile(`([.!?])\s+([A-Z])`).ReplaceAllString(lyric, "$1\n$2")

	return lyric, nil
}
