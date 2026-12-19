package handlers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestStreamCommandUsesBackPressureFriendlyFragmentSettings(t *testing.T) {
	command := newDownloadCommand("http://egress-proxy:3128", "", false).BuildCommand(context.Background(), "https://www.twitch.tv/videos/1")
	if !hasArgumentValue(command.Args, "--concurrent-fragments", "1") {
		t.Fatalf("stdout streaming must download one fragment at a time: %v", command.Args)
	}
	if !hasArgumentValue(command.Args, "--output", "-") && !hasArgumentValue(command.Args, "-o", "-") {
		t.Fatalf("stdout output missing: %v", command.Args)
	}

	section, _ := validateMediaSection(0, 10)
	sectionCommand := newSectionDownloadCommand("http://egress-proxy:3128", "", false, section, false, "/tmp/x/fragment.%(ext)s", "").BuildCommand(context.Background(), "https://www.twitch.tv/videos/1")
	if !hasArgumentValue(sectionCommand.Args, "--concurrent-fragments", "4") {
		t.Fatalf("file-based section downloads keep four concurrent fragments: %v", sectionCommand.Args)
	}
}

func TestStreamCommandAddsAudioToSelectedVideoFormat(t *testing.T) {
	command := newDownloadCommand("http://egress-proxy:3128", "137", false).BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	const selector = "137[acodec!=none]/137+bestaudio/137"
	if !hasArgumentValue(command.Args, "--format", selector) && !hasArgumentValue(command.Args, "-f", selector) {
		t.Fatalf("selected video format must be delivered with sound: %v", command.Args)
	}

	automatic := newDownloadCommand("http://egress-proxy:3128", "", false).BuildCommand(context.Background(), "https://www.youtube.com/watch?v=example")
	if hasArgument(automatic.Args, "--format") || hasArgument(automatic.Args, "-f") {
		t.Fatalf("automatic quality must leave format selection to yt-dlp: %v", automatic.Args)
	}
}

// installFakeDownloader puts a shell script named yt-dlp first in PATH. It
// mimics the part of yt-dlp that matters here: while streaming to stdout it
// first writes the fragment into a temporary file in its working directory.
// The test is skipped when the command builder resolves another executable.
func installFakeDownloader(t *testing.T) *VideoHandler {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("POSIX shell is unavailable")
	}
	binDir := t.TempDir()
	script := `#!/bin/sh
for last; do :; done
case "$last" in
  *fail*)
    echo "ERROR: unable to download video data: https://cdn.example/seg.ts?token=secret-value HTTP Error 403: Forbidden" >&2
    exit 1 ;;
  *hang*)
    sleep 30 ;;
esac
printf 'fragment-payload' > ./--Frag1 || { echo "ERROR: unable to open for writing: --Frag1" >&2; exit 1; }
printf 'cwd=%s\n' "$(pwd)"
cat ./--Frag1
rm -f ./--Frag1
`
	if err := os.WriteFile(filepath.Join(binDir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	previousRoot := streamScratchRoot
	streamScratchRoot = t.TempDir()
	t.Cleanup(func() { streamScratchRoot = previousRoot })

	probe := newDownloadCommand("http://127.0.0.1:9", "", false).BuildCommand(context.Background(), "https://www.twitch.tv/videos/1")
	if filepath.Dir(probe.Path) != binDir {
		t.Skipf("downloader resolved to %q, not the test double", probe.Path)
	}
	return &VideoHandler{logger: zap.NewNop(), proxyURL: "http://127.0.0.1:9"}
}

func TestStreamRunsDownloaderInDisposableWritableDirectory(t *testing.T) {
	handler := installFakeDownloader(t)

	// The API process itself may run with a read-only working directory.
	readOnly := t.TempDir()
	if err := os.Chmod(readOnly, 0o555); err != nil {
		t.Fatal(err)
	}
	previous, _ := os.Getwd()
	if err := os.Chdir(readOnly); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })

	var output bytes.Buffer
	written, err := handler.streamDownloadedMedia(context.Background(), "https://www.twitch.tv/videos/1", "", false, &output)
	if err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	header, payload, found := strings.Cut(output.String(), "\n")
	if !found || payload != "fragment-payload" || written != int64(output.Len()) {
		t.Fatalf("unexpected stream: written=%d output=%q", written, output.String())
	}
	scratch := strings.TrimPrefix(header, "cwd=")
	if !strings.HasPrefix(scratch, streamScratchRoot+string(os.PathSeparator)) {
		t.Fatalf("downloader ran in %q, want a directory under %q", scratch, streamScratchRoot)
	}
	if _, statErr := os.Stat(scratch); !os.IsNotExist(statErr) {
		t.Fatalf("stream scratch directory %q was not removed: %v", scratch, statErr)
	}
	if entries, _ := os.ReadDir(streamScratchRoot); len(entries) != 0 {
		t.Fatalf("scratch root still contains %d entries after the stream", len(entries))
	}
}

func TestStreamFailureReportsSanitizedDownloaderOutput(t *testing.T) {
	handler := installFakeDownloader(t)

	var output bytes.Buffer
	written, err := handler.streamDownloadedMedia(context.Background(), "https://www.twitch.tv/videos/fail", "", false, &output)
	if err == nil || written != 0 {
		t.Fatalf("expected failure without output, got written=%d err=%v", written, err)
	}
	message := err.Error()
	for _, expected := range []string{"downloader failed", "exit status 1", "HTTP Error 403", "https://cdn.example/seg.ts"} {
		if !strings.Contains(message, expected) {
			t.Fatalf("error %q does not contain %q", message, expected)
		}
	}
	if strings.Contains(message, "secret-value") {
		t.Fatalf("error leaks a URL query string: %q", message)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("a downloader failure must not be reported as a cancellation: %v", err)
	}
}

func TestStreamCancellationIsReportedAsCancellation(t *testing.T) {
	handler := installFakeDownloader(t)

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	started := time.Now()
	var output bytes.Buffer
	_, err := handler.streamDownloadedMedia(ctx, "https://www.twitch.tv/videos/hang", "", false, &output)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("downloader process group was not stopped promptly: %s", elapsed)
	}
	if entries, _ := os.ReadDir(streamScratchRoot); len(entries) != 0 {
		t.Fatalf("scratch root still contains %d entries after cancellation", len(entries))
	}
}
