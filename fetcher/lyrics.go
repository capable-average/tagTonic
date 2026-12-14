package fetcher

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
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
		TrackName    string `json:"trackName"`
		ArtistName   string `json:"artistName"`
		PlainLyrics  string `json:"plainLyrics"`
		Instrumental bool   `json:"instrumental"`
	}
	if err := json.Unmarshal(sBody, &items); err != nil {
		return "", fmt.Errorf("failed to parse lrclib search response: %w", err)
	}

	normTitle := lf.normalizeForSearch(title)
	normArtist := lf.normalizeForSearch(artist)
	bestScore := 0.0
	var bestLyrics string

	for _, it := range items {
		lyrics := strings.TrimSpace(it.PlainLyrics)
		if lyrics == "" {
			continue
		}
		tScore := lf.calculateSimilarity(normTitle, lf.normalizeForSearch(it.TrackName))
		aScore := lf.calculateSimilarity(normArtist, lf.normalizeForSearch(it.ArtistName))
		if tScore < 0.6 || aScore < 0.6 {
			continue
		}
		score := tScore*0.6 + aScore*0.4
		if score > bestScore {
			bestScore = score
			bestLyrics = lyrics
		}
	}
	if bestLyrics != "" {
		return bestLyrics, nil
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

	lyrics, err := extractGeniusLyrics(body)
	if err != nil {
		return "", err
	}
	if len(strings.TrimSpace(lyrics)) <= 50 {
		return "", fmt.Errorf("%w: could not extract lyrics from genius page", ErrNotFound)
	}
	return lyrics, nil
}

func htmlAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func isGeniusExcludedNode(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	if n.Data == "script" || n.Data == "style" {
		return true
	}
	if htmlAttr(n, "data-exclude-from-selection") == "true" {
		return true
	}
	return strings.Contains(htmlAttr(n, "class"), "LyricsHeader")
}

func writeNodeText(b *strings.Builder, n *html.Node, skip func(*html.Node) bool) {
	if skip != nil && skip(n) {
		return
	}
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
		return
	case html.ElementNode:
		if n.Data == "br" {
			b.WriteByte('\n')
			return
		}
		isBlock := n.Data == "div" || n.Data == "p"
		if isBlock {
			b.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			writeNodeText(b, c, skip)
		}
		if isBlock {
			b.WriteByte('\n')
		}
		return
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		writeNodeText(b, c, skip)
	}
}

func extractGeniusLyrics(body []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("failed to parse genius HTML: %w", err)
	}

	var containers []*html.Node
	var fallbacks []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "div" {
			if htmlAttr(n, "data-lyrics-container") == "true" {
				containers = append(containers, n)
				return
			}
			if htmlAttr(n, "id") == "lyrics-root" || strings.Contains(htmlAttr(n, "class"), "lyrics") {
				fallbacks = append(fallbacks, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	nodes := containers
	if len(nodes) == 0 {
		nodes = fallbacks
	}
	if len(nodes) == 0 {
		return "", fmt.Errorf("%w: could not extract lyrics from genius page", ErrNotFound)
	}

	var raw strings.Builder
	for _, n := range nodes {
		writeNodeText(&raw, n, isGeniusExcludedNode)
		raw.WriteByte('\n')
	}
	return cleanLyricsLines(raw.String()), nil
}

var geniusMetaLineRe = regexp.MustCompile(`^\d+\s*(Contributor|Contributors|Translation|Embed|Share)`)

func cleanLyricsLines(raw string) string {
	lines := strings.Split(raw, "\n")
	var cleanLines []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if geniusMetaLineRe.MatchString(line) {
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

	lyrics, err := extractAZLyrics(body)
	if err != nil {
		return "", err
	}

	if len(strings.TrimSpace(lyrics)) < 20 {
		return "", fmt.Errorf("%w: lyrics too short, probably not found", ErrNotFound)
	}

	return lyrics, nil
}

func extractAZLyrics(body []byte) (string, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("failed to parse azlyrics HTML: %w", err)
	}

	var markerNode *html.Node
	var findComment func(*html.Node)
	findComment = func(n *html.Node) {
		if markerNode != nil {
			return
		}
		if n.Type == html.CommentNode && strings.Contains(n.Data, "Usage of azlyrics.com content") {
			markerNode = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findComment(c)
		}
	}
	findComment(doc)

	if markerNode == nil {
		return "", fmt.Errorf("%w: could not find lyrics start marker", ErrNotFound)
	}

	var raw strings.Builder
	for sib := markerNode.NextSibling; sib != nil; sib = sib.NextSibling {
		writeNodeText(&raw, sib, func(n *html.Node) bool {
			return n.Type == html.ElementNode && (n.Data == "script" || n.Data == "style")
		})
	}
	return cleanLyricsLines(raw.String()), nil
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

	lyric, err := extractChartLyricsXML(data)
	if err != nil {
		return "", err
	}
	lyric = chartLyricsSentenceBreakRe.ReplaceAllString(lyric, "$1\n$2")

	return lyric, nil
}

var chartLyricsSentenceBreakRe = regexp.MustCompile(`([.!?])\s+([A-Z])`)

func extractChartLyricsXML(data []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("failed to parse chartlyrics XML: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, "lyric") {
			var lyric string
			if err := dec.DecodeElement(&lyric, &se); err != nil {
				return "", fmt.Errorf("failed to decode chartlyrics lyric element: %w", err)
			}
			lyric = strings.TrimSpace(lyric)
			if lyric == "" {
				return "", fmt.Errorf("%w: empty lyric", ErrNotFound)
			}
			return lyric, nil
		}
	}
	return "", fmt.Errorf("%w: no lyrics tag", ErrNotFound)
}
