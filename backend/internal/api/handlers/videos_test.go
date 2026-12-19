package handlers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BitCoinOffical/SimpleLoader/internal/domain/models"
	"github.com/gin-gonic/gin"
	"github.com/lrstanley/go-ytdlp"
	"go.uber.org/zap"
)

func TestFormatIDValidation(t *testing.T) {
	tests := []struct {
		value string
		valid bool
	}{
		{value: "18", valid: true},
		{value: "137", valid: true},
		{value: "audio_only", valid: true},
		{value: "dash-720", valid: true},
		{value: "", valid: false},
		{value: "best", valid: true},
		{value: "bestvideo+bestaudio", valid: false},
		{value: "18/best", valid: false},
		{value: "18,22", valid: false},
		{value: "--exec", valid: false},
		{value: "$(touch /tmp/pwned)", valid: false},
		{value: "18\n--exec", valid: false},
		{value: strings.Repeat("a", 65), valid: false},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			if got := formatIDPattern.MatchString(tt.value); got != tt.valid {
				t.Fatalf("format ID validity = %v, want %v", got, tt.valid)
			}
		})
	}
}

func TestParseDownloadMode(t *testing.T) {
	tests := []struct {
		value     string
		wantAudio bool
		wantOK    bool
	}{
		{value: "", wantAudio: false, wantOK: true},
		{value: "video", wantAudio: false, wantOK: true},
		{value: "audio", wantAudio: true, wantOK: true},
		{value: "mp3", wantAudio: false, wantOK: false},
		{value: "AUDIO", wantAudio: false, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			gotAudio, gotOK := parseDownloadMode(tt.value)
			if gotAudio != tt.wantAudio || gotOK != tt.wantOK {
				t.Fatalf("parseDownloadMode(%q) = (%v, %v), want (%v, %v)", tt.value, gotAudio, gotOK, tt.wantAudio, tt.wantOK)
			}
		})
	}
}

func TestNewAudioDownloadCommandStreamsAudioOnlySource(t *testing.T) {
	const proxyURL = "http://egress-proxy:3128"
	const sourceURL = "https://www.youtube.com/watch?v=example"
	command := newDownloadCommand(proxyURL, "", true).BuildCommand(context.Background(), sourceURL)
	joined := strings.Join(command.Args, " ")
	_ = joined
	// Sources without an audio-only variant (TikTok, Instagram, Pinterest)
	// must fall back to the combined stream instead of failing.
	if !hasArgumentValue(command.Args, "--format", "bestaudio/best") && !hasArgumentValue(command.Args, "-f", "bestaudio/best") {
		t.Fatalf("audio format selector with combined-stream fallback is missing: %v", command.Args)
	}
	if !hasArgumentPair(command.Args, "--output", "-") && !hasArgumentPair(command.Args, "-o", "-") {
		t.Fatalf("audio output is not streamed to stdout: %v", command.Args)
	}
	if len(command.Args) < 2 || command.Args[len(command.Args)-2] != "--" || command.Args[len(command.Args)-1] != sourceURL {
		t.Fatalf("source URL is not passed after the option terminator: %v", command.Args)
	}
}

func TestNewAudioTranscoderUsesMP3PipeWithoutFiles(t *testing.T) {
	command := newAudioTranscoder(context.Background(), strings.NewReader("audio"), []string{"PATH=/usr/bin"})
	joined := strings.Join(command.Args, " ")
	for _, expected := range []string{"-i pipe:0", "-map 0:a:0", "-vn", "-codec:a libmp3lame", "-q:a 2", "-f mp3", "pipe:1"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("audio transcoder arguments do not contain %q: %s", expected, joined)
		}
	}
	if !strings.Contains(strings.Join(command.Env, "\n"), "PATH=/usr/bin") {
		t.Fatalf("audio transcoder did not receive its controlled environment: %v", command.Env)
	}
}

func TestCappedBuffer(t *testing.T) {
	buffer := &cappedBuffer{limit: 8}
	first := []byte("123456")
	second := []byte("7890")

	if n, err := buffer.Write(first); err != nil || n != len(first) {
		t.Fatalf("first Write() = (%d, %v)", n, err)
	}
	if n, err := buffer.Write(second); err != nil || n != len(second) {
		t.Fatalf("second Write() = (%d, %v)", n, err)
	}
	if got := buffer.String(); got != "12345678" {
		t.Fatalf("buffer content = %q, want %q", got, "12345678")
	}
	if got := buffer.Len(); got != 8 {
		t.Fatalf("buffer length = %d, want 8", got)
	}
}

func TestMaxBytesWriter(t *testing.T) {
	var output bytes.Buffer
	writer := &maxBytesWriter{writer: &output, limit: 5}

	n, err := writer.Write([]byte("1234567"))
	if err != io.ErrShortWrite {
		t.Fatalf("first Write() error = %v, want %v", err, io.ErrShortWrite)
	}
	if n != 5 || !writer.exceeded || output.String() != "12345" {
		t.Fatalf("written=%d exceeded=%v output=%q", n, writer.exceeded, output.String())
	}

	n, err = writer.Write([]byte("x"))
	if err == nil || n != 0 {
		t.Fatalf("write past limit = (%d, %v), want an error", n, err)
	}
}

func TestNewDownloaderUsesRestrictedProxyAndIgnoresConfig(t *testing.T) {
	const proxyURL = "http://egress-proxy:3128"
	const sourceURL = "https://www.youtube.com/watch?v=example"
	command := newDownloader(proxyURL).Output("-").BuildCommand(context.Background(), sourceURL)
	for _, expected := range []string{"--ignore-config", "--no-plugin-dirs", "--no-remote-components", "--no-update", "--no-exec", "--no-exec-before-download", "--no-playlist", "--no-part"} {
		if !hasArgument(command.Args, expected) {
			t.Fatalf("downloader arguments do not contain %q: %v", expected, command.Args)
		}
	}
	if !hasArgumentPair(command.Args, "--proxy", proxyURL) {
		t.Fatalf("downloader arguments do not configure the restricted proxy: %v", command.Args)
	}
	if hasArgument(command.Args, "--concurrent-fragments") {
		t.Fatalf("fragment concurrency must be chosen by the stdout/section builders, not the base downloader: %v", command.Args)
	}
	if hasArgument(command.Args, "--no-cache-dir") {
		t.Fatalf("downloader cache should remain enabled: %v", command.Args)
	}
	if !hasArgumentPair(command.Args, "--output", "-") && !hasArgumentPair(command.Args, "-o", "-") {
		t.Fatalf("downloader arguments do not configure stdout output: %v", command.Args)
	}
	if len(command.Args) < 2 || command.Args[len(command.Args)-2] != "--" || command.Args[len(command.Args)-1] != sourceURL {
		t.Fatalf("source URL is not passed after the option terminator: %v", command.Args)
	}
	environment := strings.Join(command.Env, "\n")
	for _, expected := range []string{
		"HTTP_PROXY=" + proxyURL,
		"HTTPS_PROXY=" + proxyURL,
		"ALL_PROXY=" + proxyURL,
		"http_proxy=" + proxyURL,
		"https_proxy=" + proxyURL,
		"all_proxy=" + proxyURL,
		"HOME=/home/app",
		"XDG_CACHE_HOME=/tmp/yt-dlp-cache",
		"TMPDIR=/tmp",
	} {
		if !strings.Contains(environment, expected) {
			t.Fatalf("downloader environment does not contain %q: %s", expected, environment)
		}
	}
	if !strings.Contains(environment, "/usr/local/bin:/usr/bin:/bin") {
		t.Fatalf("downloader PATH does not include required executable directories: %s", environment)
	}
	if strings.Contains(environment, "NO_PROXY=") || strings.Contains(environment, "no_proxy=") {
		t.Fatalf("downloader environment contains a proxy bypass variable: %s", environment)
	}
}

func hasArgument(arguments []string, value string) bool {
	for _, argument := range arguments {
		if argument == value {
			return true
		}
	}
	return false
}

func hasArgumentPair(arguments []string, name string, value string) bool {
	for i := 0; i+1 < len(arguments); i++ {
		if arguments[i] == name && arguments[i+1] == value {
			return true
		}
	}
	return false
}

func TestSingleQueryValueRejectsMissingAndDuplicates(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  string
		ok    bool
	}{
		{name: "single", query: "url=https%3A%2F%2Fyoutube.com%2Fwatch%3Fv%3Dx", want: "https://youtube.com/watch?v=x", ok: true},
		{name: "missing", query: "", ok: false},
		{name: "empty", query: "url=", ok: false},
		{name: "duplicate", query: "url=https%3A%2F%2Fyoutube.com&url=https%3A%2F%2Fyoutube.com", ok: false},
		{name: "malformed escape", query: "url=https%3A%2F%2Fyoutube.com&extra=%ZZ", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/?"+tt.query, nil)
			context, _ := gin.CreateTestContext(httptest.NewRecorder())
			context.Request = request
			got, ok := singleQueryValue(context, "url")
			if got != tt.want || ok != tt.ok {
				t.Fatalf("singleQueryValue() = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestOptionalSingleQueryValue(t *testing.T) {
	tests := []struct {
		query string
		want  string
		ok    bool
	}{
		{query: "", want: "", ok: true},
		{query: "format_id=137", want: "137", ok: true},
		{query: "format_id=137&format_id=140", ok: false},
		{query: "format_id=", ok: false},
		{query: "format_id=%ZZ", ok: false},
	}
	for _, tt := range tests {
		request := httptest.NewRequest(http.MethodGet, "/?"+tt.query, nil)
		context, _ := gin.CreateTestContext(httptest.NewRecorder())
		context.Request = request
		got, ok := optionalSingleQueryValue(context, "format_id")
		if got != tt.want || ok != tt.ok {
			t.Fatalf("optionalSingleQueryValue() = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.ok)
		}
	}
}

func TestReadCapped(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		limit    int64
		want     string
		exceeded bool
	}{
		{name: "below limit", input: "123", limit: 4, want: "123"},
		{name: "exact limit", input: "1234", limit: 4, want: "1234"},
		{name: "above limit", input: "123456", limit: 4, want: "1234", exceeded: true},
		{name: "empty output", input: "", limit: 4, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, exceeded, err := readCapped(strings.NewReader(tt.input), tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want || exceeded != tt.exceeded {
				t.Fatalf("readCapped() = (%q, %v), want (%q, %v)", got, exceeded, tt.want, tt.exceeded)
			}
		})
	}
}

func TestVideoFromInfoHandlesMissingEmbeddedFormatAndCapsFormats(t *testing.T) {
	title := "video title"
	formats := make([]*ytdlp.ExtractedFormat, maxFormatsInReply+5)
	for i := range formats {
		formatID := strings.Repeat("x", i%3+1)
		height := float64(360 + i)
		formats[i] = &ytdlp.ExtractedFormat{FormatID: &formatID, Height: &height}
	}
	formats[1] = nil

	video := videoFromInfo(&ytdlp.ExtractedInfo{Title: &title, Formats: formats})
	if video.Title == nil || *video.Title != title {
		t.Fatalf("video title = %v, want %q", video.Title, title)
	}
	if video.FPS != nil || video.FileSize != nil {
		t.Fatal("missing embedded format should not produce FPS or file size")
	}
	if len(video.Formats) != maxFormatsInReply-1 {
		t.Fatalf("format count = %d, want %d", len(video.Formats), maxFormatsInReply-1)
	}
}

func TestVideoFromInfoReadsEmbeddedFields(t *testing.T) {
	fps := 30.0
	fileSize := 1024
	video := videoFromInfo(&ytdlp.ExtractedInfo{
		ExtractedFormat: &ytdlp.ExtractedFormat{FPS: &fps, FileSize: &fileSize},
	})
	if video.FPS == nil || *video.FPS != fps {
		t.Fatalf("FPS = %v, want %v", video.FPS, fps)
	}
	if video.FileSize == nil || *video.FileSize != fileSize {
		t.Fatalf("file size = %v, want %d", video.FileSize, fileSize)
	}
}

func TestPrepareDownloaderProcessCreatesProcessGroup(t *testing.T) {
	command := exec.Command("true")
	prepareDownloaderProcess(command)
	if command.SysProcAttr == nil || !command.SysProcAttr.Setpgid {
		t.Fatal("downloader process group was not enabled")
	}
}

func TestEnrichVideoFormatsPreservesQualityDifferences(t *testing.T) {
	idOne := "137"
	idTwo := "248"
	video := models.Video{Formats: []*models.Formats{
		{FormatID: &idOne},
		{FormatID: &idTwo},
	}}
	enrichVideoFormats(&video, []rawFormatMetadata{
		{FormatID: "137", Width: 1920, Height: 1080, FPS: 30, Ext: "mp4", VCodec: "avc1.640028", ACodec: "mp4a.40.2", TBR: 4500, FileSize: 120000000, Resolution: "1920x1080"},
		{FormatID: "248", Width: 1920, Height: 1080, FPS: 60, Ext: "webm", VCodec: "vp09.00.40.08", ACodec: "none", TBR: 7000, FileSizeApprox: 210000000, Resolution: "1920x1080"},
	})

	first := video.Formats[0]
	second := video.Formats[1]
	if first.Ext == nil || *first.Ext != "mp4" || first.FPS == nil || *first.FPS != 30 || first.VCodec == nil || *first.VCodec != "avc1.640028" {
		t.Fatalf("first format metadata was not preserved: %+v", first)
	}
	if second.Ext == nil || *second.Ext != "webm" || second.FPS == nil || *second.FPS != 60 || second.VCodec == nil || *second.VCodec != "vp09.00.40.08" {
		t.Fatalf("second format metadata was not preserved: %+v", second)
	}
}

func TestDownloadFileReturnsBadGatewayWhenStreamFailsBeforeFirstByte(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &VideoHandler{logger: zap.NewNop()}
	handler.streamer = func(_ context.Context, _ string, _ string, _ bool, _ io.Writer) (int64, error) {
		return 0, errors.New("upstream CDN rejected the request")
	}

	engine := gin.New()
	engine.GET("/api/v1/video/download", handler.DownloadFile)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download?url=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Dtest", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d; body=%q", response.Code, http.StatusBadGateway, response.Body.String())
	}
	if !strings.Contains(response.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("Content-Type = %q, want JSON error", response.Header().Get("Content-Type"))
	}
	if response.Body.Len() == 0 {
		t.Fatal("expected an error response body")
	}
}

func TestDownloadFileAudioModeStreamsOnlyAudio(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	handler := &VideoHandler{}
	handler.streamer = func(_ context.Context, sourceURL, formatID string, audioOnly bool, dst io.Writer) (int64, error) {
		called = true
		if sourceURL != "https://www.youtube.com/watch?v=audio" || formatID != "" || !audioOnly {
			t.Fatalf("unexpected audio stream arguments: url=%q format=%q audio=%v", sourceURL, formatID, audioOnly)
		}
		n, err := io.WriteString(dst, "mp3-bytes")
		return int64(n), err
	}

	engine := gin.New()
	engine.GET("/api/v1/video/download", handler.DownloadFile)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download?url=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Daudio&mode=audio", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK || !called {
		t.Fatalf("status=%d called=%v body=%q", response.Code, called, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "audio/mpeg" {
		t.Fatalf("Content-Type = %q, want audio/mpeg", got)
	}
	if got := response.Header().Get("X-SimpleLoader-Media-Mode"); got != "audio" {
		t.Fatalf("media mode header = %q, want audio", got)
	}
	if got := response.Header().Get("Content-Disposition"); !strings.Contains(got, ".mp3") {
		t.Fatalf("Content-Disposition = %q, expected MP3 filename", got)
	}
	if response.Body.String() != "mp3-bytes" {
		t.Fatalf("response body = %q", response.Body.String())
	}
}

func TestValidateMediaSection(t *testing.T) {
	tests := []struct {
		name  string
		start float64
		end   float64
		valid bool
	}{
		{name: "valid short section", start: 5, end: 35, valid: true},
		{name: "valid fractional section", start: 5.25, end: 35.75, valid: true},
		{name: "negative start", start: -1, end: 10, valid: false},
		{name: "zero length", start: 10, end: 10, valid: false},
		{name: "reversed", start: 11, end: 10, valid: false},
		{name: "too short", start: 10, end: 10.5, valid: false},
		{name: "longer than thirty minutes", start: 0, end: 30*60 + 1, valid: true},
		{name: "whole long recording", start: 0, end: 11 * 60 * 60, valid: true},
		{name: "over maximum position", start: 0, end: maxVideoPosition + 1, valid: false},
		{name: "nan", start: math.NaN(), end: 10, valid: false},
		{name: "infinite", start: 0, end: math.Inf(1), valid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, got := validateMediaSection(test.start, test.end)
			if got != test.valid {
				t.Fatalf("validateMediaSection(%v, %v) = %v, want %v", test.start, test.end, got, test.valid)
			}
		})
	}
}

func TestSectionArgumentUsesClockFormat(t *testing.T) {
	section, ok := validateMediaSection(135, 520)
	if !ok {
		t.Fatal("expected valid section")
	}
	if got, want := sectionArgument(section), "*00:02:15.000-00:08:40.000"; got != want {
		t.Fatalf("sectionArgument() = %q, want %q", got, want)
	}
}

func TestNewSectionDownloadCommandAddsAudioToVideoOnlyFormat(t *testing.T) {
	section, ok := validateMediaSection(12.5, 42.75)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newSectionDownloadCommand("http://egress-proxy:3128", "137", false, section, false, "/tmp/fragment.%(ext)s", "").BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	const selector = "137[acodec!=none]/137+bestaudio/137"
	if !hasArgumentValue(command.Args, "--format", selector) && !hasArgumentValue(command.Args, "-f", selector) {
		t.Fatalf("video-only format must be paired with best audio: %v", command.Args)
	}
}

func TestNewSectionDownloadCommandUsesValidatedSectionWithoutForcedReencoding(t *testing.T) {
	section, ok := validateMediaSection(12.5, 42.75)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newSectionDownloadCommand("http://egress-proxy:3128", "137", false, section, false, "/tmp/fragment.%(ext)s", "").BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	if !hasArgumentValue(command.Args, "--download-sections", "*00:00:12.500-00:00:42.750") {
		t.Fatalf("section range missing from yt-dlp arguments: %v", command.Args)
	}
	if hasArgument(command.Args, "--force-keyframes-at-cuts") {
		t.Fatalf("section downloads must not force keyframes because that triggers slow re-encoding: %v", command.Args)
	}
	if !hasArgumentValue(command.Args, "--match-filters", "is_live!=true&duration>=42.750") {
		t.Fatalf("recorded-video and duration filters missing: %v", command.Args)
	}
	if !hasArgumentValue(command.Args, "--output", "/tmp/fragment.%(ext)s") {
		t.Fatalf("section temporary output path missing: %v", command.Args)
	}
}

func TestPinterestFragmentCommandUsesProxyRefererAndValidatedRange(t *testing.T) {
	section, ok := validateMediaSection(8, 15)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newPinterestFragmentCommand(
		context.Background(),
		"http://egress-proxy:3128",
		"https://v1.pinimg.com/videos/mc/720p/video.mp4",
		"https://www.pinterest.com/pin/1234567890123456789/",
		section,
		false,
		"/tmp/fragment.mp4",
	)
	args := command.Args[1:]
	for _, pair := range [][2]string{
		{"-http_proxy", "http://egress-proxy:3128"},
		{"-referer", "https://www.pinterest.com/pin/1234567890123456789/"},
		{"-ss", "8.000"},
		{"-i", "https://v1.pinimg.com/videos/mc/720p/video.mp4"},
		{"-t", "7.000"},
		{"-f", "mp4"},
	} {
		if !hasArgumentValue(args, pair[0], pair[1]) {
			t.Errorf("Pinterest FFmpeg args missing %s=%s: %v", pair[0], pair[1], args)
		}
	}
	if hasArgumentValue(args, "-protocol_whitelist", "http,https,tcp,tls,crypto,data,file") {
		t.Fatal("Pinterest FFmpeg must not enable the local file protocol")
	}
	if !hasArgumentValue(args, "-map", "0:v:0") {
		t.Fatalf("video stream mapping missing: %v", args)
	}
	if hasArgument(args, "-avoid_negative_ts") {
		t.Fatalf("unexpected timestamp shifting can extend copied fragment duration: %v", args)
	}
}

func TestPinterestAudioFragmentCommandProducesMP3(t *testing.T) {
	section, ok := validateMediaSection(8, 15)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newPinterestFragmentCommand(
		context.Background(),
		"http://egress-proxy:3128",
		"https://v1.pinimg.com/videos/mc/720p/video.mp4",
		"https://www.pinterest.com/pin/1234567890123456789/",
		section,
		true,
		"/tmp/fragment.mp3",
	)
	args := command.Args[1:]
	if !hasArgumentValue(args, "-codec:a", "libmp3lame") || !hasArgumentValue(args, "-f", "mp3") {
		t.Fatalf("Pinterest audio fragment is not configured for MP3: %v", args)
	}
	if !hasArgumentValue(args, "-map", "0:a:0") {
		t.Fatalf("audio stream mapping missing: %v", args)
	}
}

func TestNewPreviewCommandLimitsVideoQualityAndReencodesMP4(t *testing.T) {
	section, ok := validateMediaSection(0, 30)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newSectionDownloadCommand("http://egress-proxy:3128", "", false, section, true, "/tmp/preview.%(ext)s", "").BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	if !hasArgumentValue(command.Args, "--recode-video", "mp4") {
		t.Fatalf("preview MP4 recoding missing: %v", command.Args)
	}
	if !hasArgumentValue(command.Args, "--download-sections", "*00:00:00.000-00:00:30.000") {
		t.Fatalf("preview section missing: %v", command.Args)
	}
	if !hasArgumentValue(command.Args, "--output", "/tmp/preview.%(ext)s") {
		t.Fatalf("preview temporary output path missing: %v", command.Args)
	}
}

func TestNewAudioPreviewCommandUsesOnlyAudioSource(t *testing.T) {
	section, ok := validateMediaSection(15, 45)
	if !ok {
		t.Fatal("expected valid section")
	}
	command := newSectionDownloadCommand("http://egress-proxy:3128", "", true, section, true, "/tmp/preview.%(ext)s", "").BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	if !hasArgumentValue(command.Args, "--format", "bestaudio/best") {
		t.Fatalf("audio preview must prefer bestaudio and fall back to the combined stream: %v", command.Args)
	}
	if hasArgument(command.Args, "--force-keyframes-at-cuts") {
		t.Fatalf("audio preview must not force video keyframes: %v", command.Args)
	}
	if hasArgumentValue(command.Args, "--recode-video", "mp4") {
		t.Fatalf("audio preview must not recode video: %v", command.Args)
	}
}

func hasArgumentValue(arguments []string, name, value string) bool {
	if hasArgumentPair(arguments, name, value) {
		return true
	}
	prefix := name + "="
	for _, argument := range arguments {
		if strings.HasPrefix(argument, prefix) && strings.TrimPrefix(argument, prefix) == value {
			return true
		}
	}
	return false
}

func TestParseSectionQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		name  string
		query string
		start float64
		end   float64
		valid bool
	}{
		{name: "not selected", query: "", valid: true},
		{name: "valid", query: "start=12.5&end=42.75", start: 12.5, end: 42.75, valid: true},
		{name: "only start", query: "start=12", valid: false},
		{name: "duplicate start", query: "start=12&start=13&end=42", valid: false},
		{name: "bad number", query: "start=x&end=42", valid: false},
		{name: "zero length", query: "start=12&end=12", valid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/?"+test.query, nil)
			context, _ := gin.CreateTestContext(httptest.NewRecorder())
			context.Request = request
			section, ok := parseSectionQuery(context)
			if ok != test.valid {
				t.Fatalf("parseSectionQuery() valid = %v, want %v", ok, test.valid)
			}
			if test.valid && section != nil && (section.Start != test.start || section.End != test.end) {
				t.Fatalf("section = %+v, want start=%v end=%v", section, test.start, test.end)
			}
		})
	}
}

func TestVideoFromInfoIncludesDurationAndLiveState(t *testing.T) {
	title := "Example"
	duration := 123.0
	isLive := false
	info := &ytdlp.ExtractedInfo{Title: &title, Duration: &duration, IsLive: &isLive}
	video := videoFromInfo(info)
	if video.Duration == nil || *video.Duration != duration {
		t.Fatalf("duration = %v, want %v", video.Duration, duration)
	}
	if video.IsLive == nil || *video.IsLive != isLive {
		t.Fatalf("is_live = %v, want %v", video.IsLive, isLive)
	}
}

func TestDirectorySize(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "a.bin"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "b.bin"), []byte("678"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := directorySize(directory)
	if err != nil {
		t.Fatal(err)
	}
	if got != 8 {
		t.Fatalf("directorySize() = %d, want 8", got)
	}
}

func TestFindSingleSectionOutput(t *testing.T) {
	directory := t.TempDir()
	output := filepath.Join(directory, "fragment.mp4")
	if err := os.WriteFile(output, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "fragment.mp4.temp"), []byte("temporary"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotPath, gotSize, err := findSingleSectionOutput(directory)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != output || gotSize != 5 {
		t.Fatalf("findSingleSectionOutput() = (%q, %d), want (%q, 5)", gotPath, gotSize, output)
	}
}

func TestFindSingleSectionOutputRejectsMultipleFiles(t *testing.T) {
	directory := t.TempDir()
	for _, name := range []string{"fragment.mp4", "fragment.webm"} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := findSingleSectionOutput(directory); err == nil {
		t.Fatal("expected multiple output files to be rejected")
	}
}

func TestPreviewFragmentAudioReturnsMP3(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := &VideoHandler{logger: zap.NewNop()}
	handler.sectionStreamer = func(_ context.Context, _ string, _ string, audioOnly bool, section *mediaSection, preview bool, destination io.Writer) (int64, error) {
		if !audioOnly || !preview {
			t.Fatalf("audio preview flags = audio:%v preview:%v", audioOnly, preview)
		}
		if section.Start != 5 || section.End != 35 {
			t.Fatalf("audio preview section = %+v, want 5..35", section)
		}
		written, err := io.WriteString(destination, "mp3-preview")
		return int64(written), err
	}

	engine := gin.New()
	engine.GET("/preview", handler.PreviewFragment)
	request := httptest.NewRequest(http.MethodGet, "/preview?url=https%3A%2F%2Fyoutube.com%2Fwatch%3Fv%3Daudio-preview&start=5&end=35&mode=audio", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "audio/mpeg" {
		t.Fatalf("content type = %q, want audio/mpeg", got)
	}
	if response.Body.String() != "mp3-preview" {
		t.Fatalf("body = %q, want mp3-preview", response.Body.String())
	}
}

func TestSectionScratchAndOutputLimitsFitConfiguredTmpfs(t *testing.T) {
	const configuredTmpfsBytes = int64(256 << 20)
	if maxSectionScratchBytes <= 0 || maxSectionScratchBytes >= configuredTmpfsBytes {
		t.Fatalf("section scratch limit = %d, must be positive and below tmpfs %d", maxSectionScratchBytes, configuredTmpfsBytes)
	}
	if maxSectionOutputBytes <= 0 || maxSectionOutputBytes >= maxSectionScratchBytes {
		t.Fatalf("section output limit = %d, must be positive and below scratch limit %d", maxSectionOutputBytes, maxSectionScratchBytes)
	}
}

func TestPreviewFragmentUsesOnlyFirstThirtySecondsOfSelectedRange(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	handler := &VideoHandler{logger: zap.NewNop()}
	handler.sectionStreamer = func(_ context.Context, videoURL, formatID string, audioOnly bool, section *mediaSection, preview bool, destination io.Writer) (int64, error) {
		called = true
		if videoURL != "https://youtube.com/watch?v=preview" || formatID != "" || audioOnly || !preview {
			t.Fatalf("unexpected preview arguments: url=%q format=%q audio=%v preview=%v", videoURL, formatID, audioOnly, preview)
		}
		if section.Start != 12 || section.End != 42 {
			t.Fatalf("preview section = %+v, want 12..42", section)
		}
		n, err := io.WriteString(destination, "preview-data")
		return int64(n), err
	}
	engine := gin.New()
	engine.GET("/preview", handler.PreviewFragment)
	request := httptest.NewRequest(http.MethodGet, "/preview?url=https%3A%2F%2Fyoutube.com%2Fwatch%3Fv%3Dpreview&start=12&end=60&mode=video", nil)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if !called {
		t.Fatal("section streamer was not called")
	}
	if response.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("content type = %q, want video/mp4", response.Header().Get("Content-Type"))
	}
	if response.Body.String() != "preview-data" {
		t.Fatalf("preview body = %q", response.Body.String())
	}
}

func TestSanitizeProcessDiagnostic(t *testing.T) {
	input := `ERROR https://www.pinterest.com/pin/123/?token=secret Authorization: Bearer abc123 cookie=session-secret`
	got := sanitizeProcessDiagnostic(input, 4096)
	for _, forbidden := range []string{"secret", "abc123", "session-secret", "?token="} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("diagnostic contains sensitive value %q: %s", forbidden, got)
		}
	}
	if !strings.Contains(got, "https://www.pinterest.com/pin/123/") {
		t.Fatalf("expected sanitized URL path in diagnostic, got %q", got)
	}
}

func TestSanitizeProcessDiagnosticTruncates(t *testing.T) {
	got := sanitizeProcessDiagnostic(strings.Repeat("x", 100), 16)
	if !strings.HasSuffix(got, "…[truncated]") {
		t.Fatalf("expected truncation marker, got %q", got)
	}
}
