package handlers

import (
	"context"
	"strings"
	"testing"
)

func TestSessionScope(t *testing.T) {
	for _, tc := range []struct {
		on, source string
		want       bool
	}{
		{"1", "https://youtu.be/jNQXAC9IVRw", true},
		{"1", "https://www.youtube.com/shorts/jNQXAC9IVRw", true},
		{"", "https://www.youtube.com/watch?v=jNQXAC9IVRw", false},
		{"1", "https://www.tiktok.com/@test/video/1234", false},
		{"1", "https://youtube.com.invalid/watch?v=jNQXAC9IVRw", false},
	} {
		t.Setenv("SL_YOUTUBE_SESSION", tc.on)
		cmd := newDownloader("http://proxy:3128").DumpJSON().BuildCommand(context.Background(), tc.source)
		cmd.Path = "/usr/local/bin/yt-dlp"
		prepareDownloaderProcess(cmd)
		if strings.Contains(strings.Join(cmd.Args, " "), "youtube_session.py") != tc.want {
			t.Fatal(cmd.Args)
		}
	}
}
