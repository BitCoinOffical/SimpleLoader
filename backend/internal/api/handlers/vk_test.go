package handlers

import (
	"context"
	"encoding/base64"
	"io"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const vkFeed = "https://www.vk.ru/clips?z=clip-74006511_456247211%2Ffeed"
const vkClip = "https://vk.ru/clip-74006511_456247211"

func TestVKMetadataErrors(t *testing.T) {
	for _, tc := range []struct {
		msg           string
		status, calls int
	}{
		{"HTTP Error 403: Forbidden", 502, 1},
		{"Read timed out", 200, 2},
		{"HTTP Error 503: Service Unavailable", 200, 2},
	} {
		t.Run(tc.msg, func(t *testing.T) {
			h := installFakeDownloader(t)
			bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "yt-dlp")
			script := `#!/bin/sh
for last; do :; done
echo "$last" >>"$0.calls"
if [ ! -e "$0.once" ]; then
 touch "$0.once"
 echo 'ERROR: [vk] ` + tc.msg + `' >&2
 exit 1
fi
echo '{"title":"VK","duration":15}'
`
			if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			rr := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rr)
			c.Request = httptest.NewRequest("POST", "/info?url="+url.QueryEscape(vkFeed), nil)
			h.GetInfoVideo(c)
			calls, err := os.ReadFile(bin + ".calls")
			if err != nil || string(calls) != strings.Repeat(vkClip+"\n", tc.calls) || rr.Code != tc.status {
				t.Fatalf("calls=%q err=%v status=%d body=%s", calls, err, rr.Code, rr.Body.String())
			}
			if tc.status == 502 && !strings.Contains(rr.Body.String(), "vk_access_denied") {
				t.Fatal(rr.Body.String())
			}
		})
	}
}

func TestVKClipDelivery(t *testing.T) {
	h := &VideoHandler{}
	n := 0
	h.liveSection = func(_ context.Context, source, format string, audio bool, s *mediaSection, w io.Writer) (int64, error) {
		if source != vkClip || s.Start != 2 || s.End != 10 {
			t.Fatalf("unexpected section %q %+v", source, s)
		}
		n++
		count, err := io.WriteString(w, "test-data")
		return int64(count), err
	}
	h.sectionStreamer = func(ctx context.Context, source, format string, audio bool, s *mediaSection, preview bool, w io.Writer) (int64, error) {
		return h.liveSection(ctx, source, format, audio, s, w)
	}
	r := gin.New()
	r.GET("/download", h.DownloadFile)
	r.GET("/preview", h.PreviewFragment)
	r.GET("/download-all", h.DownloadAll)
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"items":[{"url":"` + vkFeed + `","mode":"video","start":2,"end":10}]}`))
	query := "?start=2&end=10&delivery=stream&url=" + url.QueryEscape(vkFeed)
	for _, path := range []string{"/download" + query, "/download" + query + "&mode=audio", "/preview" + query, "/download-all?delivery=stream&items=" + payload} {
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != 200 || rr.Body.Len() == 0 {
			t.Fatalf("%s: %d %q", path, rr.Code, rr.Body.String())
		}
	}
	if n != 4 {
		t.Fatalf("got %d calls", n)
	}
}

func TestVKRetrySelector(t *testing.T) {
	for _, id := range []string{"", "url480"} {
		for attempt := range 2 {
			cmd := newDownloadCommand("http://proxy:3128", id, false)
			vkOptions(cmd, id, false, attempt)
			args := strings.Join(cmd.BuildCommand(context.Background(), vkClip).Args, " ")
			if strings.Contains(args, "best[protocol^=m3u8]") != (attempt == 1 && id == "") || !strings.Contains(args, id) {
				t.Fatal(args)
			}
		}
	}
}
