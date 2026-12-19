package handlers

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestDownloadAllCreatesZipWithRequestedModes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var calls []struct {
		url       string
		formatID  string
		audioOnly bool
	}

	handler := &VideoHandler{}
	handler.streamer = func(_ context.Context, sourceURL, formatID string, audioOnly bool, dst io.Writer) (int64, error) {
		calls = append(calls, struct {
			url       string
			formatID  string
			audioOnly bool
		}{sourceURL, formatID, audioOnly})
		content := "video-stream"
		if audioOnly {
			content = "mp3-stream"
		}
		n, err := io.WriteString(dst, content)
		return int64(n), err
	}

	payload, err := json.Marshal(batchDownloadRequest{Items: []batchDownloadItem{
		{URL: "https://www.youtube.com/watch?v=first", Mode: "video", FormatID: "137", Ext: "webm"},
		{URL: "https://youtu.be/second", Mode: "audio"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?"+url.Values{"items": []string{encoded}}.Encode(), nil)
	response := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/api/v1/video/download-all", handler.DownloadAll)
	engine.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("Content-Type = %q", got)
	}
	if len(calls) != 2 {
		t.Fatalf("streamer called %d times, want 2", len(calls))
	}
	if calls[0].audioOnly || calls[0].formatID != "137" || !calls[1].audioOnly || calls[1].formatID != "" {
		t.Fatalf("unexpected media stream arguments: %+v", calls)
	}
	if !calls[1].audioOnly {
		t.Fatal("second item was not requested as audio-only")
	}

	archive, err := zip.NewReader(bytes.NewReader(response.Body.Bytes()), int64(response.Body.Len()))
	if err != nil {
		t.Fatalf("invalid ZIP response: %v", err)
	}
	if len(archive.File) != 2 {
		t.Fatalf("archive has %d entries, want 2", len(archive.File))
	}
	want := map[string]string{
		"video-1.webm": "video-stream",
		"audio-2.mp3":  "mp3-stream",
	}
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, readErr := io.ReadAll(reader)
		_ = reader.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if expected, ok := want[file.Name]; !ok || string(content) != expected {
			t.Fatalf("unexpected ZIP entry %q = %q", file.Name, content)
		}
		delete(want, file.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing ZIP entries: %v", want)
	}
}

func TestDownloadAllRejectsMoreThanThreeItems(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload, err := json.Marshal(batchDownloadRequest{Items: []batchDownloadItem{
		{URL: "https://youtube.com/a"},
		{URL: "https://youtube.com/b"},
		{URL: "https://youtube.com/c"},
		{URL: "https://youtube.com/d"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+encoded, nil)
	response := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/api/v1/video/download-all", (&VideoHandler{}).DownloadAll)
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestDownloadAllRejectsAudioWithVideoFormat(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload, err := json.Marshal(batchDownloadRequest{Items: []batchDownloadItem{
		{URL: "https://youtube.com/watch?v=one", Mode: "audio", FormatID: "137"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+encoded, nil)
	response := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/api/v1/video/download-all", (&VideoHandler{}).DownloadAll)
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestNormalizeVideoExtension(t *testing.T) {
	cases := map[string]string{
		"webm":       "webm",
		".MP4":       "mp4",
		"../../evil": "mp4",
		"":           "mp4",
	}
	for input, expected := range cases {
		if got := normalizeVideoExtension(input); got != expected {
			t.Errorf("normalizeVideoExtension(%q) = %q, want %q", input, got, expected)
		}
	}
}

func TestBatchTimeoutCoversThreeMaximumFragments(t *testing.T) {
	if batchDownloadTimeout < 3*fragmentDownloadTimeout {
		t.Fatalf("batch timeout %s does not cover three maximum fragments (%s)", batchDownloadTimeout, 3*fragmentDownloadTimeout)
	}
}

func TestDownloadAllPassesSectionToSectionStreamer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var gotSection *mediaSection
	handler := &VideoHandler{}
	handler.streamer = func(context.Context, string, string, bool, io.Writer) (int64, error) {
		t.Fatal("regular streamer must not be used for a selected section")
		return 0, nil
	}
	handler.sectionStreamer = func(_ context.Context, _, _ string, _ bool, section *mediaSection, preview bool, dst io.Writer) (int64, error) {
		if preview {
			t.Fatal("batch download must not use preview mode")
		}
		gotSection = section
		n, err := io.WriteString(dst, "fragment-data")
		return int64(n), err
	}
	start, end := 15.0, 45.0
	payload, err := json.Marshal(batchDownloadRequest{Items: []batchDownloadItem{{
		URL: "https://youtube.com/watch?v=section", Mode: "video", Ext: "mp4", Start: &start, End: &end,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+encoded, nil)
	response := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/api/v1/video/download-all", handler.DownloadAll)
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if gotSection == nil || gotSection.Start != start || gotSection.End != end {
		t.Fatalf("section = %+v, want start=%v end=%v", gotSection, start, end)
	}
}

func TestDownloadAllRejectsIncompleteSection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	start := 15.0
	payload, err := json.Marshal(batchDownloadRequest{Items: []batchDownloadItem{{
		URL: "https://youtube.com/watch?v=section", Mode: "video", Start: &start,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/video/download-all?items="+encoded, nil)
	response := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/api/v1/video/download-all", (&VideoHandler{}).DownloadAll)
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
}

func TestNewAudioFileTranscoderUsesSeekableInputAndFileOutput(t *testing.T) {
	ctx := context.Background()
	inputPath := "/tmp/section/fragment.mp4"
	outputPath := "/tmp/section/fragment.mp3"
	command := newAudioFileTranscoder(ctx, inputPath, outputPath, []string{"PATH=/usr/bin"})

	if command.Path != "/usr/bin/ffmpeg" {
		t.Fatalf("transcoder path = %q, want /usr/bin/ffmpeg", command.Path)
	}
	args := strings.Join(command.Args, " ")
	if !strings.Contains(args, "-i "+inputPath) {
		t.Fatalf("transcoder args do not use seekable input path: %s", args)
	}
	if strings.Contains(args, "pipe:0") || strings.Contains(args, "pipe:1") {
		t.Fatalf("file-based section transcoder unexpectedly uses pipes: %s", args)
	}
	if command.Args[len(command.Args)-1] != outputPath {
		t.Fatalf("transcoder output = %q, want %q", command.Args[len(command.Args)-1], outputPath)
	}
}
