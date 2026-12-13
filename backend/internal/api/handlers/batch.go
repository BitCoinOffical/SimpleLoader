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
			c.JSON(http.StatusBadRequest, gin.H{"error": "Проверь время начала и конца одного из фрагментов. Максимальная длина — 30 минут."})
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

		if h.streamer == nil {
			failures = append(failures, fmt.Sprintf("%s: обработчик скачивания недоступен", name))
			continue
		}
		var written int64
		var streamErr error
		if item.Section != nil {
			if h.sectionStreamer == nil {
				streamErr = errors.New("section downloader is unavailable")
			} else {
				written, streamErr = h.sectionStreamer(ctx, item.URL, item.FormatID, item.Audio, item.Section, false, entry)
			}
		} else {
			written, streamErr = h.streamer(ctx, item.URL, item.FormatID, item.Audio, entry)
		}
		if streamErr != nil {
			failures = append(failures, fmt.Sprintf("%s: загрузка завершилась с ошибкой; файл может быть неполным", name))
			if h.logger != nil {
				h.logger.Warn("Batch media item failed", zap.Int("item", index+1), zap.Int64("bytes_written", written), zap.Bool("request_cancelled", ctx.Err() != nil))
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

func newSectionDownloadCommand(proxyURL, formatID string, audioOnly bool, section *mediaSection, preview bool, outputTemplate string) *ytdlp.Command {
	command := newDownloader(proxyURL).Output(outputTemplate)
	if audioOnly {
		command.Format("bestaudio")
	} else if formatID != "" {
		// Prefer the exact selected format when it already contains audio.
		// High-resolution YouTube formats are often video-only, so fall back
		// to muxing the selected video format with the best available audio.
		command.Format(formatID + "[acodec!=none]/" + formatID + "+bestaudio")
	}
	if section != nil {
		command.DownloadSections(sectionArgument(section)).MatchFilters(fmt.Sprintf("is_live!=true&duration>=%.3f", section.End))
	}
	if preview && !audioOnly {
		command.Format("best[height<=480][ext=mp4]/best[height<=480]/best").RecodeVideo("mp4")
	}
	return command
}

func (h *VideoHandler) streamDownloadedMedia(ctx context.Context, videoURL, formatID string, audioOnly bool, destination io.Writer) (int64, error) {
	command := newDownloadCommand(h.proxyURL, formatID, audioOnly)
	raw := command.BuildCommand(ctx, videoURL)
	prepareDownloaderProcess(raw)
	downloadOutput, err := raw.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("create downloader output pipe: %w", err)
	}

	downloaderStderr := &cappedBuffer{limit: maxStderrBytes}
	raw.Stderr = downloaderStderr

	var transcoder *exec.Cmd
	var transcoderStderr *cappedBuffer
	var stream io.Reader = downloadOutput
	if audioOnly {
		command := newAudioTranscoder(ctx, downloadOutput, raw.Env)
		prepareDownloaderProcess(command)
		audioOutput, pipeErr := command.StdoutPipe()
		if pipeErr != nil {
			return 0, fmt.Errorf("create audio output pipe: %w", pipeErr)
		}
		transcoderStderr = &cappedBuffer{limit: maxStderrBytes}
		command.Stderr = transcoderStderr
		transcoder = command
		stream = audioOutput
	}

	if err := raw.Start(); err != nil {
		return 0, fmt.Errorf("start downloader: %w", err)
	}
	if transcoder != nil {
		if err := transcoder.Start(); err != nil {
			killDownloaderProcess(raw)
			_ = raw.Wait()
			return 0, fmt.Errorf("start MP3 transcoder: %w", err)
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
	written, copyErr := io.Copy(limitedWriter, stream)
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

	if copyErr != nil {
		return written, fmt.Errorf("copy media stream: %w", copyErr)
	}
	if limitedWriter.exceeded {
		return written, errors.New("download size limit exceeded")
	}
	if ctx.Err() != nil {
		return written, ctx.Err()
	}
	if transcodeErr != nil {
		return written, fmt.Errorf("MP3 transcoder failed (stderr bytes: %d): %w", transcoderStderr.Len(), transcodeErr)
	}
	if waitErr != nil {
		return written, fmt.Errorf("downloader failed (stderr bytes: %d): %w", downloaderStderr.Len(), waitErr)
	}
	return written, nil
}

func (h *VideoHandler) streamDownloadedSection(ctx context.Context, videoURL, formatID string, audioOnly bool, section *mediaSection, preview bool, destination io.Writer) (int64, error) {
	if section == nil {
		return h.streamDownloadedMedia(ctx, videoURL, formatID, audioOnly, destination)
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
	command := newSectionDownloadCommand(h.proxyURL, formatID, audioOnly, section, preview, outputTemplate)
	raw := command.BuildCommand(ctx, videoURL)
	prepareDownloaderProcess(raw)
	stderr := &cappedBuffer{limit: maxStderrBytes}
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
		return 0, fmt.Errorf("section downloader failed (stderr bytes: %d): %w", stderr.Len(), waitErr)
	}

	outputPath, outputSize, err := findSingleSectionOutput(tmpDir)
	if err != nil {
		return 0, err
	}
	if outputSize <= 0 || outputSize > outputLimit {
		return 0, errSectionSizeLimit
	}

	if audioOnly {
		return transcodeSectionFile(ctx, outputPath, raw.Env, outputLimit, destination)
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

func transcodeSectionFile(ctx context.Context, inputPath string, environment []string, outputLimit int64, destination io.Writer) (int64, error) {
	input, err := os.Open(inputPath)
	if err != nil {
		return 0, fmt.Errorf("open audio section: %w", err)
	}
	defer input.Close()

	transcoder := newAudioTranscoder(ctx, input, environment)
	prepareDownloaderProcess(transcoder)
	stdout, err := transcoder.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("create MP3 output pipe: %w", err)
	}
	stderr := &cappedBuffer{limit: maxStderrBytes}
	transcoder.Stderr = stderr
	if err := transcoder.Start(); err != nil {
		return 0, fmt.Errorf("start MP3 transcoder: %w", err)
	}

	processFinished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killDownloaderProcess(transcoder)
		case <-processFinished:
		}
	}()
	writer := &maxBytesWriter{writer: destination, limit: outputLimit}
	written, copyErr := io.Copy(writer, stdout)
	if copyErr != nil || writer.exceeded || ctx.Err() != nil {
		killDownloaderProcess(transcoder)
	}
	waitErr := transcoder.Wait()
	close(processFinished)
	if writer.exceeded {
		return written, errSectionSizeLimit
	}
	if copyErr != nil {
		return written, fmt.Errorf("copy MP3 section: %w", copyErr)
	}
	if ctx.Err() != nil {
		return written, ctx.Err()
	}
	if waitErr != nil {
		return written, fmt.Errorf("MP3 transcoder failed (stderr bytes: %d): %w", stderr.Len(), waitErr)
	}
	return written, nil
}
