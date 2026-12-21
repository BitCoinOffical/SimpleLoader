package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	stdhtml "html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/domain/models"
	"github.com/BitCoinOffical/SimpleLoader/internal/platforms"
)

const (
	pinterestRequestTimeout = 12 * time.Second
	pinterestWarmupTimeout  = 5 * time.Second
	pinterestMaxHTMLBytes   = int64(8 << 20)
)

var (
	pinterestPinIDPattern = regexp.MustCompile(`^[0-9]{5,30}$`)
	pinterestShortPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)
	pinterestFormatIDChar = regexp.MustCompile(`[^a-z0-9]+`)
	pinterestScriptRE     = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script\s*>`)
	pinterestAttrRE       = regexp.MustCompile(`(?is)([^\s=]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	pinterestRawVideoRE   = regexp.MustCompile(`(?i)https://v[0-9]*\.pinimg\.com/videos/[^"'\\\s<>]+?\.(?:mp4|m3u8|m4v)(?:\?[^"'\\\s<>]*)?`)
)

type pinterestExtractor struct {
	client *http.Client

	sessionMu    sync.Mutex
	sessionReady bool
}

type pinterestPin struct {
	ID           string
	CanonicalURL string
	Title        string
	Thumbnail    string
	Duration     *float64
	Formats      []pinterestMediaFormat
}

type pinterestMediaFormat struct {
	ID       string  `json:"-"`
	URL      string  `json:"url"`
	Width    int     `json:"width"`
	Height   int     `json:"height"`
	Ext      string  `json:"-"`
	TBR      float64 `json:"bitrate"`
	Duration float64 `json:"duration"`
	Key      string  `json:"-"`
}

func newPinterestExtractor(proxyURL string) *pinterestExtractor {
	proxy, err := url.Parse(proxyURL)
	if err != nil || proxy.Scheme != "http" || proxy.Host == "" {
		return &pinterestExtractor{}
	}

	transport := &http.Transport{
		Proxy: http.ProxyURL(proxy),
		// Match a conventional browser page fetch. Pinterest's SSR payload can
		// differ when the first request is made over a non-browser HTTP/2 path.
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          24,
		MaxIdleConnsPerHost:   8,
		MaxConnsPerHost:       8,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return &pinterestExtractor{}
	}
	return &pinterestExtractor{client: &http.Client{
		Transport: transport,
		Jar:       jar,
		Timeout:   pinterestRequestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many Pinterest redirects")
			}
			if !isPinterestHost(req.URL.Hostname()) || req.URL.Scheme != "https" || (req.URL.Port() != "" && req.URL.Port() != "443") {
				return errors.New("Pinterest redirect target is not allowed")
			}
			return nil
		},
	}}
}

func setPinterestBrowserHeaders(request *http.Request, referer string) {
	request.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36")
	request.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	request.Header.Set("Accept-Language", "en-US,en;q=0.9")
	request.Header.Set("Cache-Control", "no-cache")
	request.Header.Set("Pragma", "no-cache")
	request.Header.Set("Upgrade-Insecure-Requests", "1")
	request.Header.Set("Sec-CH-UA", `"Chromium";v="122", "Not(A:Brand";v="24", "Google Chrome";v="122"`)
	request.Header.Set("Sec-CH-UA-Mobile", "?0")
	request.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	request.Header.Set("Sec-Fetch-Dest", "document")
	request.Header.Set("Sec-Fetch-Mode", "navigate")
	request.Header.Set("Sec-Fetch-Site", "none")
	request.Header.Set("Sec-Fetch-User", "?1")
	if referer != "" {
		request.Header.Set("Referer", referer)
	}
}

// warmSession performs one ordinary public homepage request so the cookie jar
// receives the same baseline cookies as a browser before the pin page is read.
// It does not authenticate or bypass a Pinterest access restriction.
func (e *pinterestExtractor) warmSession(ctx context.Context) error {
	e.sessionMu.Lock()
	defer e.sessionMu.Unlock()
	if e.sessionReady {
		return nil
	}

	warmCtx, cancel := context.WithTimeout(ctx, pinterestWarmupTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(warmCtx, http.MethodGet, "https://www.pinterest.com/", nil)
	if err != nil {
		return fmt.Errorf("build Pinterest session request: %w", err)
	}
	setPinterestBrowserHeaders(request, "")
	response, err := e.client.Do(request)
	if err != nil {
		return fmt.Errorf("initialize Pinterest public session: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 256<<10))
	// Avoid repeating the same homepage request after an HTTP-level denial;
	// transport failures still leave sessionReady false and can be retried.
	e.sessionReady = true
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Pinterest homepage returned HTTP %d while initializing public session", response.StatusCode)
	}
	if response.Request == nil || response.Request.URL == nil || !isPinterestHost(response.Request.URL.Hostname()) {
		return errors.New("Pinterest homepage redirected to an unexpected destination")
	}
	return nil
}

func isPinterestHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == "pin.it" || host == "pinterest.com" || strings.HasSuffix(host, ".pinterest.com") || host == "pinterest.ru" || strings.HasSuffix(host, ".pinterest.ru")
}

func isPinterestURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil {
		return false
	}
	return isPinterestHost(parsed.Hostname())
}

func (e *pinterestExtractor) extract(ctx context.Context, rawURL string) (*pinterestPin, error) {
	if e == nil || e.client == nil {
		return nil, errors.New("Pinterest extractor is unavailable")
	}
	if ctx == nil {
		return nil, errors.New("Pinterest extraction context is nil")
	}

	// A normal homepage request warms the cookie jar. Some Pinterest SSR
	// responses omit pin payloads when no baseline session cookies exist.
	warmErr := e.warmSession(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	pinURL, err := e.resolvePinURL(ctx, rawURL)
	if err != nil {
		return nil, fmt.Errorf("resolve Pinterest link: %w", err)
	}
	pinID := pinterestPinID(pinURL)
	if !pinterestPinIDPattern.MatchString(pinID) {
		return nil, errors.New("Pinterest link does not contain a valid public pin ID")
	}

	requestCtx, cancel := context.WithTimeout(ctx, pinterestRequestTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, pinURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build Pinterest page request: %w", err)
	}
	setPinterestBrowserHeaders(request, "https://www.pinterest.com/")

	response, err := e.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("Pinterest public page request failed: %w", err)
	}
	defer response.Body.Close()

	if response.Request == nil || response.Request.URL == nil ||
		!isPinterestURL(response.Request.URL.String()) ||
		pinterestPinID(response.Request.URL.String()) != pinID {
		return nil, errors.New("Pinterest page redirected to an unexpected destination")
	}
	if response.StatusCode != http.StatusOK {
		responseBody, _ := io.ReadAll(io.LimitReader(response.Body, 2049))
		detail := strings.Join(strings.Fields(stdhtml.UnescapeString(string(responseBody))), " ")
		if len(detail) > 512 {
			detail = detail[:512] + "…"
		}
		if detail == "" {
			detail = "empty response body"
		}
		return nil, fmt.Errorf("Pinterest public page returned HTTP %d (%s)", response.StatusCode, detail)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, pinterestMaxHTMLBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read Pinterest public page: %w", err)
	}
	if int64(len(body)) > pinterestMaxHTMLBytes {
		return nil, errors.New("Pinterest public page is too large")
	}

	pin, err := extractPinterestPinHTML(body, pinURL, pinID)
	if err != nil {
		contentType := response.Header.Get("Content-Type")
		finalHost := "unknown"
		if response.Request != nil && response.Request.URL != nil {
			finalHost = response.Request.URL.Hostname()
		}
		if warmErr != nil {
			return nil, fmt.Errorf("Pinterest session warmup also failed (%v); extract Pinterest public page (host=%s content_type=%q html_bytes=%d): %w", warmErr, finalHost, contentType, len(body), err)
		}
		return nil, fmt.Errorf("extract Pinterest public page (host=%s content_type=%q html_bytes=%d): %w", finalHost, contentType, len(body), err)
	}
	return pin, nil
}

// extractPinterestPinHTML reads the public server-rendered page. Pinterest's
// private PinResource endpoint can reject anonymous requests (6427); the page
// may still expose the public pin payload in JSON-LD or Relay SSR data.
func extractPinterestPinHTML(body []byte, pinURL, pinID string) (*pinterestPin, error) {
	rawHTML := stdhtml.UnescapeString(string(body))
	meta := pinterestMetaTags(rawHTML)

	var result *pinterestPin
	for _, payload := range pinterestEmbeddedJSON(rawHTML) {
		for _, candidate := range findPinterestPinObjects(payload, pinID) {
			pin := pinterestPinFromObject(candidate, pinURL, pinID)
			if pin == nil {
				continue
			}
			result = mergePinterestPin(result, pin)
		}
	}

	// JSON-LD and OpenGraph are page-scoped, so they are safe fallbacks when
	// Pinterest omits the full Relay pin object from the initial HTML.
	for _, payload := range pinterestJSONLD(rawHTML) {
		for _, object := range findPinterestVideoObjects(payload) {
			videoURL := firstString(object, "contentUrl", "content_url", "videoUrl")
			if !isPinterestVideoURL(videoURL) {
				continue
			}
			pin := &pinterestPin{ID: pinID, CanonicalURL: pinURL}
			pin.Title = firstNonEmpty(firstString(object, "name", "headline", "description"))
			pin.Formats = append(pin.Formats, pinterestFormatFromURL("JSON_LD", videoURL, object))
			pin.Thumbnail = firstPinterestURL(firstString(object, "thumbnailUrl", "thumbnail_url"))
			result = mergePinterestPin(result, pin)
		}
	}

	if result == nil {
		result = &pinterestPin{ID: pinID, CanonicalURL: pinURL}
	}
	if result.Title == "" {
		result.Title = firstNonEmpty(meta["og:title"], meta["twitter:title"], "Pinterest video")
	}
	if result.Thumbnail == "" {
		result.Thumbnail = firstPinterestURL(meta["og:image"], meta["twitter:image:src"], meta["twitter:image"])
	}
	for _, key := range []string{"og:video", "og:video:url", "twitter:player:stream"} {
		if videoURL := firstPinterestURL(meta[key]); isPinterestVideoURL(videoURL) {
			result.Formats = appendUniquePinterestFormat(result.Formats, pinterestFormatFromURL(key, videoURL, nil))
		}
	}

	if result.Duration == nil {
		for _, value := range []string{meta["video:duration"], meta["og:video:duration"]} {
			if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds > 0 {
				result.Duration = &seconds
				break
			}
		}
	}

	// Some SSR payloads contain direct MP4 URLs in escaped script text without
	// exposing a complete videos.videoList object. Harvest only the strict
	// Pinterest video CDN pattern, then pass it through the same URL validator.
	normalizedHTML := strings.ReplaceAll(rawHTML, `\/`, "/")
	normalizedHTML = strings.ReplaceAll(normalizedHTML, `\u002F`, "/")
	normalizedHTML = strings.ReplaceAll(normalizedHTML, `\u002f`, "/")
	normalizedHTML = strings.ReplaceAll(normalizedHTML, `\u003A`, ":")
	normalizedHTML = strings.ReplaceAll(normalizedHTML, `\u003a`, ":")
	rawVideoURLs := pinterestRawVideoRE.FindAllString(normalizedHTML, -1)
	// Raw HTML URLs are not necessarily associated with the requested pin:
	// Pinterest may embed recommendations in the same document. Only use this
	// weak fallback when the page contains exactly one Pin candidate and one
	// distinct video URL. Exact pin-scoped Relay/JSON-LD data always wins.
	if len(result.Formats) == 0 && countPinterestPinCandidates(pinterestEmbeddedJSON(rawHTML)) <= 1 {
		seenRaw := make(map[string]struct{})
		for index, match := range rawVideoURLs {
			if !isPinterestVideoURL(match) {
				continue
			}
			if _, duplicate := seenRaw[match]; duplicate {
				continue
			}
			seenRaw[match] = struct{}{}
			result.Formats = appendUniquePinterestFormat(result.Formats, pinterestFormatFromURL(fmt.Sprintf("HTML_VIDEO_%d", index), match, nil))
		}
	}

	if len(result.Formats) == 0 {
		return nil, fmt.Errorf("public HTML did not contain video metadata (scripts=%d relay_calls=%d pin_candidates=%d raw_video_urls=%d; page may be private, unavailable, region-restricted, or not server-rendered)",
			len(pinterestScriptRE.FindAllStringSubmatch(rawHTML, -1)),
			strings.Count(rawHTML, "__PWS_RELAY_REGISTER_COMPLETED_REQUEST__"),
			countPinterestPinCandidates(pinterestEmbeddedJSON(rawHTML)),
			len(pinterestRawVideoRE.FindAllString(normalizedHTML, -1)))
	}

	sort.Slice(result.Formats, func(i, j int) bool {
		a, b := result.Formats[i], result.Formats[j]
		// Prefer progressive MP4 over HLS when both are available. HLS remains
		// available as a fallback for pins that publish only an m3u8 playlist.
		aHLS := strings.EqualFold(path.Ext(mustParseURL(a.URL).Path), ".m3u8")
		bHLS := strings.EqualFold(path.Ext(mustParseURL(b.URL).Path), ".m3u8")
		if aHLS != bHLS {
			return !aHLS
		}
		if a.Height != b.Height {
			return a.Height > b.Height
		}
		return a.Key < b.Key
	})
	return result, nil
}

func mergePinterestPin(dst, src *pinterestPin) *pinterestPin {
	if dst == nil {
		return src
	}
	if src == nil {
		return dst
	}
	if dst.Title == "" {
		dst.Title = src.Title
	}
	if dst.Thumbnail == "" {
		dst.Thumbnail = src.Thumbnail
	}
	if dst.Duration == nil {
		dst.Duration = src.Duration
	}
	for _, format := range src.Formats {
		dst.Formats = appendUniquePinterestFormat(dst.Formats, format)
	}
	return dst
}

func appendUniquePinterestFormat(formats []pinterestMediaFormat, candidate pinterestMediaFormat) []pinterestMediaFormat {
	if !isPinterestVideoURL(candidate.URL) {
		return formats
	}
	for _, existing := range formats {
		if existing.URL == candidate.URL {
			return formats
		}
	}
	if candidate.ID == "" {
		candidate.ID = pinterestFormatID(candidate.Key)
	}
	return append(formats, candidate)
}

func pinterestFormatFromURL(key, rawURL string, fields map[string]any) pinterestMediaFormat {
	parsed, _ := url.Parse(rawURL)
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(parsed.Path)), ".")
	if ext == "m3u8" {
		ext = "mp4"
	}
	format := pinterestMediaFormat{Key: key, ID: pinterestFormatID(key), URL: rawURL, Ext: ext}
	if fields != nil {
		format.Width = pinterestInt(fields["width"])
		format.Height = pinterestInt(fields["height"])
		format.TBR = pinterestFloat(fields["bitrate"]) / 1000
		format.Duration = pinterestDuration(fields["duration"])
	}
	if format.Height <= 0 {
		format.Height = pinterestHeightFromKey(key)
	}
	return format
}

func pinterestPinFromObject(object map[string]any, pinURL, pinID string) *pinterestPin {
	pin := &pinterestPin{
		ID:           pinID,
		CanonicalURL: pinURL,
		Title:        firstString(object, "title", "gridTitle", "grid_title", "seoTitle", "seo_title", "name"),
	}
	pin.Thumbnail = pinterestImageFromObject(object)
	collectPinterestFormats(object, &pin.Formats, &pin.Duration)
	if len(pin.Formats) == 0 {
		return nil
	}
	return pin
}

func collectPinterestFormats(value any, formats *[]pinterestMediaFormat, duration **float64) {
	add := func(key, mediaURL string, fields map[string]any) {
		if !isPinterestVideoURL(mediaURL) {
			return
		}
		if key == "" {
			key = "VIDEO"
		}
		candidate := pinterestFormatFromURL(key, mediaURL, fields)
		*formats = appendUniquePinterestFormat(*formats, candidate)
		if *duration == nil && candidate.Duration > 0 {
			seconds := candidate.Duration
			*duration = &seconds
		}
	}

	var walk func(any, string)
	walk = func(current any, formatKey string) {
		switch node := current.(type) {
		case map[string]any:
			for key, child := range node {
				lowerKey := strings.ToLower(key)
				nextFormatKey := formatKey
				// Pinterest has used classic videos.video_list.V_720P and
				// newer videoDataV2.videoList720P.v720P / videoListMobile.
				if strings.HasPrefix(lowerKey, "videolist") || strings.HasPrefix(lowerKey, "video_list") {
					nextFormatKey = key
				} else if pinterestHeightFromKey(key) > 0 || strings.Contains(lowerKey, "hls") {
					nextFormatKey = key
				}

				if mediaURL, ok := child.(string); ok && isPinterestVideoURL(mediaURL) {
					candidateKey := nextFormatKey
					if candidateKey == "" || strings.HasPrefix(strings.ToLower(candidateKey), "videolist") || strings.HasPrefix(strings.ToLower(candidateKey), "video_list") {
						candidateKey = key
					}
					add(candidateKey, mediaURL, node)
					continue
				}
				walk(child, nextFormatKey)
			}
		case []any:
			for _, child := range node {
				walk(child, formatKey)
			}
		case string:
			// Some Relay variants store video URLs directly in arrays.
			add(formatKey, node, nil)
		}
	}
	walk(value, "")
}

func pinterestImageFromObject(object map[string]any) string {
	bestURL := ""
	bestArea := -1
	for key, raw := range object {
		if strings.EqualFold(key, "images") {
			images, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			for _, candidate := range images {
				if image, ok := candidate.(map[string]any); ok {
					imageURL := firstPinterestURL(firstString(image, "url"))
					area := pinterestInt(image["width"]) * pinterestInt(image["height"])
					if imageURL != "" && area > bestArea {
						bestURL, bestArea = imageURL, area
					}
				}
			}
		} else if strings.HasPrefix(strings.ToLower(key), "images_") {
			if image, ok := raw.(map[string]any); ok {
				imageURL := firstPinterestURL(firstString(image, "url"))
				area := pinterestInt(image["width"]) * pinterestInt(image["height"])
				if imageURL != "" && area > bestArea {
					bestURL, bestArea = imageURL, area
				}
			}
		}
	}
	return bestURL
}

func findPinterestPinObjects(payload any, pinID string) []map[string]any {
	var matching []map[string]any
	var unidentified []map[string]any
	seen := make(map[string]struct{})
	add := func(candidate map[string]any, isMatch bool) {
		encoded, _ := json.Marshal(candidate)
		fingerprint := string(encoded)
		if _, duplicate := seen[fingerprint]; duplicate {
			return
		}
		seen[fingerprint] = struct{}{}
		if isMatch {
			matching = append(matching, candidate)
		} else {
			unidentified = append(unidentified, candidate)
		}
	}

	var walk func(any)
	walk = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			if pinterestLooksLikePin(node) {
				if matches, hasID := pinterestObjectMatchesPinID(node, pinID); matches {
					add(node, true)
				} else if !hasID {
					add(node, false)
				}
			}
			// __PWS_INITIAL_PROPS__.initialReduxState.pins can be keyed by
			// the numeric pin ID. In some payloads the cached Pin object omits
			// its own ID, so the dictionary key is the authoritative identity.
			for key, child := range node {
				if key == pinID {
					if candidate, ok := child.(map[string]any); ok && pinterestLooksLikePin(candidate) {
						add(candidate, true)
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(payload)
	if len(matching) > 0 {
		return matching
	}
	// Only use an unidentified Relay object when the page has exactly one
	// candidate. Never guess among multiple recommended pins.
	if len(unidentified) == 1 {
		return unidentified
	}
	return nil
}

func pinterestObjectMatchesPinID(object map[string]any, pinID string) (matches, hasID bool) {
	for _, key := range []string{"entityId", "entity_id", "pin_id", "pinId", "id"} {
		if candidate, ok := object[key]; ok {
			if id := normalizePinterestID(candidate); id != "" {
				hasID = true
				if id == pinID {
					return true, true
				}
			}
		}
	}
	return false, hasID
}

func pinterestLooksLikePin(object map[string]any) bool {
	for key := range object {
		lower := strings.ToLower(key)
		if lower == "videos" || lower == "storypindata" || lower == "story_pin_data" ||
			lower == "videodatav2" || lower == "video_data_v2" ||
			lower == "images" || strings.HasPrefix(lower, "images_") ||
			lower == "imagesignature" || lower == "image_signature" ||
			lower == "gridtitle" || lower == "grid_title" || lower == "seotitle" || lower == "seo_title" {
			return true
		}
	}
	return strings.EqualFold(firstString(object, "__typename", "type"), "Pin")
}

func countPinterestPinCandidates(payloads []any) int {
	count := 0
	var walk func(any)
	walk = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			if pinterestLooksLikePin(node) {
				count++
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	for _, payload := range payloads {
		walk(payload)
	}
	return count
}

func normalizePinterestID(value any) string {
	var raw string
	switch typed := value.(type) {
	case string:
		raw = typed
	case json.Number:
		raw = typed.String()
	case float64:
		raw = strconv.FormatInt(int64(typed), 10)
	}
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "Pin:") {
		raw = strings.TrimPrefix(raw, "Pin:")
	} else if strings.HasPrefix(raw, "UGlu:") {
		raw = strings.TrimPrefix(raw, "UGlu:")
	} else {
		decoders := []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding}
		for _, decoder := range decoders {
			decoded, err := decoder.DecodeString(raw)
			if err != nil {
				continue
			}
			decodedText := string(decoded)
			if strings.HasPrefix(decodedText, "Pin:") {
				raw = strings.TrimPrefix(decodedText, "Pin:")
				break
			}
		}
	}
	if pinterestPinIDPattern.MatchString(raw) {
		return raw
	}
	return ""
}

func pinterestEmbeddedJSON(rawHTML string) []any {
	var payloads []any
	// Relay registration calls can appear in inline bootstrap markup around
	// script boundaries; inspect the full document as well as individual tags.
	payloads = append(payloads, extractPinterestRelayPayloads(rawHTML)...)
	for _, match := range pinterestScriptRE.FindAllStringSubmatch(rawHTML, -1) {
		attrs := pinterestParseAttributes(match[1])
		content := strings.TrimSpace(match[2])
		if content == "" {
			continue
		}
		lowerContent := strings.ToLower(content)
		id := strings.ToLower(attrs["id"])
		typeName := strings.ToLower(attrs["type"])
		isInteresting := typeName == "application/ld+json" || id == "__pws_data__" || id == "__pws_initial_props__" ||
			strings.Contains(lowerContent, "video_list") || strings.Contains(lowerContent, "videolist") ||
			strings.Contains(lowerContent, "videourls") || strings.Contains(lowerContent, "images_") ||
			strings.Contains(lowerContent, "pinimg.com") || strings.Contains(lowerContent, "__pws_relay_register_completed_request__")
		if !isInteresting {
			continue
		}
		content = strings.TrimSpace(stdhtml.UnescapeString(content))
		if decoded, err := decodePinterestJSON(content); err == nil {
			if encoded, ok := decoded.(string); ok {
				if nested, nestedErr := decodePinterestJSON(encoded); nestedErr == nil {
					decoded = nested
				}
			}
			payloads = append(payloads, decoded)
			continue
		}
		// Relay payloads were scanned once across the complete document above.
		// Keep script-local parsing for standalone JSON assignments only.
		payloads = append(payloads, extractPinterestJSONAssignments(content)...)
	}
	return payloads
}

func pinterestJSONLD(rawHTML string) []any {
	var payloads []any
	for _, match := range pinterestScriptRE.FindAllStringSubmatch(rawHTML, -1) {
		attrs := pinterestParseAttributes(match[1])
		if !strings.EqualFold(attrs["type"], "application/ld+json") {
			continue
		}
		if value, err := decodePinterestJSON(stdhtml.UnescapeString(strings.TrimSpace(match[2]))); err == nil {
			payloads = append(payloads, value)
		}
	}
	return payloads
}

func extractPinterestRelayPayloads(script string) []any {
	var payloads []any
	marker := "__PWS_RELAY_REGISTER_COMPLETED_REQUEST__("
	for offset := 0; ; {
		index := strings.Index(script[offset:], marker)
		if index < 0 {
			break
		}
		index += offset + len(marker)
		// Skip the first JS string argument without confusing escaped quotes.
		inString, escaped := false, false
		for index < len(script) {
			ch := script[index]
			if inString {
				if escaped {
					escaped = false
				} else if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					inString = false
				}
			} else if ch == '"' {
				inString = true
			} else if ch == ',' {
				index++
				break
			}
			index++
		}
		for index < len(script) && (script[index] == ' ' || script[index] == '\n' || script[index] == '\r' || script[index] == '\t') {
			index++
		}
		if index >= len(script) || script[index] != '{' {
			offset = index
			if offset >= len(script) {
				break
			}
			continue
		}
		blob := pinterestBalancedJSONObject(script, index)
		if blob != "" {
			if payload, err := decodePinterestJSON(blob); err == nil {
				payloads = append(payloads, payload)
			}
			offset = index + len(blob)
		} else {
			offset = index + 1
		}
		if offset >= len(script) {
			break
		}
	}
	return payloads
}

func extractPinterestJSONAssignments(script string) []any {
	var payloads []any
	for index := 0; index < len(script); index++ {
		if script[index] != '{' {
			continue
		}
		blob := pinterestBalancedJSONObject(script, index)
		if blob == "" {
			continue
		}
		if strings.Contains(blob, "video_list") || strings.Contains(blob, "videoList") || strings.Contains(blob, "videoUrls") || strings.Contains(blob, "imageSignature") {
			if payload, err := decodePinterestJSON(blob); err == nil {
				payloads = append(payloads, payload)
			}
		}
		index += len(blob) - 1
	}
	return payloads
}

func pinterestBalancedJSONObject(source string, start int) string {
	if start < 0 || start >= len(source) || source[start] != '{' {
		return ""
	}
	depth, inString, escaped := 0, false, false
	for index := start; index < len(source); index++ {
		ch := source[index]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return source[start : index+1]
			}
		}
	}
	return ""
}

func decodePinterestJSON(raw string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func pinterestParseAttributes(raw string) map[string]string {
	attrs := make(map[string]string)
	for _, match := range pinterestAttrRE.FindAllStringSubmatch(raw, -1) {
		value := match[2]
		if value == "" {
			value = match[3]
		}
		if value == "" {
			value = match[4]
		}
		attrs[strings.ToLower(match[1])] = value
	}
	return attrs
}

func pinterestMetaTags(rawHTML string) map[string]string {
	meta := make(map[string]string)
	metaRE := regexp.MustCompile(`(?is)<meta\b([^>]+)>`)
	for _, match := range metaRE.FindAllStringSubmatch(rawHTML, -1) {
		attrs := pinterestParseAttributes(match[1])
		key := attrs["property"]
		if key == "" {
			key = attrs["name"]
		}
		if key != "" && attrs["content"] != "" {
			meta[strings.ToLower(key)] = attrs["content"]
		}
	}
	return meta
}

func findPinterestVideoObjects(payload any) []map[string]any {
	var found []map[string]any
	var walk func(any)
	walk = func(value any) {
		switch node := value.(type) {
		case map[string]any:
			typeValue := strings.ToLower(firstString(node, "@type"))
			if rawType, ok := node["@type"].([]any); ok {
				for _, candidate := range rawType {
					if value, ok := candidate.(string); ok && strings.EqualFold(value, "VideoObject") {
						typeValue = "videoobject"
						break
					}
				}
			}
			if (typeValue == "videoobject" || firstString(node, "contentUrl", "content_url") != "") && firstPinterestURL(firstString(node, "contentUrl", "content_url")) != "" {
				found = append(found, node)
			}
			for _, child := range node {
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		}
	}
	walk(payload)
	return found
}

func firstString(object map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := object[key]
		if !ok {
			continue
		}
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func firstPinterestURL(values ...string) string {
	for _, value := range values {
		if validPinterestMediaURL(value) {
			return value
		}
	}
	return ""
}

func isPinterestVideoURL(raw string) bool {
	if !validPinterestMediaURL(raw) {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	mediaPath := strings.ToLower(parsed.Path)
	return strings.Contains(mediaPath, "/videos/") &&
		(strings.HasSuffix(mediaPath, ".mp4") || strings.HasSuffix(mediaPath, ".m3u8") || strings.HasSuffix(mediaPath, ".m4v"))
}

func pinterestInt(value any) int {
	return int(pinterestFloat(value))
}

func pinterestFloat(value any) float64 {
	switch typed := value.(type) {
	case json.Number:
		parsed, _ := typed.Float64()
		return parsed
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	}
	return 0
}

func pinterestDuration(value any) float64 {
	duration := pinterestFloat(value)
	if duration >= 1000 {
		duration /= 1000
	}
	return duration
}

func (e *pinterestExtractor) resolvePinURL(ctx context.Context, rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || !isPinterestHost(parsed.Hostname()) || (parsed.Port() != "" && parsed.Port() != "443") {
		return "", errors.New("invalid Pinterest URL")
	}
	if !strings.EqualFold(parsed.Hostname(), "pin.it") {
		id := pinterestPinID(rawURL)
		if !pinterestPinIDPattern.MatchString(id) {
			return "", errors.New("expected a single Pinterest pin URL")
		}
		return canonicalPinterestURL(parsed, id), nil
	}

	shortCode := strings.Trim(parsed.Path, "/")
	if !pinterestShortPattern.MatchString(shortCode) {
		return "", errors.New("invalid Pinterest short link")
	}
	redirectURL := "https://api.pinterest.com/url_shortener/" + url.PathEscape(shortCode) + "/redirect/"
	// Pinterest's short-link endpoint returns the destination in a 302 Location
	// header for HEAD requests. Do not let net/http follow that redirect: we need
	// to validate the destination before using it.
	shortClient := *e.client
	shortClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodHead, redirectURL, nil)
	if err != nil {
		return "", fmt.Errorf("build Pinterest short-link request: %w", err)
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	response, err := shortClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("resolve Pinterest short link: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))

	if response.StatusCode != http.StatusMovedPermanently &&
		response.StatusCode != http.StatusFound &&
		response.StatusCode != http.StatusSeeOther &&
		response.StatusCode != http.StatusTemporaryRedirect &&
		response.StatusCode != http.StatusPermanentRedirect {
		return "", fmt.Errorf("Pinterest short-link endpoint returned HTTP %d without a redirect", response.StatusCode)
	}

	finalURL, err := response.Location()
	if err != nil {
		return "", fmt.Errorf("Pinterest short-link response has no valid Location: %w", err)
	}
	if finalURL.Scheme != "https" || finalURL.User != nil ||
		(finalURL.Port() != "" && finalURL.Port() != "443") ||
		(!isPinterestHost(finalURL.Hostname()) && platforms.Name(strings.ToLower(finalURL.Hostname())) != "Pinterest") || strings.EqualFold(finalURL.Hostname(), "pin.it") {
		return "", errors.New("Pinterest short link resolved to a non-Pinterest destination")
	}
	id := pinterestPinID(finalURL.String())
	if !pinterestPinIDPattern.MatchString(id) {
		return "", errors.New("Pinterest short link did not resolve to a public pin")
	}
	return canonicalPinterestURL(finalURL, id), nil
}

func pinterestPinID(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "pin" {
			candidate := parts[i+1]
			if separator := strings.LastIndex(candidate, "--"); separator >= 0 {
				candidate = candidate[separator+2:]
			}
			return candidate
		}
	}
	return ""
}

func canonicalPinterestURL(parsed *url.URL, pinID string) string {
	host := strings.ToLower(parsed.Hostname())
	if strings.HasSuffix(host, ".ru") || host == "pinterest.ru" {
		host = "www.pinterest.ru"
	} else {
		host = "www.pinterest.com"
	}
	return "https://" + host + "/pin/" + pinID + "/"
}

func validPinterestMediaURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" {
		return false
	}
	if parsed.Port() != "" && parsed.Port() != "443" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	return host == "pinimg.com" || strings.HasSuffix(host, ".pinimg.com")
}

func pinterestFormatID(key string) string {
	value := strings.ToLower(key)
	value = pinterestFormatIDChar.ReplaceAllString(value, "_")
	value = strings.Trim(value, "_")
	if len(value) > 55 {
		value = value[:55]
	}
	return "pin_" + value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return "Pinterest video"
}

func mustParseURL(raw string) *url.URL {
	parsed, _ := url.Parse(raw)
	return parsed
}

func (pin *pinterestPin) selectFormat(formatID string) (pinterestMediaFormat, error) {
	if pin == nil || len(pin.Formats) == 0 {
		return pinterestMediaFormat{}, errors.New("Pinterest video formats are unavailable")
	}
	if formatID != "" {
		for _, format := range pin.Formats {
			if format.ID == formatID {
				return format, nil
			}
		}
		return pinterestMediaFormat{}, errors.New("selected Pinterest format is no longer available")
	}
	// Progressive MP4 is cheaper to stream and does not require playlist
	// parsing. HLS remains a fallback when the pin has no direct MP4 variant.
	for _, format := range pin.Formats {
		if !strings.EqualFold(path.Ext(mustParseURL(format.URL).Path), ".m3u8") {
			return format, nil
		}
	}
	return pin.Formats[0], nil
}

func pinterestVideoModel(pin *pinterestPin) models.Video {
	video := models.Video{Title: stringPointer(pin.Title)}
	if pin.Duration != nil && *pin.Duration > 0 {
		video.Duration = pin.Duration
	}
	if pin.Thumbnail != "" {
		video.Thumbnail = stringPointer(pin.Thumbnail)
	}
	isLive := false
	video.IsLive = &isLive
	for _, format := range pin.Formats {
		id := format.ID
		entry := &models.Formats{FormatID: &id, Ext: stringPointer(format.Ext)}
		if format.Height > 0 {
			entry.Height = floatPointer(float64(format.Height))
		}
		if format.Width > 0 {
			entry.Width = floatPointer(float64(format.Width))
		}
		if format.TBR > 0 {
			entry.TBR = floatPointer(format.TBR)
		}
		if format.Height > 0 {
			entry.Resolution = stringPointer(fmt.Sprintf("%dp", format.Height))
		} else if format.Ext != "" {
			entry.Resolution = stringPointer(strings.ToUpper(format.Ext))
		}
		video.Formats = append(video.Formats, entry)
	}
	return video
}

func pinterestHeightFromKey(key string) int {
	upper := strings.ToUpper(key)
	for _, height := range []int{4320, 2160, 1440, 1080, 720, 576, 540, 480, 360, 240, 144} {
		if strings.Contains(upper, strconv.Itoa(height)+"P") {
			return height
		}
	}
	return 0
}

func (h *VideoHandler) resolvePinterestMedia(ctx context.Context, sourceURL, formatID string) (mediaURL, referer string, isPinterest bool, err error) {
	if !isPinterestURL(sourceURL) {
		return "", "", false, nil
	}
	if h.pinterest == nil {
		return "", "", true, errors.New("Pinterest extractor is unavailable")
	}
	pin, err := h.pinterest.extract(ctx, sourceURL)
	if err != nil {
		return "", "", true, err
	}
	format, err := pin.selectFormat(formatID)
	if err != nil {
		return "", "", true, err
	}
	return format.URL, pin.CanonicalURL, true, nil
}
