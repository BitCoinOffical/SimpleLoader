package handlers

import (
	"bytes"
	"context"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type wdTransport func(*http.Request) (*http.Response, error)

func (f wdTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestWDSelection(t *testing.T) {
	t.Setenv("SL_WEBDOWNLOADER", "1")
	const key = "jNQXAC9IVRw"
	const source = "https://youtu.be/jNQXAC9IVRw?si=secret"
	for _, s := range []string{"https://youtu.be.evil.org/" + key, "https://www.youtube.com/playlist?list=" + key, "https://www.youtube.com/watch?v=" + key + "&v=" + key} {
		if wdKey(s) != "" {
			t.Fatal(s)
		}
	}
	h := installFakeDownloader(t)
	bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "yt-dlp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho SL_YOUTUBE_FAILURE >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	h.shares.client = &http.Client{Transport: wdTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Host != "save.brianrianrehan.com" || strings.Contains(string(raw), "secret") || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected disclosure")
		}
		data := `{"success":true,"data":{"id":"jNQXAC9IVRw","title":"Me","durationSeconds":19,"formats":[{"hasVideo":true,"height":360}]}}`
		if strings.HasSuffix(r.URL.Path, "download") {
			if !bytes.Contains(raw, []byte("360p")) {
				t.Fatal(string(raw))
			}
			data = `{"error":"unavailable"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	for i := 0; i < 2; i++ {
		rr := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rr)
		c.Request = httptest.NewRequest("POST", "/api/v1/video/info?url="+url.QueryEscape(source), nil)
		h.GetInfoVideo(c)
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), "wd360") {
			t.Fatal(rr.Code, rr.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	var out bytes.Buffer
	n, err := h.streamFull(context.Background(), source, "wd360", false, "", true, &out)
	if err == nil || n != 0 || out.Len() != 0 || calls != 2 {
		t.Fatal(n, err, calls)
	}
	t.Setenv("SL_WEBDOWNLOADER", "0")
	if wdKey(source) != "" {
		t.Fatal("not disabled")
	}
}
