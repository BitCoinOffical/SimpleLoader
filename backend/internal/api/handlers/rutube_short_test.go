package handlers

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type shortLinkTransport func(*http.Request) (*http.Response, error)

func (f shortLinkTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const shortShare = "https://r2be.ru/AbC123x"

func stubShortener(t *testing.T, status int, location string) (*VideoHandler, *int) {
	t.Helper()
	h := NewVideoHandler(nil, "http://proxy:3128")
	calls := 0
	h.shares.client.Transport = shortLinkTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.String() != shortShare {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{"Location": []string{location}}, Request: r}, nil
	})
	return h, &calls
}

func TestShortRutubeResolution(t *testing.T) {
	for _, test := range []struct {
		status int
		target string
		want   int
	}{
		{303, rutubePage + "?r=wd", 200},
		{302, strings.Replace(rutubePage, "/video/", "/shorts/", 1), 200},
		{301, strings.Replace(rutubePage, "/video/", "/play/embed/", 1), 200},
		{303, "https://www.youtube.com/watch?v=12", 400},
		{303, "https://rutube.ru/channel/2/", 400},
		{303, "https://rutube.ru.invalid/video/1234", 400},
		{303, "https://r2be.ru/AbC123x", 400},
		{303, "http://rutube.ru/video/1234", 400},
		{303, "/relative", 400},
		{403, "", 403}, {404, "", 404}, {410, "", 404}, {429, "", 429}, {503, "", 502},
	} {
		h, calls := stubShortener(t, test.status, test.target)
		for range 2 {
			page, status := h.shares.resolve(context.Background(), shortShare)
			if status != test.want || (status == 200 && page != rutubePage) || (status != 200 && page != "") {
				t.Fatalf("%v => %d %q", test, status, page)
			}
		}
		if (test.want == 200 && *calls != 1) || (test.want != 200 && *calls != 2) {
			t.Fatalf("%v: %d requests", test, *calls)
		}
	}
}

func TestShortRutubeMediaAndZIP(t *testing.T) {
	h, calls := stubShortener(t, 303, rutubePage+"?r=wd")
	var delivered int
	h.liveSection = func(_ context.Context, page, format string, audio bool, s *mediaSection, w io.Writer) (int64, error) {
		if page != rutubePage || s.Start != 2 || s.End != 10 {
			t.Fatalf("wrong page %q or cut %+v", page, s)
		}
		delivered++
		n, err := io.WriteString(w, "test data")
		return int64(n), err
	}
	h.sectionStreamer = func(ctx context.Context, page, format string, audio bool, s *mediaSection, _ bool, w io.Writer) (int64, error) {
		return h.liveSection(ctx, page, format, audio, s, w)
	}
	r := gin.New()
	r.GET("/download", h.DownloadFile)
	r.GET("/preview", h.PreviewFragment)
	r.GET("/download-all", h.DownloadAll)
	share := shortShare + "?r=wd"
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"items":[{"url":"` + share + `","mode":"video","start":2,"end":10}]}`))
	query := "?start=2&end=10&delivery=stream&url=" + url.QueryEscape(share)
	for _, path := range []string{"/download" + query, "/download" + query + "&mode=audio", "/preview" + query, "/preview" + query + "&mode=audio", "/download-all?delivery=stream&items=" + payload} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
	if *calls != 1 || delivered != 5 {
		t.Fatalf("requests %d, media calls %d", *calls, delivered)
	}
}

func TestSharePlatformsCacheOnlyValidatedRecording(t *testing.T) {
	for _, tc := range []struct{ source, location, want string }{
		{"https://vk.cc/AbC123", "https://vkontakte.ru/away.php?to=https%3A%2F%2Fvk.ru%2Fclip-128776180_456257020", "https://vk.ru/clip-128776180_456257020"},
		{"https://www.instagram.com/share/reel/BAj5VoTnrS", "/reel/DHLYHCryI9u/?test=1", "https://www.instagram.com/reel/DHLYHCryI9u/"},
	} {
		h := NewVideoHandler(nil, "http://proxy:3128")
		calls := 0
		h.shares.client.Transport = shortLinkTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.String() != tc.source {
				t.Fatalf("unexpected request %s", r.URL)
			}
			return &http.Response{StatusCode: 302, Body: http.NoBody, Header: http.Header{"Location": []string{tc.location}}, Request: r}, nil
		})
		for i := 0; i < 2; i++ {
			got, status := h.shares.resolve(context.Background(), tc.source)
			if status != 200 || got != tc.want || calls != 1 {
				t.Fatalf("got %q status %d requests %d", got, status, calls)
			}
		}
	}
}
