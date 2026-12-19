package handlers

import (
	"archive/zip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/gin-gonic/gin"
	"github.com/lrstanley/go-ytdlp"
	"go.uber.org/zap"
)

const (
	maxBatchItems         = 3
	maxBatchRequestBytes  = 12 << 10
	maxBatchDownloadBytes = 3*maxDownloadBytes + (1 << 20)
	batchDownloadTimeout  = 140 * time.Minute
)

type batchDownloadItem struct {
	URL      string   `json:"url"`
	Mode     string   `json:"mode"`
	FormatID string   `json:"format_id,omitempty"`
	Ext      string   `json:"ext,omitempty"`
	Start    *float64 `json:"start,omitempty"`
	End      *float64 `json:"end,omitempty"`
}

type batchDownloadRequest struct {
	Items []batchDownloadItem `json:"items"`
}

type normalizedBatchItem struct {
	URL      string
	Mode     string
	FormatID string
	Ext      string
	Audio    bool
	Section  *mediaSection
}

func (h *VideoHandler) DownloadAll(c *gin.Context) {
	encodedItems, ok := singleQueryValue(c, "items")
	if !ok || len(encodedItems) > maxBatchRequestBytes*2 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Не удалось прочитать список загрузок."})
		return
	}

	payload, err := base64.RawURLEncoding.DecodeString(encodedItems)
	if err != nil || len(payload) > maxBatchRequestBytes {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный список загрузок."})
		return
	}

	var request batchDownloadRequest
	decoder := json.NewDecoder(strings.NewReader(string(payload)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный список загрузок."})
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный список загрузок."})
		return
	}
	if len(request.Items) == 0 || len(request.Items) > maxBatchItems {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Можно скачать от одной до трёх ссылок за раз."})
		return
	}

	items := make([]normalizedBatchItem, 0, len(request.Items))
	for _, item := range request.Items {
		if _, err := validators.ParseAllowedURL(item.URL); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Одна из ссылок не поддерживается или указана неверно."})
			return
		}
		if item.FormatID != "" && !formatIDPattern.MatchString(item.FormatID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Один из вариантов качества указан неверно."})
			return
		}
		audio, validMode := parseDownloadMode(item.Mode)
		if !validMode || (audio && item.FormatID != "") {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Проверь формат одной из загрузок."})
			return
		}
		section, validSection := validateSectionPointers(item.Start, item.End)
		if !validSection {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Проверь время начала и конца одного из фрагментов: конец должен быть позже начала минимум на секунду."})
			return
		}
		ext := normalizeVideoExtension(item.Ext)
		items = append(items, normalizedBatchItem{
			URL:      item.URL,
			Mode:     item.Mode,
			FormatID: item.FormatID,
			Ext:      ext,
			Audio:    audio,
			Section:  section,
		})
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), batchDownloadTimeout)
	defer cancel()

	c.Header("Content-Type", "application/zip")
	c.Header("Content-Disposition", `attachment; filename="simpleloader-downloads.zip"`)
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-SimpleLoader-Batch-Items", fmt.Sprint(len(items)))
	c.Status(http.StatusOK)

	batchOutput := &maxBytesWriter{writer: c.Writer, limit: maxBatchDownloadBytes}
	archive := zip.NewWriter(batchOutput)
	failures := make([]string, 0)

	for index, item := range items {
		if ctx.Err() != nil {
			break
		}
		name := fmt.Sprintf("video-%d.%s", index+1, item.Ext)
		if item.Audio {
			name = fmt.Sprintf("audio-%d.mp3", index+1)
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{
			Name:   name,
			Method: zip.Store,
		})
		if err != nil {
			if h.logger != nil {
				h.logger.Warn("Could not create batch archive entry", zap.Int("item", index+1))
			}
			break
		}

		var written int64
		var streamErr error
		mediaURL, referer, isPinterestMedia, resolveErr := h.resolvePinterestMedia(ctx, item.URL, item.FormatID)
		if resolveErr != nil {
			streamErr = resolveErr
		} else if isPinterestMedia {
			if item.Section != nil {
				written, streamErr = h.streamDownloadedSectionWithReferer(ctx, mediaURL, "", item.Audio, item.Section, false, referer, entry)
			} else {
				written, streamErr = h.streamDownloadedMediaWithReferer(ctx, mediaURL, "", item.Audio, referer, entry)
			}
		} else if item.Section != nil {
			written, streamErr = h.batchSection(ctx, item, entry)
		} else if h.streamer == nil {
			streamErr = errors.New("media streamer is unavailable")
		} else {
			written, streamErr = h.streamer(ctx, item.URL, item.FormatID, item.Audio, entry)
		}
		if streamErr != nil {
			failures = append(failures, fmt.Sprintf("%s: загрузка завершилась с ошибкой; файл может быть неполным", name))
			if h.logger != nil {
				h.logger.Warn("Batch media item failed", zap.Int("item", index+1), zap.Int64("bytes_written", written), zap.Bool("request_cancelled", ctx.Err() != nil), zap.Error(streamErr))
			}
		}
	}

	if len(failures) > 0 && ctx.Err() == nil && !batchOutput.exceeded {
		if entry, err := archive.Create("download-errors.txt"); err == nil {
			_, _ = io.WriteString(entry, "Некоторые файлы могли загрузиться не полностью:\n\n"+strings.Join(failures, "\n")+"\n")
		}
	}

	if err := archive.Close(); err != nil || batchOutput.exceeded {
		if h.logger != nil {
			h.logger.Warn("Batch archive did not complete", zap.Bool("archive_close_failed", err != nil), zap.Bool("size_limit_exceeded", batchOutput.exceeded), zap.Int("items", len(items)))
		}
	}
}

// batchSection writes one fragment into an archive entry. Short fragments are
// assembled in the scratch directory first; long ones, and short ones that
// turn out to be too large for it, are streamed.
func (h *VideoHandler) batchSection(ctx context.Context, item normalizedBatchItem, entry io.Writer) (int64, error) {
	if h.sectionStreamer == nil && h.liveSection == nil {
		return 0, errors.New("section downloader is unavailable")
	}
	if h.sectionStreamer != nil && (h.liveSection == nil || sectionFitsScratch(item.Section, item.Audio)) {
		written, err := h.sectionStreamer(ctx, item.URL, item.FormatID, item.Audio, item.Section, false, entry)
		if h.liveSection == nil || written > 0 || !errors.Is(err, errSectionSizeLimit) {
			return written, err
		}
	}
	return h.liveSection(ctx, item.URL, item.FormatID, item.Audio, item.Section, entry)
}

func validateSectionPointers(start, end *float64) (*mediaSection, bool) {
	if start == nil && end == nil {
		return nil, true
	}
	if start == nil || end == nil {
		return nil, false
	}
	return validateMediaSection(*start, *end)
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func normalizeVideoExtension(value string) string {
	ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(value), "."))
	switch ext {
	case "mp4", "webm", "mkv", "mov", "m4v", "flv", "ts", "3gp":
		return ext
	default:
		return "mp4"
	}
}

var sectionProcessingSlots = make(chan struct{}, 1)

var errSectionSizeLimit = errors.New("fragment exceeds the temporary storage limit")

const (
	maxSectionOutputBytes  = int64(120 << 20)
	maxSectionScratchBytes = int64(240 << 20)
	maxPreviewScratchBytes = int64(48 << 20)
)

func newSectionDownloadCommand(proxyURL, formatID string, audioOnly bool, section *mediaSection, preview bool, outputTemplate, referer string) *ytdlp.Command {
	command := newDownloader(proxyURL).Output(outputTemplate).ConcurrentFragments(sectionConcurrentFragments)
	if referer != "" {
		command.Referer(referer)
	}
	if audioOnly {
		if referer != "" {
			command.Format("best")
		} else {
			command.Format(audioFormatSelector)
		}
	} else if formatID != "" {
		command.Format(videoFormatSelector(formatID))
	}
	if section != nil {
		command.DownloadSections(sectionArgument(section)).MatchFilters(fmt.Sprintf("is_live!=true&duration>=%.3f", section.End))
	}
	if preview && !audioOnly {
		command.Format("best[height<=480][ext=mp4]/best[height<=480]/best").RecodeVideo("mp4")
	}
	return command
}

// sectionStreamAudioSelector picks an audio source that yt-dlp's FFmpeg can
// write to a pipe. For a fragment sent to stdout yt-dlp chooses the container
// from the source: HLS and MP4 become MPEG-TS, WebM stays WebM - all of them
// work without seeking. A plain M4A file would be written as MP4, which needs
// a seekable output, so M4A is only the last resort.
const sectionStreamAudioSelector = "bestaudio[ext=webm]/bestaudio[protocol^=m3u8]/bestaudio[ext=mp4]/" +
	"best[protocol^=m3u8]/best[ext=mp4]/best[ext=webm]/bestaudio/best"

// newSectionStreamCommand downloads a fragment to stdout. Nothing is written
// to the scratch directory, so the fragment length is not limited by it.
func newSectionStreamCommand(proxyURL, formatID string, audioOnly bool, section *mediaSection) *ytdlp.Command {
	command := newDownloader(proxyURL).Output("-").ConcurrentFragments(streamConcurrentFragments)
	if audioOnly {
		command.Format(sectionStreamAudioSelector)
	} else if formatID != "" {
		command.Format(videoFormatSelector(formatID))
	}
	command.DownloadSections(sectionArgument(section)).MatchFilters(fmt.Sprintf("is_live!=true&duration>=%.3f", section.End))
	return command
}

// sectionFFmpegArguments are passed to the FFmpeg that yt-dlp starts for a
// fragment download.
//
//   - yt-dlp runs with --quiet and hands "-loglevel quiet" to FFmpeg, so a
//     failure used to surface only as "ffmpeg exited with code 1". The later
//     "-loglevel warning" wins and makes the actual reason reach the log.
//   - Without an I/O timeout FFmpeg waits on a stalled CDN connection until
//     the proxy idle timeout (two minutes) ends the tunnel.
var sectionFFmpegArguments = []string{
	"--downloader-args", "ffmpeg_i:-rw_timeout 20000000",
	"--downloader-args", "ffmpeg:-loglevel warning",
}

// withSectionFFmpegArguments inserts the arguments right after the program
// name, in front of the options and the "--" terminator built by go-ytdlp.
func withSectionFFmpegArguments(command *exec.Cmd) *exec.Cmd {
	if command == nil || len(command.Args) == 0 {
		return command
	}
	arguments := make([]string, 0, len(command.Args)+len(sectionFFmpegArguments))
	arguments = append(arguments, command.Args[0])
	arguments = append(arguments, sectionFFmpegArguments...)
	arguments = append(arguments, command.Args[1:]...)
	command.Args = arguments
	return command
}

// newFragmentRemuxer repackages the fragment that yt-dlp streams (MPEG-TS,
// WebM or Matroska, depending on the source) into fragmented MP4 without
// re-encoding. Fragmented MP4 can be written to a pipe and is played by
// browsers and regular players, unlike MPEG-TS in a file named .mp4.
func newFragmentRemuxer(ctx context.Context, input io.Reader, environment []string) *exec.Cmd {
	command := exec.CommandContext(ctx,
		"/usr/bin/ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-i", "pipe:0",
		"-map", "0:v:0?",
		"-map", "0:a:0?",
		"-codec", "copy",
		"-strict", "experimental",
		"-avoid_negative_ts", "make_zero",
		"-movflags", "+frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4",
		"pipe:1",
	)
	command.Stdin = input
	command.Env = append([]string(nil), environment...)
	return command
}

// streamSectionLive sends a fragment of any length straight to the client:
// yt-dlp (FFmpeg section download) -> FFmpeg (MP3 or MP4 repackaging) ->
// response. Memory use does not depend on the fragment length.
func (h *VideoHandler) streamSectionLive(ctx context.Context, videoURL, formatID string, audioOnly bool, section *mediaSection, destination io.Writer) (int64, error) {
	if section == nil {
		return 0, errors.New("section is required")
	}
	stage := newFragmentRemuxer
	stageName := "MP4 repackaging"
	if audioOnly {
		stage = newAudioTranscoder
		stageName = "MP3 transcoder"
	}
	raw := withSectionFFmpegArguments(newSectionStreamCommand(h.proxyURL, formatID, audioOnly, section).BuildCommand(ctx, videoURL))
	return runStreamPipeline(ctx, raw, stage, stageName, destination)
}

func (h *VideoHandler) streamDownloadedMedia(ctx context.Context, videoURL, formatID string, audioOnly bool, destination io.Writer) (int64, error) {
	return h.streamDownloadedMediaWithReferer(ctx, videoURL, formatID, audioOnly, "", destination)
}

func (h *VideoHandler) streamDownloadedMediaWithReferer(ctx context.Context, videoURL, formatID string, audioOnly bool, referer string, destination io.Writer) (int64, error) {
	var command *ytdlp.Command
	if referer != "" {
		// Pinterest media URLs are direct MP4/HLS resources. They may contain
		// both audio and video, so select the combined source and transcode to
		// MP3 below when audioOnly is requested.
		command = newDownloader(h.proxyURL).Output("-").ConcurrentFragments(streamConcurrentFragments).Referer(referer).Format("best")
	} else {
		command = newDownloadCommand(h.proxyURL, formatID, audioOnly)
	}
	var stage streamStage
	if audioOnly {
		stage = newAudioTranscoder
	}
	return runStreamPipeline(ctx, command.BuildCommand(ctx, videoURL), stage, "MP3 transcoder", destination)
}

// streamStage builds an optional FFmpeg process that reads the downloader
// output on stdin and writes the result to stdout.
type streamStage func(ctx context.Context, input io.Reader, environment []string) *exec.Cmd

// runStreamPipeline relays downloader stdout, optionally through one FFmpeg
// stage, to the destination.
func runStreamPipeline(ctx context.Context, raw *exec.Cmd, stage streamStage, stageName string, destination io.Writer) (int64, error) {
	// When yt-dlp writes to stdout it still keeps the fragment that is being
	// downloaded (HLS/DASH: Twitch, VK, Instagram, part of YouTube) in a
	// temporary file next to the output, i.e. in the working directory. The
	// container root filesystem is read-only, so the process gets its own
	// directory on the RAM-backed /tmp and that directory is removed as soon
	// as the stream ends. Nothing is stored after the response.
	scratchDir, err := os.MkdirTemp(streamScratchRoot, "simpleloader-stream-")
	if err != nil {
		return 0, fmt.Errorf("create stream scratch directory: %w", err)
	}
	defer os.RemoveAll(scratchDir)

	raw.Dir = scratchDir
	prepareDownloaderProcess(raw)
	downloadOutput, err := raw.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("create downloader output pipe: %w", err)
	}

	downloaderStderr := &tailBuffer{limit: maxStderrBytes}
	raw.Stderr = downloaderStderr

	var transcoder *exec.Cmd
	var transcoderStderr *tailBuffer
	var stream io.Reader = downloadOutput
	if stage != nil {
		command := stage(ctx, downloadOutput, raw.Env)
		command.Dir = scratchDir
		prepareDownloaderProcess(command)
		stageOutput, pipeErr := command.StdoutPipe()
		if pipeErr != nil {
			return 0, fmt.Errorf("create %s output pipe: %w", stageName, pipeErr)
		}
		transcoderStderr = &tailBuffer{limit: maxStderrBytes}
		command.Stderr = transcoderStderr
		transcoder = command
		stream = stageOutput
	}

	if err := raw.Start(); err != nil {
		return 0, fmt.Errorf("start downloader: %w", err)
	}
	if transcoder != nil {
		if err := transcoder.Start(); err != nil {
			killDownloaderProcess(raw)
			_ = raw.Wait()
			return 0, fmt.Errorf("start %s: %w", stageName, err)
		}
	}

	processFinished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killDownloaderProcess(raw)
			killDownloaderProcess(transcoder)
		case <-processFinished:
		}
	}()

	limitedWriter := &maxBytesWriter{writer: destination, limit: maxDownloadBytes}
	written, copyErr := copyMediaStream(limitedWriter, stream)
	if copyErr != nil || limitedWriter.exceeded || ctx.Err() != nil {
		killDownloaderProcess(raw)
		killDownloaderProcess(transcoder)
	}

	var transcodeErr error
	if transcoder != nil {
		transcodeErr = transcoder.Wait()
	}
	waitErr := raw.Wait()
	close(processFinished)

	// The detail is attached to every failure, including cancellations: when
	// the downloader had already failed before the client gave up, the real
	// reason must not be hidden behind "context canceled".
	detail := processFailureDetail("yt-dlp", waitErr, downloaderStderr)
	if transcoder != nil {
		detail += processFailureDetail("ffmpeg", transcodeErr, transcoderStderr)
	}

	if limitedWriter.exceeded {
		return written, errors.New("download size limit exceeded")
	}
	if ctx.Err() != nil {
		return written, fmt.Errorf("%w%s", ctx.Err(), detail)
	}
	if copyErr != nil {
		return written, fmt.Errorf("copy media stream to client: %w%s", copyErr, detail)
	}
	// The downloader is checked first: when it fails, the FFmpeg stage fails
	// too, but only as a consequence of the cut-off input.
	if waitErr != nil {
		return written, fmt.Errorf("downloader failed%s", detail)
	}
	if transcodeErr != nil {
		return written, fmt.Errorf("%s failed%s", stageName, detail)
	}
	return written, nil
}

// streamScratchRoot is the RAM-backed scratch mount of the API container.
var streamScratchRoot = "/tmp"

const mediaCopyBufferSize = 256 << 10

var mediaCopyBuffers = sync.Pool{New: func() any {
	buffer := make([]byte, mediaCopyBufferSize)
	return &buffer
}}

// copyMediaStream relays a process pipe to the client with a pooled 256 KiB
// buffer. Memory use per download is constant regardless of the file size.
func copyMediaStream(destination io.Writer, source io.Reader) (int64, error) {
	holder := mediaCopyBuffers.Get().(*[]byte)
	defer mediaCopyBuffers.Put(holder)
	// Hide ReaderFrom/WriterTo so the pooled buffer is always used.
	return io.CopyBuffer(struct{ io.Writer }{destination}, struct{ io.Reader }{source}, *holder)
}

func (h *VideoHandler) streamDownloadedSection(ctx context.Context, videoURL, formatID string, audioOnly bool, section *mediaSection, preview bool, destination io.Writer) (int64, error) {
	return h.streamDownloadedSectionWithReferer(ctx, videoURL, formatID, audioOnly, section, preview, "", destination)
}

func (h *VideoHandler) streamDownloadedSectionWithReferer(ctx context.Context, videoURL, formatID string, audioOnly bool, section *mediaSection, preview bool, referer string, destination io.Writer) (int64, error) {
	if section == nil {
		return h.streamDownloadedMediaWithReferer(ctx, videoURL, formatID, audioOnly, referer, destination)
	}
	// Pinterest extraction produces a direct pinimg CDN URL rather than a
	// yt-dlp video page. Use FFmpeg directly for these section requests so we
	// do not depend on yt-dlp discovering duration metadata from a bare URL.
	if referer != "" {
		return h.streamPinterestSectionWithFFmpeg(ctx, videoURL, section, audioOnly, preview, referer, destination)
	}

	select {
	case sectionProcessingSlots <- struct{}{}:
		defer func() { <-sectionProcessingSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	tmpDir, err := os.MkdirTemp("/tmp", "simpleloader-section-")
	if err != nil {
		return 0, fmt.Errorf("create section scratch directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outputTemplate := filepath.Join(tmpDir, "fragment.%(ext)s")
	command := newSectionDownloadCommand(h.proxyURL, formatID, audioOnly, section, preview, outputTemplate, referer)
	raw := withSectionFFmpegArguments(command.BuildCommand(ctx, videoURL))
	raw.Dir = tmpDir
	prepareDownloaderProcess(raw)
	stderr := &tailBuffer{limit: maxStderrBytes}
	raw.Stderr = stderr
	if err := raw.Start(); err != nil {
		return 0, fmt.Errorf("start section downloader: %w", err)
	}

	scratchLimit := maxSectionScratchBytes
	outputLimit := maxSectionOutputBytes
	if preview {
		scratchLimit = maxPreviewScratchBytes
		outputLimit = maxPreviewBytes
	}
	waitErr := waitForProcessWithDirectoryLimit(ctx, raw, tmpDir, scratchLimit)
	if waitErr != nil {
		if errors.Is(waitErr, errSectionSizeLimit) {
			return 0, waitErr
		}
		return 0, fmt.Errorf("section downloader failed: %w%s", waitErr, processFailureDetail("yt-dlp", nil, stderr))
	}

	outputPath, outputSize, err := findSingleSectionOutput(tmpDir)
	if err != nil {
		return 0, err
	}
	if outputSize <= 0 || outputSize > outputLimit {
		return 0, errSectionSizeLimit
	}

	if audioOnly {
		return transcodeSectionFile(ctx, outputPath, raw.Env, outputLimit, section.End-section.Start, destination)
	}

	file, err := os.Open(outputPath)
	if err != nil {
		return 0, fmt.Errorf("open processed section: %w", err)
	}
	defer file.Close()
	if headerWriter, ok := destination.(interface{ Header() http.Header }); ok {
		headers := headerWriter.Header()
		headers.Set("Content-Length", strconv.FormatInt(outputSize, 10))
		actualExtension := normalizeVideoExtension(filepath.Ext(outputPath))
		headers.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="simpleloader-fragment.%s"`, actualExtension))
	}
	writer := &maxBytesWriter{writer: destination, limit: outputLimit}
	written, copyErr := io.Copy(writer, file)
	if copyErr != nil {
		return written, fmt.Errorf("stream processed section: %w", copyErr)
	}
	if writer.exceeded {
		return written, errSectionSizeLimit
	}
	return written, nil
}

const pinterestFFmpegUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"

func newPinterestFragmentCommand(ctx context.Context, proxyURL, mediaURL, referer string, section *mediaSection, audioOnly bool, outputPath string) *exec.Cmd {
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin", "-y",
		"-protocol_whitelist", "http,https,tcp,tls,crypto,data,subfile",
		"-http_proxy", proxyURL,
		"-user_agent", pinterestFFmpegUserAgent,
		"-referer", referer,
		"-ss", fmt.Sprintf("%.3f", section.Start),
		"-i", mediaURL,
		"-t", fmt.Sprintf("%.3f", section.End-section.Start),
	}
	if audioOnly {
		args = append(args,
			"-map", "0:a:0", "-vn",
			"-codec:a", "libmp3lame", "-q:a", "2",
			"-f", "mp3", outputPath,
		)
	} else {
		args = append(args,
			"-map", "0:v:0", "-map", "0:a:0?",
			"-codec", "copy", "-movflags", "+faststart", "-f", "mp4", outputPath,
		)
	}
	command := exec.CommandContext(ctx, "/usr/bin/ffmpeg", args...)
	command.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/app", "TMPDIR=/tmp"}
	return command
}

func (h *VideoHandler) streamPinterestSectionWithFFmpeg(ctx context.Context, mediaURL string, section *mediaSection, audioOnly, preview bool, referer string, destination io.Writer) (int64, error) {
	if !validPinterestMediaURL(mediaURL) {
		return 0, errors.New("Pinterest section source is not an approved CDN URL")
	}
	if !isPinterestURL(referer) {
		return 0, errors.New("Pinterest section referer is not an approved Pinterest URL")
	}

	select {
	case sectionProcessingSlots <- struct{}{}:
		defer func() { <-sectionProcessingSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}

	tmpDir, err := os.MkdirTemp("/tmp", "simpleloader-pin-fragment-")
	if err != nil {
		return 0, fmt.Errorf("create Pinterest fragment directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outputName := "fragment.mp4"
	if audioOnly {
		outputName = "fragment.mp3"
	}
	outputPath := filepath.Join(tmpDir, outputName)
	command := newPinterestFragmentCommand(ctx, h.proxyURL, mediaURL, referer, section, audioOnly, outputPath)
	prepareDownloaderProcess(command)
	stderr := &cappedBuffer{limit: maxStderrBytes}
	command.Stderr = stderr
	if err := command.Start(); err != nil {
		return 0, fmt.Errorf("start Pinterest FFmpeg section processor: %w", err)
	}

	scratchLimit := maxSectionScratchBytes
	outputLimit := maxSectionOutputBytes
	if preview {
		scratchLimit = maxPreviewScratchBytes
		outputLimit = maxPreviewBytes
	}
	waitErr := waitForProcessWithDirectoryLimit(ctx, command, tmpDir, scratchLimit)
	if waitErr != nil {
		if errors.Is(waitErr, errSectionSizeLimit) {
			return 0, waitErr
		}
		diagnostic := sanitizeProcessDiagnostic(stderr.String(), 2048)
		if diagnostic != "" {
			return 0, fmt.Errorf("Pinterest FFmpeg section processing failed: %w: %s", waitErr, diagnostic)
		}
		return 0, fmt.Errorf("Pinterest FFmpeg section processing failed: %w (no FFmpeg diagnostic output)", waitErr)
	}

	info, err := os.Stat(outputPath)
	if err != nil {
		return 0, fmt.Errorf("Pinterest FFmpeg produced no fragment: %w", err)
	}
	outputSize := info.Size()
	if !info.Mode().IsRegular() || outputSize <= 0 || outputSize > outputLimit {
		return 0, errSectionSizeLimit
	}
	file, err := os.Open(outputPath)
	if err != nil {
		return 0, fmt.Errorf("open Pinterest fragment: %w", err)
	}
	defer file.Close()

	if headerWriter, ok := destination.(interface{ Header() http.Header }); ok {
		headers := headerWriter.Header()
		headers.Set("Content-Length", strconv.FormatInt(outputSize, 10))
		if audioOnly {
			headers.Set("Content-Type", "audio/mpeg")
			headers.Set("Content-Disposition", `attachment; filename="simpleloader-fragment.mp3"`)
		} else {
			headers.Set("Content-Type", "video/mp4")
			headers.Set("Content-Disposition", `attachment; filename="simpleloader-fragment.mp4"`)
		}
	}
	writer := &maxBytesWriter{writer: destination, limit: outputLimit}
	written, copyErr := io.Copy(writer, file)
	if copyErr != nil {
		return written, fmt.Errorf("stream Pinterest fragment: %w", copyErr)
	}
	if writer.exceeded {
		return written, errSectionSizeLimit
	}
	return written, nil
}

func waitForProcessWithDirectoryLimit(ctx context.Context, command *exec.Cmd, directory string, limit int64) error {
	waitResult := make(chan error, 1)
	go func() { waitResult <- command.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-waitResult:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		case <-ctx.Done():
			killDownloaderProcess(command)
			<-waitResult
			return ctx.Err()
		case <-ticker.C:
			size, err := directorySize(directory)
			if err != nil {
				killDownloaderProcess(command)
				<-waitResult
				return fmt.Errorf("inspect section scratch directory: %w", err)
			}
			if size > limit {
				killDownloaderProcess(command)
				<-waitResult
				return errSectionSizeLimit
			}
		}
	}
}

func directorySize(directory string) (int64, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

func findSingleSectionOutput(directory string) (string, int64, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return "", 0, fmt.Errorf("read section output directory: %w", err)
	}
	var outputPath string
	var outputSize int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.Contains(name, ".part") || strings.Contains(name, ".temp") || strings.HasSuffix(name, ".ytdl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return "", 0, fmt.Errorf("inspect section output: %w", err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if outputPath != "" {
			return "", 0, errors.New("section downloader produced multiple output files")
		}
		outputPath = filepath.Join(directory, name)
		outputSize = info.Size()
	}
	if outputPath == "" {
		return "", 0, errors.New("section downloader produced no output file")
	}
	return outputPath, outputSize, nil
}

func transcodeSectionFile(ctx context.Context, inputPath string, environment []string, outputLimit int64, expectedDuration float64, destination io.Writer) (int64, error) {
	// The intermediate MP4 is a regular, seekable file. Pass its path to
	// FFmpeg rather than wrapping it in pipe:0: MP4 demuxing may need seeking
	// to read metadata stored near the end of the file.
	//
	// Also create the complete MP3 in the same bounded tmpfs directory before
	// committing an HTTP response. Streaming FFmpeg stdout directly to the
	// client can commit HTTP 200 after only an MP3 header/frame, even if the
	// transcoder subsequently fails.
	tmpDir := filepath.Dir(inputPath)
	outputPath := filepath.Join(tmpDir, "transcoded-audio.mp3")
	transcoder := newAudioFileTranscoder(ctx, inputPath, outputPath, environment)
	prepareDownloaderProcess(transcoder)
	stderr := &cappedBuffer{limit: maxStderrBytes}
	transcoder.Stderr = stderr
	if err := transcoder.Start(); err != nil {
		return 0, fmt.Errorf("start MP3 transcoder: %w", err)
	}

	if err := waitForProcessWithDirectoryLimit(ctx, transcoder, tmpDir, maxSectionScratchBytes); err != nil {
		if errors.Is(err, errSectionSizeLimit) {
			return 0, err
		}
		return 0, fmt.Errorf("MP3 transcoder failed%s", processFailureDetail("ffmpeg", err, stderr))
	}

	info, err := os.Stat(outputPath)
	if err != nil {
		return 0, fmt.Errorf("MP3 transcoder produced no output: %w%s", err, processFailureDetail("ffmpeg", nil, stderr))
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > outputLimit {
		return 0, errSectionSizeLimit
	}
	if err := validateMP3Artifact(ctx, outputPath, expectedDuration, environment); err != nil {
		return 0, fmt.Errorf("MP3 output validation failed: %w", err)
	}

	file, err := os.Open(outputPath)
	if err != nil {
		return 0, fmt.Errorf("open transcoded MP3: %w", err)
	}
	defer file.Close()

	if headerWriter, ok := destination.(interface{ Header() http.Header }); ok {
		headers := headerWriter.Header()
		headers.Set("Content-Type", "audio/mpeg")
		headers.Set("Content-Disposition", `attachment; filename="simpleloader-fragment.mp3"`)
		headers.Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	}
	writer := &maxBytesWriter{writer: destination, limit: outputLimit}
	written, copyErr := io.Copy(writer, file)
	if copyErr != nil {
		return written, fmt.Errorf("stream transcoded MP3: %w", copyErr)
	}
	if writer.exceeded {
		return written, errSectionSizeLimit
	}
	return written, nil
}

func newAudioFileTranscoder(ctx context.Context, inputPath, outputPath string, environment []string) *exec.Cmd {
	command := exec.CommandContext(ctx,
		"/usr/bin/ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-nostdin",
		"-y",
		"-i", inputPath,
		"-map", "0:a:0",
		"-vn",
		"-codec:a", "libmp3lame",
		"-q:a", "2",
		"-f", "mp3",
		outputPath,
	)
	command.Env = append([]string(nil), environment...)
	return command
}

type mp3ProbeResult struct {
	Streams []struct {
		CodecName string `json:"codec_name"`
		CodecType string `json:"codec_type"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func validateMP3Artifact(ctx context.Context, path string, expectedDuration float64, environment []string) error {
	probe := exec.CommandContext(ctx,
		"/usr/bin/ffprobe",
		"-v", "error",
		"-select_streams", "a:0",
		"-show_entries", "stream=codec_name,codec_type:format=duration",
		"-of", "json",
		path,
	)
	probe.Env = append([]string(nil), environment...)
	output, err := probe.CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffprobe failed: %w: %s", err, sanitizeProcessDiagnostic(string(output), 1024))
	}

	var result mp3ProbeResult
	if err := json.Unmarshal(output, &result); err != nil {
		return fmt.Errorf("decode ffprobe output: %w", err)
	}
	if len(result.Streams) != 1 || result.Streams[0].CodecType != "audio" || result.Streams[0].CodecName != "mp3" {
		return errors.New("output does not contain a valid MP3 audio stream")
	}
	actualDuration, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil || actualDuration <= 0 {
		return errors.New("output has no valid audio duration")
	}
	// MP3 encoder delay/padding and section boundaries can shift the reported
	// duration slightly. Keep the tolerance small for short clips while
	// allowing up to two seconds for long sections.
	tolerance := expectedDuration * 0.05
	if tolerance > 2 {
		tolerance = 2
	}
	if actualDuration+tolerance < expectedDuration {
		return fmt.Errorf("output duration %.3fs is shorter than requested %.3fs", actualDuration, expectedDuration)
	}
	return nil
}
