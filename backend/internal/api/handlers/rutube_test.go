package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

const rutubePage = "https://rutube.ru/video/3eac3b4561676c17df9132a9a1e62e3e/"

func TestRutubeCachedFormats(t *testing.T) {
	f := rawFormatMetadata{FormatID: "m3u8-662-1", Protocol: "m3u8_native", Ext: "mp4", URL: "https://river-1.rutube.ru/a/index.m3u8?temporary=1", ACodec: "mp4a.40.2", VCodec: "avc1", FormatNote: "omit this"}
	for _, bad := range []string{"http://river-1.rutube.ru/a.m3u8", "https://user@river-1.rutube.ru/a.m3u8", "https://river-1.rutube.ru:8143/a.m3u8", "https://notrutube.ru/a.m3u8", "https://rtbcdn.ru.invalid/a.m3u8", "https://cdn.rtbcdn.ru/a.mp4"} {
		b := f
		b.URL = bad
		if rutubeInfo([]rawFormatMetadata{f, b}, 10) != nil {
			t.Fatalf("cached %q", bad)
		}
	}
	drm := f
	drm.DRM = json.RawMessage("true")
	if rutubeInfo([]rawFormatMetadata{drm}, 10) != nil {
		t.Fatal("cached protected rendition")
	}
	h := installFakeDownloader(t)
	h.directMedia.remember(rutubePage, []rawFormatMetadata{f}, 10)
	key := sha256.Sum256([]byte(rutubePage))
	value := h.directMedia.items[key]
	if value.video != "" || !json.Valid(value.rutube) || bytes.Contains(value.rutube, []byte("omit this")) {
		t.Fatal("wrong HLS cache entry")
	}
	bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "yt-dlp")
	script := `#!/bin/sh
for last; do :; done
if [ "$last" = "-" ]; then cat; else printf "%s" "$last"; fi
`
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	for attempt := range 3 {
		if attempt == 2 {
			value.expiry = time.Now().Add(-time.Minute)
			h.directMedia.items[key] = value
		}
		var out bytes.Buffer
		cmd := newDownloadCommand(h.proxyURL, "", false).BuildCommand(context.Background(), rutubePage)
		_, err := h.runPageStream(context.Background(), rutubePage, attempt%2, cmd, nil, "", &out)
		want := rutubePage
		if attempt == 0 {
			want = string(value.rutube)
		}
		if err != nil || out.String() != want {
			t.Fatalf("attempt %d, error %v", attempt, err)
		}
	}
}

func TestRutubeSelection(t *testing.T) {
	for _, id := range []string{"", "m3u8-662-1"} {
		for _, audio := range []bool{false, true} {
			if audio && id != "" {
				continue
			}
			for attempt := range 2 {
				cmd := newDownloadCommand("http://proxy:3128", id, audio)
				socialOptions(cmd, siteOf(rutubePage), id, audio, nil, attempt)
				args := strings.Join(cmd.BuildCommand(context.Background(), rutubePage).Args, " ")
				if !strings.Contains(args, id) || strings.Contains(args, "[url*='.rtbcdn.ru/']") != (id == "" && attempt == 1) || strings.Contains(args, "worst[protocol^=m3u8]") != audio {
					t.Fatal(args)
				}
			}
		}
	}
}

func TestRutubeDenied(t *testing.T) {
	h := installFakeDownloader(t)
	bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "yt-dlp")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho 'ERROR: [rutube] HTTP Error 403: Forbidden' >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rr)
	c.Request = httptest.NewRequest("POST", "/info?url="+url.QueryEscape(rutubePage), nil)
	h.GetInfoVideo(c)
	if rr.Code != 403 || !strings.Contains(rr.Body.String(), "rutube_access_denied") || c.GetString("event_reason") != "denied" {
		t.Fatal(rr.Code, rr.Body.String())
	}
}

func TestRutubeSectionTiming(t *testing.T) {
	for _, audio := range []bool{false, true} {
		for _, tc := range []struct {
			start, end   float64
			window, trim string
		}{
			{2, 10, "*00:00:00.000-00:00:10.000", "-ss 2.000 -t 8.000"},
			{72.5, 77.5, "*00:01:02.500-00:01:17.500", "-ss 10.000 -t 5.000"},
		} {
			section := &mediaSection{Start: tc.start, End: tc.end}
			cmd := newSectionStreamCommand("http://proxy:3128", "", audio, section)
			socialOptions(cmd, siteOf(rutubePage), "", audio, section, 0)
			args := strings.Join(directSectionCommand(cmd, context.Background(), rutubePage, section, audio).Args, " ")
			if strings.Count(args, "--download-sections") != 1 || !strings.Contains(args, tc.window) || !strings.Contains(args, tc.trim) {
				t.Fatal(args)
			}
		}
	}
}
