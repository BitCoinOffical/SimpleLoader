package handlers

import (
	"context"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestTikTokShortLinks(t *testing.T) {
	const page = "https://www.tiktok.com/@.creator/video/1234567890"
	const short = "https://vt.tiktok.com/AbC123/"
	now := time.Now()
	var links tikTokLinks
	for _, invalid := range []string{
		"https://www.youtube.com/@.creator/video/1234567890",
		"https://www.tiktok.com.invalid/@.creator/video/1234567890",
		page + "1", page + "/other", "https://www.tiktok.com/t/1234567890",
	} {
		links.remember(short, invalid, "1234567890", now)
		if links.resolve(short, now) != short {
			t.Fatalf("accepted %q", invalid)
		}
	}
	links.remember(short+"?share=abc", page+"?tracking=xyz", "1234567890", now)
	if got := links.resolve(strings.TrimSuffix(short, "/"), now); got != page {
		t.Fatalf("page %q", got)
	}
	for _, other := range []string{"https://vm.tiktok.com/AbC123/", "https://www.tiktok.com/t/AbC123/", "https://vt.tiktok.com/abc123/", "https://youtu.be/AbC123"} {
		if links.resolve(other, now) != other {
			t.Fatalf("unrelated link changed %q", other)
		}
	}
	if links.resolve(short, now.Add(10*time.Minute)) != short {
		t.Fatal("expired page reused")
	}
	for i := range 160 {
		links.remember(fmt.Sprintf("https://vm.tiktok.com/Code%d/", i), page, "1234567890", now.Add(time.Duration(i)*time.Second))
	}
	if len(links.entries) != 128 {
		t.Fatal("unexpected cache size")
	}
}

func TestTikTokStreamingOptions(t *testing.T) {
	const page = "https://www.tiktok.com/@example/video/1234567890"
	for _, tc := range []struct {
		audio      bool
		start, end float64
		want       string
		encode     bool
	}{
		{true, 2, 12, "-f mp3", true},
		{false, 2, 12, "-threads:v 1", true},
		{false, 0, 12, "-f mp4", false},
		{false, 2, 90, "-f mp4", false},
	} {
		section := &mediaSection{Start: tc.start, End: tc.end}
		cmd := newSectionStreamCommand("http://proxy:3128", "", tc.audio, section)
		tikTokOptions(cmd, "", tc.audio, 0)
		raw := directSectionCommand(cmd, context.Background(), page, section, tc.audio)
		args := strings.Join(raw.Args, " ")
		if !strings.Contains(args, tc.want) || !strings.Contains(args, "!is_live&duration>=") || !strings.Contains(args, "-rw_timeout 25000000") || hasArgument(raw.Args, "--force-keyframes-at-cuts") != tc.encode {
			t.Fatal(args)
		}
		if tc.audio && !strings.Contains(args, "best/bestaudio") {
			t.Fatal(args)
		}
	}
	for _, id := range []string{"", "h264_540p_123456-1"} {
		cmd := newDownloadCommand("http://proxy:3128", id, false)
		tikTokOptions(cmd, id, false, 1)
		args := strings.Join(cmd.BuildCommand(context.Background(), page).Args, " ")
		if (id == "") != strings.Contains(args, "best[format_id$=-0]") || !strings.Contains(args, id) {
			t.Fatal(args)
		}
	}
	if !isTikTok(page) || isTikTok("https://www.youtube.com/watch?v=tiktok.com") || isTikTok("https://tiktok.com.invalid/") {
		t.Fatal("unexpected TikTok detection")
	}
	if !metadataNetworkFailure("Read timed out. (read timeout=25.0)") || metadataNetworkFailure("HTTP Error 403: Forbidden") {
		t.Fatal("wrong retry decision")
	}
}

func TestTikTokMetadataNetworkRetry(t *testing.T) {
	const src = "https://vt.tiktok.com/AbC123/"
	const page = "https://www.tiktok.com/@creator/video/1234567890"
	h := installFakeDownloader(t)
	bin := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "yt-dlp")
	script := `#!/bin/sh
echo call >> "$0.calls"
if [ ! -e "$0.once" ]; then
  touch "$0.once"
  echo 'ERROR: Read timed out. (read timeout=25.0)' >&2
  exit 1
fi
echo '{"title":"post","id":"1234567890","duration":17,"webpage_url":"` + page + `?share=abc"}'
`
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rr)
	c.Request = httptest.NewRequest("POST", "/api/v1/video/info?url="+url.QueryEscape(src), nil)
	h.GetInfoVideo(c)
	calls, err := os.ReadFile(bin + ".calls")
	if err != nil || string(calls) != "call\ncall\n" || rr.Code != 200 || h.tikTok.resolve(src, time.Now()) != page {
		t.Fatalf("calls=%q err=%v status=%d body=%s", calls, err, rr.Code, rr.Body.String())
	}
}

func TestTikTokStreamFallback(t *testing.T) {
	for _, test := range []struct {
		flag, url string
		want      bool
	}{
		{"1", "https://vt.tiktok.com/ZSGTjtBeg/", true},
		{"1", "https://www.tiktok.com/@x/video/7536151447012986120", true},
		{"0", "https://vt.tiktok.com/ZSGTjtBeg/", false},
		{"1", "https://youtu.be/jNQXAC9IVRw", false},
	} {
		t.Setenv("SL_TIKWM", test.flag)
		cmd := newDownloader("http://proxy:3128").BuildCommand(context.Background(), test.url)
		cmd.Path = "/usr/local/bin/yt-dlp"
		tikTokStreamCommand(cmd)
		if (cmd.Path == "/usr/local/bin/python") != test.want {
			t.Fatal(test)
		}
	}
}
