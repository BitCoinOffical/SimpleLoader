package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
)

type pinterestRoundTripper func(*http.Request) (*http.Response, error)

func (f pinterestRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func pinterestTestResponse(request *http.Request, status int, header http.Header, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

const pinterestTestPinID = "1234567890123456789"

func pinterestTestClient(t *testing.T, transport http.RoundTripper) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}
	return &http.Client{Transport: transport, Jar: jar}
}

func pinterestTestPage() string {
	return `<html><head>
<meta property="og:title" content="Public SSR test pin">
<meta property="og:image" content="https://i.pinimg.com/originals/aa/bb/cc/thumb.jpg">
</head><body><script id="__PWS_DATA__" type="application/json">
{"props":{"pin":{"id":"` + pinterestTestPinID + `","__typename":"Pin","gridTitle":"Public SSR test pin","images":{"orig":{"url":"https://i.pinimg.com/originals/aa/bb/cc/thumb.jpg","width":1000,"height":1500}},"videos":{"videoList":{"V_HLSV4":{"url":"https://v1.pinimg.com/videos/mc/720p/master.m3u8","width":1280,"height":720,"duration":12300},"V_720P":{"url":"https://v1.pinimg.com/videos/mc/720p/video.mp4","width":1280,"height":720,"duration":12300}}}}}}
</script></body></html>`
}

func TestPinterestURLAndMediaValidation(t *testing.T) {
	for _, raw := range []string{
		"https://www.pinterest.com/pin/1234567890123456789/",
		"https://www.pinterest.com/pin/title--1234567890123456789/",
		"https://pin.it/abc123",
	} {
		if !isPinterestURL(raw) {
			t.Errorf("isPinterestURL(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{
		"https://evilpinterest.com/pin/1234567890123456789/",
		"https://user@pinterest.com/pin/1234567890123456789/",
		"http://www.pinterest.com/pin/1234567890123456789/",
	} {
		if isPinterestURL(raw) {
			t.Errorf("isPinterestURL(%q) = true, want false", raw)
		}
	}
	if got := pinterestPinID("https://www.pinterest.com/pin/title--" + pinterestTestPinID + "/"); got != pinterestTestPinID {
		t.Fatalf("pinterestPinID() = %q, want %q", got, pinterestTestPinID)
	}
	for _, raw := range []string{
		"https://i.pinimg.com/originals/aa/bb/cc/image.jpg",
		"https://v1.pinimg.com/videos/mc/720p/video.mp4",
	} {
		if !validPinterestMediaURL(raw) {
			t.Errorf("validPinterestMediaURL(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{
		"http://v1.pinimg.com/videos/video.mp4",
		"https://notpinimg.com/videos/video.mp4",
		"https://v1.pinimg.com.evil.example/videos/video.mp4",
		"https://example.com/video.mp4",
	} {
		if validPinterestMediaURL(raw) {
			t.Errorf("validPinterestMediaURL(%q) = true, want false", raw)
		}
	}
	if isPinterestVideoURL("https://v1.pinimg.com/originals/aa/bb/cc/image.jpg") {
		t.Fatal("image URL was accepted as a video URL")
	}
}

func TestPinterestSSRExtractorReadsPinAndPrefersMP4(t *testing.T) {
	client := pinterestTestClient(t, pinterestRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet && request.URL.Host == "www.pinterest.com" && request.URL.Path == "/" {
			return pinterestTestResponse(request, http.StatusOK, make(http.Header), `<html></html>`), nil
		}
		if request.Method != http.MethodGet || request.URL.Host != "www.pinterest.com" || request.URL.Path != "/pin/"+pinterestTestPinID+"/" {
			t.Fatalf("unexpected Pinterest page request: %s %s", request.Method, request.URL)
		}
		if !strings.Contains(request.Header.Get("Accept"), "text/html") || request.Header.Get("Sec-Fetch-Mode") != "navigate" {
			t.Fatal("Pinterest page request is missing browser navigation headers")
		}
		return pinterestTestResponse(request, http.StatusOK, make(http.Header), pinterestTestPage()), nil
	}))
	extractor := &pinterestExtractor{client: client}

	pin, err := extractor.extract(context.Background(), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/")
	if err != nil {
		t.Fatalf("extract() error: %v", err)
	}
	if pin.ID != pinterestTestPinID || pin.Title != "Public SSR test pin" || pin.Thumbnail == "" {
		t.Fatalf("pin metadata was not extracted: %#v", pin)
	}
	if len(pin.Formats) != 2 {
		t.Fatalf("formats count = %d, want 2", len(pin.Formats))
	}
	selected, err := pin.selectFormat("")
	if err != nil {
		t.Fatalf("selectFormat() error: %v", err)
	}
	if !strings.HasSuffix(selected.URL, ".mp4") || selected.Height != 720 {
		t.Fatalf("default format = %#v, want 720p progressive MP4", selected)
	}
	if pin.Duration == nil || *pin.Duration != 12.3 {
		t.Fatalf("duration = %v, want 12.3 seconds", pin.Duration)
	}
	model := pinterestVideoModel(pin)
	if model.Duration == nil || *model.Duration != 12.3 || len(model.Formats) != 2 {
		t.Fatalf("Pinterest video model is incomplete: %#v", model)
	}
}

func TestPinterestSSRExtractorResolvesPinItURL(t *testing.T) {
	client := pinterestTestClient(t, pinterestRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.Method == http.MethodGet && request.URL.Host == "www.pinterest.com" && request.URL.Path == "/" {
			return pinterestTestResponse(request, http.StatusOK, make(http.Header), `<html></html>`), nil
		}
		if request.URL.Host == "api.pinterest.com" && strings.Contains(request.URL.Path, "/url_shortener/") {
			if request.Method != http.MethodHead {
				t.Fatalf("Pinterest short-link method = %q, want HEAD", request.Method)
			}
			return pinterestTestResponse(request, http.StatusFound, http.Header{"Location": []string{"https://www.pinterest.com/pin/" + pinterestTestPinID + "/sent/?source=share"}}, ""), nil
		}
		if request.URL.Host == "www.pinterest.com" && request.URL.Path == "/pin/"+pinterestTestPinID+"/" {
			if request.Method != http.MethodGet {
				t.Fatalf("resolved pin method = %q, want GET", request.Method)
			}
			return pinterestTestResponse(request, http.StatusOK, make(http.Header), pinterestTestPage()), nil
		}
		t.Fatalf("unexpected request during pin.it resolution: %s", request.URL)
		return nil, nil
	}))
	extractor := &pinterestExtractor{client: client}
	pin, err := extractor.extract(context.Background(), "https://pin.it/abc123")
	if err != nil {
		t.Fatalf("extract(pin.it) error: %v", err)
	}
	if pin.ID != pinterestTestPinID {
		t.Fatalf("resolved pin ID = %q, want %q", pin.ID, pinterestTestPinID)
	}
}

func TestPinterestSSRExtractorReadsRelayPayloadAndStoryPin(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Relay title"></head><body><script>
window.__PWS_RELAY_REGISTER_COMPLETED_REQUEST__("request-key", {"data":{"node":{"id":"UGluOjEyMzQ1Njc4OTAxMjM0NTY3ODk=" ,"__typename":"Pin","story_pin_data":{"pages":[{"blocks":[{"video":{"video_list":{"V_1080P":{"url":"https://v1.pinimg.com/videos/mc/1080p/story.mp4","height":1080,"duration":9000}}}}]}]}}}});
</script></body></html>`
	pin, err := extractPinterestPinHTML([]byte(page), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/", pinterestTestPinID)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if len(pin.Formats) != 1 || pin.Formats[0].Height != 1080 || pin.Duration == nil || *pin.Duration != 9 {
		t.Fatalf("story pin video was not extracted: %#v", pin)
	}
}

func TestPinterestSSRExtractorRejectsUntrustedVideoURL(t *testing.T) {
	page := `<script id="__PWS_DATA__" type="application/json">{"pin":{"id":"` + pinterestTestPinID + `","__typename":"Pin","videos":{"videoList":{"V_720P":{"url":"https://v1.pinimg.com.evil.example/videos/720p/video.mp4"}}}}}</script>`
	_, err := extractPinterestPinHTML([]byte(page), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/", pinterestTestPinID)
	if err == nil || !strings.Contains(err.Error(), "did not contain video metadata") {
		t.Fatalf("extractPinterestPinHTML() error = %v, want no-valid-video error", err)
	}
}

func TestPinterestSSRExtractorSupportsJSONLDAndOpenGraph(t *testing.T) {
	page := `<html><head>
<meta property="og:title" content="JSON-LD public pin">
<meta property="og:video" content="https://v1.pinimg.com/videos/mc/720p/og-video.mp4">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"VideoObject","name":"JSON-LD title","contentUrl":"https://v1.pinimg.com/videos/mc/720p/jsonld.mp4","thumbnailUrl":"https://i.pinimg.com/originals/aa/bb/cc/cover.jpg"}</script>
</head></html>`
	pin, err := extractPinterestPinHTML([]byte(page), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/", pinterestTestPinID)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if pin.Title != "JSON-LD title" || len(pin.Formats) != 2 || pin.Thumbnail == "" {
		t.Fatalf("JSON-LD/OpenGraph fallback failed: %#v", pin)
	}
}

func TestPinterestSSRExtractorFindsEscapedRawVideoURL(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Raw video pin"></head><body><script>const media = "https:\/\/v1.pinimg.com\/videos\/mc\/720p\/public-video.mp4";</script></body></html>`
	pin, err := extractPinterestPinHTML([]byte(page), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/", pinterestTestPinID)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if len(pin.Formats) != 1 || !strings.HasSuffix(pin.Formats[0].URL, "/public-video.mp4") {
		t.Fatalf("raw escaped video URL was not extracted: %#v", pin.Formats)
	}
}

func TestPinterestSSRExtractorAcceptsSingleUnidentifiedRelayPin(t *testing.T) {
	page := `<html><body><script>window.__PWS_RELAY_REGISTER_COMPLETED_REQUEST__("request-key", {"data":{"node":{"__typename":"Pin","videos":{"videoList":{"V_720P":{"url":"https://v1.pinimg.com/videos/mc/720p/story.mp4","height":720}}}}}});</script></body></html>`
	pin, err := extractPinterestPinHTML([]byte(page), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/", pinterestTestPinID)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if len(pin.Formats) != 1 || pin.Formats[0].Height != 720 {
		t.Fatalf("unidentified relay pin was not extracted: %#v", pin.Formats)
	}
}

func TestPinterestExtractorReportsBlockedPage(t *testing.T) {
	client := pinterestTestClient(t, pinterestRoundTripper(func(request *http.Request) (*http.Response, error) {
		return pinterestTestResponse(request, http.StatusForbidden, make(http.Header), `{"message":"Access denied"}`), nil
	}))
	extractor := &pinterestExtractor{client: client}
	_, err := extractor.extract(context.Background(), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/")
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !strings.Contains(err.Error(), "Access denied") {
		t.Fatalf("extract() error = %v, want explicit public-page 403", err)
	}
}

func TestPinterestJSONUsesExactPinID(t *testing.T) {
	payload, err := decodePinterestJSON(`{"id":` + pinterestTestPinID + `,"title":"x"}`)
	if err != nil {
		t.Fatalf("decodePinterestJSON() error: %v", err)
	}
	objects := findPinterestPinObjects(map[string]any{"pin": map[string]any{"id": json.Number(pinterestTestPinID), "__typename": "Pin", "videos": map[string]any{}}}, pinterestTestPinID)
	if len(objects) != 1 || normalizePinterestID(json.Number(pinterestTestPinID)) != pinterestTestPinID {
		t.Fatalf("pin ID matching failed: payload=%#v objects=%d", payload, len(objects))
	}
}

func TestPinterestURLShortLinkLocationIsValidated(t *testing.T) {
	client := pinterestTestClient(t, pinterestRoundTripper(func(request *http.Request) (*http.Response, error) {
		return pinterestTestResponse(request, http.StatusFound, http.Header{"Location": []string{"https://evil.example/pin/" + pinterestTestPinID + "/"}}, ""), nil
	}))
	extractor := &pinterestExtractor{client: client}
	_, err := extractor.resolvePinURL(context.Background(), "https://pin.it/abc123")
	if err == nil || strings.Contains(err.Error(), "evil.example") {
		t.Fatalf("resolvePinURL() error = %v, want rejected non-Pinterest redirect", err)
	}
}

func TestPinterestExtractDoesNotUseResourceAPI(t *testing.T) {
	client := pinterestTestClient(t, pinterestRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/resource/PinResource/get/" {
			t.Fatal("HTML/SSR extractor must not call PinResource")
		}
		return pinterestTestResponse(request, http.StatusOK, make(http.Header), pinterestTestPage()), nil
	}))
	extractor := &pinterestExtractor{client: client}
	if _, err := extractor.extract(context.Background(), "https://www.pinterest.com/pin/"+pinterestTestPinID+"/"); err != nil {
		t.Fatalf("extract() error: %v", err)
	}
}

func TestPinterestShortLinkQueryParsing(t *testing.T) {
	parsed, err := url.Parse("https://pin.it/abc123?source=share")
	if err != nil || parsed.Path != "/abc123" {
		t.Fatalf("unexpected short URL parse result: %#v (%v)", parsed, err)
	}
}

func TestPinterestSSRExtractorReadsVideoDataV2Ladder(t *testing.T) {
	payload := map[string]any{
		"data": map[string]any{
			"node": map[string]any{
				"__typename": "Pin",
				"id":         pinterestTestPinID,
				"videos": map[string]any{
					"videoDataV2": map[string]any{
						"videoList720P": map[string]any{
							"v720P": map[string]any{
								"url":      "https://v1.pinimg.com/videos/mc/720p/video-data-v2.mp4",
								"width":    json.Number("1280"),
								"height":   json.Number("720"),
								"duration": json.Number("12400"),
							},
						},
					},
				},
			},
		},
	}
	pin, err := extractPinterestPinHTML(
		mustJSONForPinterestTest(t, payload),
		"https://www.pinterest.com/pin/"+pinterestTestPinID+"/",
		pinterestTestPinID,
	)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if len(pin.Formats) != 1 || pin.Formats[0].Height != 720 {
		t.Fatalf("videoDataV2 rendition was not extracted: %#v", pin.Formats)
	}
	if pin.Duration == nil || *pin.Duration != 12.4 {
		t.Fatalf("videoDataV2 duration = %v, want 12.4 seconds", pin.Duration)
	}
}

func TestPinterestSSRExtractorUsesPinIDDictionaryKey(t *testing.T) {
	page := `<html><script id="__PWS_INITIAL_PROPS__" type="application/json">` +
		`{"initialReduxState":{"pins":{"` + pinterestTestPinID + `":{"__typename":"Pin","gridTitle":"Target pin","videos":{"videoDataV2":{"videoList720P":{"v720P":{"url":"https://v1.pinimg.com/videos/mc/720p/target.mp4","height":720}}}}},` +
		`"9999999999999999999":{"__typename":"Pin","id":"9999999999999999999","videos":{"videoList720P":{"v720P":{"url":"https://v1.pinimg.com/videos/mc/720p/other.mp4","height":720}}}}}}}</script></html>`
	pin, err := extractPinterestPinHTML(
		[]byte(page),
		"https://www.pinterest.com/pin/"+pinterestTestPinID+"/",
		pinterestTestPinID,
	)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if pin.Title != "Target pin" || len(pin.Formats) != 1 || !strings.HasSuffix(pin.Formats[0].URL, "/target.mp4") {
		t.Fatalf("pin dictionary key was not used to select target: title=%q formats=%#v", pin.Title, pin.Formats)
	}
}

func TestPinterestSSRExtractorRecognizesVideoDataV2PinWithoutOtherPinFields(t *testing.T) {
	page := `<html><script id="__PWS_INITIAL_PROPS__" type="application/json">` +
		`{"initialReduxState":{"pins":{"` + pinterestTestPinID + `":{"title":"Video pin","videoDataV2":{"videoList720P":{"v720P":{"url":"https://v1.pinimg.com/videos/mc/720p/video-only.mp4","height":720,"duration":9400}}}}}}}</script></html>`
	pin, err := extractPinterestPinHTML(
		[]byte(page),
		"https://www.pinterest.com/pin/"+pinterestTestPinID+"/",
		pinterestTestPinID,
	)
	if err != nil {
		t.Fatalf("extractPinterestPinHTML() error: %v", err)
	}
	if pin.Title != "Video pin" || len(pin.Formats) != 1 || pin.Formats[0].Height != 720 {
		t.Fatalf("video-only Pin object was not recognized: title=%q formats=%#v", pin.Title, pin.Formats)
	}
}

func mustJSONForPinterestTest(t *testing.T, payload any) []byte {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal Pinterest fixture: %v", err)
	}
	return []byte(`<script id="__PWS_DATA__" type="application/json">` + string(encoded) + `</script>`)
}
