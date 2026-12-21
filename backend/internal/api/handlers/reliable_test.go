package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRetryBoundary(t *testing.T) {
	for _, tc := range []struct {
		name      string
		size      int
		wantCalls int
	}{
		{"empty", 0, 2}, {"container header", 256, 2}, {"already sent", startupBuffer + 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			calls := 0
			n, err := (&VideoHandler{}).retryStartup(context.Background(), &buf, func(ctx context.Context, w io.Writer, i int) (int64, error) {
				calls++
				if i == 0 {
					n, _ := w.Write(bytes.Repeat([]byte("X"), tc.size))
					return int64(n), io.ErrUnexpectedEOF
				}
				n, e := io.WriteString(w, "complete")
				return int64(n), e
			}, time.Second, 0)
			if calls != tc.wantCalls || int(n) != buf.Len() {
				t.Fatalf("calls=%d n=%d body=%d", calls, n, buf.Len())
			}
			if calls == 2 && (buf.String() != "complete" || err != nil) {
				t.Fatalf("retry mixed data: %v", err)
			}
			if calls == 1 && (err == nil || int(n) != tc.size) {
				t.Fatal("failure after commit was ignored")
			}
		})
	}
}

func TestStartupWatchdogAndCancel(t *testing.T) {
	// Use virtual time so CPU contention cannot fire the 20 ms watchdog
	// before the test has even entered its cancellation branch.
	synctest.Test(t, func(t *testing.T) {
		for _, stop := range []bool{false, true} {
			ctx, cancel := context.WithCancel(context.Background())
			calls := 0
			_, err := (&VideoHandler{}).retryStartup(ctx, io.Discard, func(child context.Context, _ io.Writer, _ int) (int64, error) {
				calls++
				if stop {
					cancel()
				}
				<-child.Done()
				return 0, child.Err()
			}, 20*time.Millisecond, 0)
			cancel()
			if stop && (calls != 1 || !errors.Is(err, context.Canceled)) {
				t.Fatalf("cancel calls=%d err=%v", calls, err)
			}
			if !stop && (calls != 2 || !errors.Is(err, errNoProgress)) {
				t.Fatalf("timeout calls=%d err=%v", calls, err)
			}
		}
	})
}

func TestEarlyStageExitStopsProducer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw := exec.CommandContext(ctx, "/usr/bin/yes")
	_, err := runStreamPipeline(ctx, raw, func(ctx context.Context, r io.Reader, _ []string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "/bin/false")
		cmd.Stdin = r
		return cmd
	}, "exit", io.Discard)
	if err == nil || ctx.Err() != nil {
		t.Fatalf("producer not stopped promptly: %v", err)
	}
}

func TestHTTP2DoesNotFinishPartialDownload(t *testing.T) {
	engine := gin.New()
	engine.GET("/", func(c *gin.Context) {
		c.Writer.WriteString("partial")
		c.Writer.Flush()
		abortResponse(c)
	})
	srv := httptest.NewUnstartedServer(engine)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	res, err := srv.Client().Get(srv.URL)
	if err != nil {
		if !strings.Contains(err.Error(), "stream error") {
			t.Fatal(err)
		}
		return
	}
	defer res.Body.Close()
	if res.ProtoMajor != 2 {
		t.Fatal("expected HTTP/2")
	}
	if _, err = io.ReadAll(res.Body); err == nil {
		t.Fatal("truncated stream looked complete")
	}
}

func TestPinPipeUsesProxyAndNoSeek(t *testing.T) {
	for _, s := range []*mediaSection{nil, {Start: 2, End: 7}} {
		cmd := newPinterestFragmentCommand(context.Background(), "http://egress-proxy:3128", "https://v1.pinimg.com/example.mp4", "https://www.pinterest.com/pin/1/", s, false, "pipe:1")
		args := strings.Join(cmd.Args, " ")
		if !strings.Contains(args, ",httpproxy,") || strings.Contains(args, "faststart") || !strings.Contains(args, "empty_moov") || strings.Contains(args, " -ss ") != (s != nil) {
			t.Fatal(args)
		}
	}
}

func TestTwitchAACRemux(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("requires ffprobe")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	raw := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=128x72:rate=15", "-f", "lavfi", "-i", "sine=frequency=600", "-t", "2", "-c:v", "libx264", "-threads", "1", "-c:a", "aac", "-f", "mpegts", "pipe:1")
	var buf bytes.Buffer
	n, err := runStreamPipeline(ctx, raw, newAACRemuxer, "remux", &buf)
	if err != nil || n == 0 {
		t.Fatalf("MPEG-TS to MP4: %v", err)
	}
	probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "stream=codec_name:format=format_name", "-of", "csv", "pipe:0")
	probe.Stdin = &buf
	out, err := probe.Output()
	if err != nil || !strings.Contains(string(out), "aac") || !strings.Contains(string(out), "h264") || !strings.Contains(string(out), "mp4") {
		t.Fatalf("ffprobe: %s %v", out, err)
	}
}
