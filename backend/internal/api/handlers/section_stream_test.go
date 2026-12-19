package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

const sectionTestURL = "/api/v1/video/download?url=https%3A%2F%2Fwww.twitch.tv%2Fvideos%2F1"

// sectionRoutingHandler records which delivery path a request took.
func sectionRoutingHandler(t *testing.T, used *string) *VideoHandler {
	t.Helper()
	handler := &VideoHandler{logger: zap.NewNop()}
	handler.streamer = func(context.Context, string, string, bool, io.Writer) (int64, error) {
		t.Fatal("the full-download streamer must not serve a fragment")
		return 0, nil
	}
	handler.sectionStreamer = func(_ context.Context, _, _ string, _ bool, _ *mediaSection, _ bool, dst io.Writer) (int64, error) {
		*used = "prepared"
		n, err := io.WriteString(dst, "prepared-bytes")
		return int64(n), err
	}
	handler.liveSection = func(_ context.Context, _, _ string, _ bool, _ *mediaSection, dst io.Writer) (int64, error) {
		*used = "stream"
		n, err := io.WriteString(dst, "stream-bytes")
		return int64(n), err
	}
	return handler
}

func TestDownloadFileChoosesFragmentDeliveryByLength(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "short video fragment is assembled", query: "&start=0&end=30", want: "prepared"},
		{name: "ten minute video fragment is assembled", query: "&start=60&end=660", want: "prepared"},
		{name: "long video fragment is streamed", query: "&start=0&end=1801", want: "stream"},
		{name: "three hour video fragment is streamed", query: "&start=0&end=10800", want: "stream"},
		{name: "thirty minute audio fragment is assembled", query: "&mode=audio&start=0&end=1800", want: "prepared"},
		{name: "two hour audio fragment is streamed", query: "&mode=audio&start=0&end=7200", want: "stream"},
		{name: "client may request a stream for a short fragment", query: "&start=0&end=30&delivery=stream", want: "stream"},
		{name: "explicit file delivery of a short fragment", query: "&start=0&end=30&delivery=file", want: "prepared"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			used := ""
			engine := gin.New()
			engine.GET("/api/v1/video/download", sectionRoutingHandler(t, &used).DownloadFile)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, sectionTestURL+test.query, nil))
			if response.Code != http.StatusOK || used != test.want {
				t.Fatalf("status=%d path=%q, want 200 via %q; body=%q", response.Code, used, test.want, response.Body.String())
			}
		})
	}
}

func TestDownloadFileStreamedVideoFragmentIsDeclaredAsMP4(t *testing.T) {
	gin.SetMode(gin.TestMode)
	used := ""
	engine := gin.New()
	engine.GET("/api/v1/video/download", sectionRoutingHandler(t, &used).DownloadFile)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, sectionTestURL+"&start=0&end=7200&ext=webm", nil))
	if got := response.Header().Get("Content-Type"); got != "video/mp4" {
		t.Fatalf("Content-Type = %q, want video/mp4", got)
	}
	if got := response.Header().Get("Content-Disposition"); !strings.Contains(got, "simpleloader-fragment.mp4") {
		t.Fatalf("Content-Disposition = %q, want an .mp4 fragment name", got)
	}
	if response.Header().Get("Content-Length") != "" {
		t.Fatal("a streamed fragment must not declare a length it cannot know")
	}
}

func TestDownloadFileRejectsUnknownDelivery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	used := ""
	engine := gin.New()
	engine.GET("/api/v1/video/download", sectionRoutingHandler(t, &used).DownloadFile)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, sectionTestURL+"&start=0&end=30&delivery=disk", nil))
	if response.Code != http.StatusBadRequest || used != "" {
		t.Fatalf("status=%d path=%q, want 400 without any download", response.Code, used)
	}
}

func TestDownloadFileTellsClientToStreamOversizedFragment(t *testing.T) {
	gin.SetMode(gin.TestMode)
	used := ""
	handler := sectionRoutingHandler(t, &used)
	handler.sectionStreamer = func(context.Context, string, string, bool, *mediaSection, bool, io.Writer) (int64, error) {
		return 0, errSectionSizeLimit
	}
	engine := gin.New()
	engine.GET("/api/v1/video/download", handler.DownloadFile)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, sectionTestURL+"&start=0&end=300", nil))
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", response.Code)
	}
	var payload map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload["code"] != "fragment_needs_stream" {
		t.Fatalf("body = %q, want code fragment_needs_stream", response.Body.String())
	}
}

// A stream that breaks after the first bytes must not look like a complete
// file: the connection is dropped, so the client sees a transfer error.
func TestDownloadFileDropsConnectionWhenStreamBreaksMidway(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{"", "&start=0&end=7200"} {
		handler := &VideoHandler{logger: zap.NewNop()}
		handler.streamer = func(_ context.Context, _, _ string, _ bool, dst io.Writer) (int64, error) {
			n, _ := dst.Write(bytes.Repeat([]byte("x"), 70_000))
			return int64(n), errors.New("downloader failed; yt-dlp exit: exit status 1")
		}
		handler.liveSection = func(ctx context.Context, url, format string, audio bool, _ *mediaSection, dst io.Writer) (int64, error) {
			return handler.streamer(ctx, url, format, audio, dst)
		}
		engine := gin.New()
		engine.GET("/api/v1/video/download", handler.DownloadFile)
		server := httptest.NewServer(engine)

		response, err := http.Get(server.URL + sectionTestURL + query)
		if err != nil {
			server.Close()
			t.Fatalf("request failed before the response started: %v", err)
		}
		body, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		server.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200 (the stream had started)", response.StatusCode)
		}
		if readErr == nil {
			t.Fatalf("query %q: client read %d bytes without an error; a truncated file would look complete", query, len(body))
		}
	}
}

func TestSectionStreamCommandWritesFragmentToStdout(t *testing.T) {
	section, _ := validateMediaSection(3600, 3*3600)
	command := withSectionFFmpegArguments(newSectionStreamCommand("http://egress-proxy:3128", "720p60", false, section).BuildCommand(context.Background(), "https://www.twitch.tv/videos/1"))
	args := command.Args
	if !hasArgumentPair(args, "--output", "-") && !hasArgumentPair(args, "-o", "-") {
		t.Fatalf("fragment is not written to stdout: %v", args)
	}
	if !hasArgumentPair(args, "--download-sections", "*01:00:00.000-03:00:00.000") {
		t.Fatalf("section argument missing: %v", args)
	}
	if !hasArgumentPair(args, "--format", videoFormatSelector("720p60")) && !hasArgumentPair(args, "-f", videoFormatSelector("720p60")) {
		t.Fatalf("selected quality missing: %v", args)
	}
	if !hasArgumentPair(args, "--downloader-args", "ffmpeg:-loglevel warning") || !hasArgumentPair(args, "--downloader-args", "ffmpeg_i:-rw_timeout 20000000") {
		t.Fatalf("FFmpeg diagnostics and I/O timeout are not configured: %v", args)
	}
	if args[len(args)-2] != "--" || args[len(args)-1] != "https://www.twitch.tv/videos/1" {
		t.Fatalf("source URL must stay last, after the option terminator: %v", args)
	}
	for index, argument := range args {
		if argument == "--" && index != len(args)-2 {
			t.Fatalf("option terminator moved: %v", args)
		}
	}

	audio := newSectionStreamCommand("http://egress-proxy:3128", "", true, section).BuildCommand(context.Background(), "https://www.twitch.tv/videos/1")
	if !hasArgumentPair(audio.Args, "--format", sectionStreamAudioSelector) && !hasArgumentPair(audio.Args, "-f", sectionStreamAudioSelector) {
		t.Fatalf("pipe-safe audio selector missing: %v", audio.Args)
	}
}

func TestPreparedSectionCommandAlsoReportsFFmpegErrors(t *testing.T) {
	section, _ := validateMediaSection(0, 1800)
	command := withSectionFFmpegArguments(newSectionDownloadCommand("http://egress-proxy:3128", "", true, section, false, "/tmp/x/fragment.%(ext)s", "").BuildCommand(context.Background(), "https://www.twitch.tv/videos/1"))
	if !hasArgumentPair(command.Args, "--downloader-args", "ffmpeg:-loglevel warning") {
		t.Fatalf("FFmpeg log level override missing: %v", command.Args)
	}
}

func TestFragmentRemuxerProducesPipeableMP4WithoutReencoding(t *testing.T) {
	command := newFragmentRemuxer(context.Background(), strings.NewReader(""), []string{"PATH=/usr/bin"})
	joined := strings.Join(command.Args, " ")
	for _, expected := range []string{"-i pipe:0", "-codec copy", "frag_keyframe", "empty_moov", "-f mp4 pipe:1"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("remuxer arguments do not contain %q: %s", expected, joined)
		}
	}
	if strings.Contains(joined, "faststart") {
		t.Fatalf("faststart needs a seekable output and cannot be used with a pipe: %s", joined)
	}
}

// upperCaseStage stands in for FFmpeg: it transforms stdin to stdout.
func upperCaseStage(ctx context.Context, input io.Reader, environment []string) *exec.Cmd {
	command := exec.CommandContext(ctx, "/bin/sh", "-c", "tr a-z A-Z")
	command.Stdin = input
	command.Env = environment
	return command
}

func TestStreamPipelineRelaysDownloaderThroughStage(t *testing.T) {
	installFakeDownloader(t)
	raw := newSectionStreamCommand("http://127.0.0.1:9", "", false, &mediaSection{Start: 0, End: 7200}).BuildCommand(context.Background(), "https://www.twitch.tv/videos/1")
	raw.Env = append(raw.Env, "PATH=/usr/bin:/bin")
	var output bytes.Buffer
	written, err := runStreamPipeline(context.Background(), withSectionFFmpegArguments(raw), upperCaseStage, "test stage", &output)
	if err != nil {
		t.Fatalf("pipeline failed: %v", err)
	}
	if !strings.HasSuffix(output.String(), "FRAGMENT-PAYLOAD") || written != int64(output.Len()) {
		t.Fatalf("unexpected pipeline output: written=%d output=%q", written, output.String())
	}
}

func TestStreamPipelineBlamesDownloaderNotTheStage(t *testing.T) {
	installFakeDownloader(t)
	raw := newSectionStreamCommand("http://127.0.0.1:9", "", false, &mediaSection{Start: 0, End: 7200}).BuildCommand(context.Background(), "https://www.twitch.tv/videos/fail")
	raw.Env = append(raw.Env, "PATH=/usr/bin:/bin")
	var output bytes.Buffer
	_, err := runStreamPipeline(context.Background(), raw, upperCaseStage, "test stage", &output)
	if err == nil || !strings.Contains(err.Error(), "downloader failed") || !strings.Contains(err.Error(), "HTTP Error 403") {
		t.Fatalf("error = %v, want the downloader failure with its stderr", err)
	}
}

func TestTailBufferKeepsTheEndOfProcessOutput(t *testing.T) {
	buffer := &tailBuffer{limit: 32}
	for i := 0; i < 100; i++ {
		_, _ = buffer.Write([]byte("warning: non-monotonous DTS\n"))
	}
	_, _ = buffer.Write([]byte("ERROR: No space left on device"))
	if got := buffer.String(); len(got) != 32 || !strings.HasSuffix(got, "No space left on device") {
		t.Fatalf("tail = %q", got)
	}

	detail := processFailureDetail("yt-dlp", errors.New("exit status 1"), bytes.NewBufferString(strings.Repeat("w", 5000)+" https://cdn.example/a.ts?sig=secret ERROR: ffmpeg exited with code 1"))
	if !strings.HasSuffix(detail, "ERROR: ffmpeg exited with code 1") || strings.Contains(detail, "secret") || len(detail) > 2300 {
		t.Fatalf("detail does not end with the sanitized final error: len=%d %q", len(detail), detail[len(detail)-80:])
	}
}

func TestBatchSectionFallsBackToStreamWhenScratchIsTooSmall(t *testing.T) {
	calls := []string{}
	handler := &VideoHandler{}
	handler.sectionStreamer = func(context.Context, string, string, bool, *mediaSection, bool, io.Writer) (int64, error) {
		calls = append(calls, "prepared")
		return 0, errSectionSizeLimit
	}
	handler.liveSection = func(_ context.Context, _, _ string, _ bool, _ *mediaSection, dst io.Writer) (int64, error) {
		calls = append(calls, "stream")
		n, err := io.WriteString(dst, "data")
		return int64(n), err
	}
	var output bytes.Buffer
	written, err := handler.batchSection(context.Background(), normalizedBatchItem{Section: &mediaSection{Start: 0, End: 300}}, &output)
	if err != nil || written != 4 || strings.Join(calls, ",") != "prepared,stream" {
		t.Fatalf("written=%d err=%v calls=%v", written, err, calls)
	}

	calls = nil
	output.Reset()
	if _, err := handler.batchSection(context.Background(), normalizedBatchItem{Section: &mediaSection{Start: 0, End: 7200}}, &output); err != nil || strings.Join(calls, ",") != "stream" {
		t.Fatalf("long fragment: err=%v calls=%v", err, calls)
	}
}
