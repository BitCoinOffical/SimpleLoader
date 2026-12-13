package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/BitCoinOffical/SimpleLoader/internal/domain/models"
	"github.com/gin-gonic/gin"
	"github.com/lrstanley/go-ytdlp"
	"go.uber.org/zap"
)

const (
	infoTimeout             = 45 * time.Second
	downloadTimeout         = 20 * time.Minute
	fragmentDownloadTimeout = 45 * time.Minute
	previewTimeout          = 3 * time.Minute
	maxDownloadBytes        = int64(1 << 30)
	maxPreviewBytes         = int64(24 << 20)
	maxFormatsInReply       = 100
	maxInfoBytes            = int64(4 << 20)
	maxStderrBytes          = 16 << 10
	maxFragmentDuration     = 30 * 60.0
	maxVideoPosition        = 24 * 60 * 60.0
	previewDuration         = 30.0
)

var formatIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type mediaStreamer func(context.Context, string, string, bool, io.Writer) (int64, error)
type sectionMediaStreamer func(context.Context, string, string, bool, *mediaSection, bool, io.Writer) (int64, error)

type mediaSection struct {
	Start float64
	End   float64
}

type VideoHandler struct {
	logger          *zap.Logger
	proxyURL        string
	streamer        mediaStreamer
	sectionStreamer sectionMediaStreamer
}

func NewVideoHandler(logger *zap.Logger, proxyURL string) *VideoHandler {
	handler := &VideoHandler{logger: logger, proxyURL: proxyURL}
	handler.streamer = handler.streamDownloadedMedia
	handler.sectionStreamer = handler.streamDownloadedSection
	return handler
}

type rawFormatMetadata struct {
	FormatID       string  `json:"format_id"`
	Height         float64 `json:"height"`
	Width          float64 `json:"width"`
	FPS            float64 `json:"fps"`
	Ext            string  `json:"ext"`
	VCodec         string  `json:"vcodec"`
	ACodec         string  `json:"acodec"`
	FileSize       int64   `json:"filesize"`
	FileSizeApprox int64   `json:"filesize_approx"`
	TBR            float64 `json:"tbr"`
	FormatNote     string  `json:"format_note"`
	Resolution     string  `json:"resolution"`
}

func enrichVideoFormats(video *models.Video, rawFormats []rawFormatMetadata) {
	if video == nil || len(video.Formats) == 0 || len(rawFormats) == 0 {
		return
	}
	byID := make(map[string]rawFormatMetadata, len(rawFormats))
	for _, raw := range rawFormats {
		if raw.FormatID != "" {
			byID[raw.FormatID] = raw
		}
	}
	for _, format := range video.Formats {
		if format == nil || format.FormatID == nil {
			continue
		}
		raw, ok := byID[*format.FormatID]
		if !ok {
			continue
		}
		format.Width = floatPointer(raw.Width)
		format.FPS = floatPointer(raw.FPS)
		format.Ext = stringPointer(raw.Ext)
		format.VCodec = stringPointer(raw.VCodec)
		format.ACodec = stringPointer(raw.ACodec)
		format.FileSize = int64Pointer(raw.FileSize)
		format.FileSizeApprox = int64Pointer(raw.FileSizeApprox)
		format.TBR = floatPointer(raw.TBR)
		format.FormatNote = stringPointer(raw.FormatNote)
		format.Resolution = stringPointer(raw.Resolution)
	}
}

func floatPointer(value float64) *float64 {
	if value == 0 {
		return nil
	}
	return &value
}

func int64Pointer(value int64) *int64 {
	if value == 0 {
		return nil
	}
	return &value
}

func stringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (h *VideoHandler) GetInfoVideo(c *gin.Context) {
	videoURL, ok := singleQueryValue(c, "url")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Добавьте одну корректную ссылку на видео."})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), infoTimeout)
	defer cancel()

	if !h.validateSourceURL(c, videoURL) {
		return
	}

	cmd := newDownloader(h.proxyURL).DumpJSON().BuildCommand(ctx, videoURL)
	prepareDownloaderProcess(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.logger.Error("Failed to create metadata output pipe")
		c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, что-то сломалось. Не удалось получить информацию о видео. Попробуйте позже."})
		return
	}

	stderr := &cappedBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		h.logger.Warn("Metadata process failed to start")
		c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, что-то сломалось. Не удалось получить информацию о видео. Попробуйте позже."})
		return
	}

	processFinished := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killDownloaderProcess(cmd)
		case <-processFinished:
		}
	}()

	output, exceeded, readErr := readCapped(stdout, maxInfoBytes)
	if exceeded || readErr != nil || ctx.Err() != nil {
		killDownloaderProcess(cmd)
	}
	waitErr := cmd.Wait()
	close(processFinished)
	if exceeded || readErr != nil || waitErr != nil || ctx.Err() != nil {
		h.logger.Warn("Video metadata extraction failed",
			zap.Bool("size_limit_exceeded", exceeded),
			zap.Bool("read_failed", readErr != nil),
			zap.Bool("process_failed", waitErr != nil),
			zap.Int("stderr_bytes", stderr.Len()),
		)
		c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, что-то сломалось. Не удалось получить информацию о видео. Попробуйте позже."})
		return
	}

	var info ytdlp.ExtractedInfo
	if err := json.Unmarshal(output, &info); err != nil || info.Title == nil {
		h.logger.Warn("Video metadata output was invalid", zap.Bool("decode_failed", err != nil))
		c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, что-то сломалось. Не удалось получить информацию о видео. Попробуйте позже."})
		return
	}

	video := videoFromInfo(&info)
	var metadata struct {
		Formats []rawFormatMetadata `json:"formats"`
	}
	if err := json.Unmarshal(output, &metadata); err == nil {
		enrichVideoFormats(&video, metadata.Formats)
	}
	c.JSON(http.StatusOK, video)
}

func videoFromInfo(info *ytdlp.ExtractedInfo) models.Video {
	if info == nil {
		return models.Video{}
	}

	video := models.Video{
		Title:     info.Title,
		Thumbnail: info.Thumbnail,
		Duration:  info.Duration,
		IsLive:    info.IsLive,
	}
	if info.ExtractedFormat != nil {
		video.FPS = info.ExtractedFormat.FPS
		video.FileSize = info.ExtractedFormat.FileSize
	}

	count := len(info.Formats)
	if count > maxFormatsInReply {
		count = maxFormatsInReply
	}
	video.Formats = make([]*models.Formats, 0, count)
	for _, format := range info.Formats[:count] {
		if format == nil {
			continue
		}
		video.Formats = append(video.Formats, &models.Formats{
			FormatID: format.FormatID,
			Height:   format.Height,
		})
	}

	return video
}

func (h *VideoHandler) DownloadFile(c *gin.Context) {
	videoURL, ok := singleQueryValue(c, "url")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Добавьте одну корректную ссылку на видео."})
		return
	}

	section, sectionOK := parseSectionQuery(c)
	if !sectionOK {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Проверь время начала и конца фрагмента. Максимальная длина — 30 минут."})
		return
	}

	formatID, ok := optionalSingleQueryValue(c, "format_id")
	if !ok || (formatID != "" && !formatIDPattern.MatchString(formatID)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный вариант качества видео."})
		return
	}

	mode, ok := optionalSingleQueryValue(c, "mode")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный режим загрузки."})
		return
	}
	audioOnly, ok := parseDownloadMode(mode)
	if !ok || (audioOnly && formatID != "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Для аудио выберите режим MP3 без отдельного качества видео."})
		return
	}
	ext, ok := optionalSingleQueryValue(c, "ext")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный формат файла."})
		return
	}
	if audioOnly {
		ext = "mp3"
	} else {
		ext = normalizeVideoExtension(ext)
	}
	if !h.validateSourceURL(c, videoURL) {
		return
	}

	timeout := downloadTimeout
	if section != nil {
		timeout = fragmentDownloadTimeout
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()

	if audioOnly {
		c.Header("Content-Type", "audio/mpeg")
		if section != nil {
			c.Header("Content-Disposition", `attachment; filename="simpleloader-fragment.mp3"`)
		} else {
			c.Header("Content-Disposition", `attachment; filename="simpleloader-audio.mp3"`)
		}
		c.Header("X-SimpleLoader-Media-Mode", "audio")
	} else {
		c.Header("Content-Type", "application/octet-stream")
		if section != nil {
			c.Header("Content-Disposition", `attachment; filename="simpleloader-fragment.`+ext+`"`)
		} else {
			c.Header("Content-Disposition", `attachment; filename="simpleloader-video.`+ext+`"`)
		}
		c.Header("X-SimpleLoader-Media-Mode", "video")
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")

	var written int64
	var err error
	if section != nil {
		if h.sectionStreamer == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Обрезка временно недоступна. Попробуй позже."})
			return
		}
		written, err = h.sectionStreamer(ctx, videoURL, formatID, audioOnly, section, false, c.Writer)
		if err != nil && !c.Writer.Written() {
			c.Writer.Header().Del("Content-Disposition")
			c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
			if errors.Is(err, errSectionSizeLimit) {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Выбранный фрагмент слишком большой для обработки на сервере. Уменьши его длину или выбери более низкое качество."})
			} else {
				c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, не удалось подготовить фрагмент. Попробуй другой отрывок или повтори позже."})
			}
			return
		}
		if err != nil && h.logger != nil {
			h.logger.Warn("Fragment stream did not complete successfully", zap.Int64("bytes_written", written), zap.Bool("request_cancelled", ctx.Err() != nil))
		}
		return
	}
	c.Status(http.StatusOK)
	if section == nil {
		if h.streamer == nil {
			h.logger.Error("Media stream function is unavailable")
			return
		}
		written, err = h.streamer(ctx, videoURL, formatID, audioOnly, c.Writer)
	}
	if err != nil {
		h.logger.Warn("Media stream did not complete successfully",
			zap.Int64("bytes_written", written),
			zap.Bool("request_cancelled", ctx.Err() != nil),
		)
	}
}

func (h *VideoHandler) PreviewFragment(c *gin.Context) {
	videoURL, ok := singleQueryValue(c, "url")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Добавьте одну корректную ссылку на видео."})
		return
	}
	section, ok := parseSectionQuery(c)
	if !ok || section == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Укажи начало и конец фрагмента для предпросмотра."})
		return
	}
	mode, ok := optionalSingleQueryValue(c, "mode")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный режим предпросмотра."})
		return
	}
	audioOnly, ok := parseDownloadMode(mode)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный режим предпросмотра."})
		return
	}
	if !h.validateSourceURL(c, videoURL) {
		return
	}
	if h.sectionStreamer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Предпросмотр временно недоступен. Попробуй позже."})
		return
	}

	previewSection := *section
	if previewSection.End-previewSection.Start > previewDuration {
		previewSection.End = previewSection.Start + previewDuration
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), previewTimeout)
	defer cancel()

	var preview bytes.Buffer
	written, err := h.sectionStreamer(ctx, videoURL, "", audioOnly, &previewSection, true, &preview)
	if err != nil || ctx.Err() != nil {
		if h.logger != nil {
			h.logger.Warn("Fragment preview did not complete",
				zap.Int64("bytes_written", written),
				zap.Bool("request_cancelled", ctx.Err() != nil),
			)
		}
		if errors.Is(err, errSectionSizeLimit) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "Предпросмотр слишком большой. Попробуй более короткий фрагмент."})
		} else {
			c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, не удалось подготовить предпросмотр. Попробуй другой фрагмент или повтори позже."})
		}
		return
	}

	if audioOnly {
		c.Header("Content-Type", "audio/mpeg")
		c.Header("Content-Disposition", `inline; filename="simpleloader-preview.mp3"`)
	} else {
		c.Header("Content-Type", "video/mp4")
		c.Header("Content-Disposition", `inline; filename="simpleloader-preview.mp4"`)
	}
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Length", strconv.Itoa(preview.Len()))
	c.Data(http.StatusOK, c.Writer.Header().Get("Content-Type"), preview.Bytes())
}

func parseSectionQuery(c *gin.Context) (*mediaSection, bool) {
	startRaw, startOK := optionalSingleQueryValue(c, "start")
	endRaw, endOK := optionalSingleQueryValue(c, "end")
	if !startOK || !endOK {
		return nil, false
	}
	if startRaw == "" && endRaw == "" {
		return nil, true
	}
	if startRaw == "" || endRaw == "" {
		return nil, false
	}
	start, err := strconv.ParseFloat(startRaw, 64)
	if err != nil {
		return nil, false
	}
	end, err := strconv.ParseFloat(endRaw, 64)
	if err != nil {
		return nil, false
	}
	section, ok := validateMediaSection(start, end)
	return section, ok
}

func validateMediaSection(start, end float64) (*mediaSection, bool) {
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(end) || math.IsInf(end, 0) {
		return nil, false
	}
	if start < 0 || end <= start || end > maxVideoPosition || end-start < 1 || end-start > maxFragmentDuration {
		return nil, false
	}
	return &mediaSection{Start: math.Round(start*1000) / 1000, End: math.Round(end*1000) / 1000}, true
}

func sectionArgument(section *mediaSection) string {
	if section == nil {
		return ""
	}
	return "*" + formatSectionTimestamp(section.Start) + "-" + formatSectionTimestamp(section.End)
}

func formatSectionTimestamp(seconds float64) string {
	hours := int64(seconds / 3600)
	minutes := int64(math.Mod(seconds, 3600) / 60)
	remaining := math.Mod(seconds, 60)
	return fmt.Sprintf("%02d:%02d:%06.3f", hours, minutes, remaining)
}

func (h *VideoHandler) validateSourceURL(c *gin.Context, videoURL string) bool {
	if _, err := validators.ParseAllowedURL(videoURL); err != nil {
		h.logger.Warn("Rejected source URL")
		c.JSON(http.StatusBadRequest, gin.H{"error": "Эта ссылка не поддерживается или указана неверно."})
		return false
	}
	return true
}

func parseDownloadMode(value string) (bool, bool) {
	switch value {
	case "", "video":
		return false, true
	case "audio":
		return true, true
	default:
		return false, false
	}
}

func newDownloadCommand(proxyURL, formatID string, audioOnly bool) *ytdlp.Command {
	command := newDownloader(proxyURL).Output("-")
	if audioOnly {
		return command.Format("bestaudio")
	}
	if formatID != "" {
		command.Format(formatID)
	}
	return command
}

func newAudioTranscoder(ctx context.Context, input io.Reader, environment []string) *exec.Cmd {
	command := exec.CommandContext(ctx,
		"/usr/bin/ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-i", "pipe:0",
		"-map", "0:a:0",
		"-vn",
		"-codec:a", "libmp3lame",
		"-q:a", "2",
		"-f", "mp3",
		"pipe:1",
	)
	command.Stdin = input
	command.Env = append([]string(nil), environment...)
	return command
}

func newDownloader(proxyURL string) *ytdlp.Command {
	return ytdlp.New().
		IgnoreConfig().
		NoPluginDirs().
		NoRemoteComponents().
		NoUpdate().
		NoExec().
		NoExecBeforeDownload().
		Proxy(proxyURL).
		SocketTimeout(15).
		ConcurrentFragments(1).
		NoPlaylist().
		HLSPreferNative().
		NoCacheDir().
		NoPart().
		NoColors().
		Quiet().
		SetEnvVarInherit(false).
		SetEnvVar("PATH", "/usr/local/bin:/usr/bin:/bin").
		SetEnvVar("HOME", "/home/app").
		SetEnvVar("XDG_CACHE_HOME", "/tmp/yt-dlp-cache").
		SetEnvVar("TMPDIR", "/tmp").
		SetEnvVar("HTTP_PROXY", proxyURL).
		SetEnvVar("HTTPS_PROXY", proxyURL).
		SetEnvVar("ALL_PROXY", proxyURL).
		SetEnvVar("http_proxy", proxyURL).
		SetEnvVar("https_proxy", proxyURL).
		SetEnvVar("all_proxy", proxyURL)
}

func singleQueryValue(c *gin.Context, key string) (string, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return "", false
	}
	values, exists := query[key]
	if !exists || len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func optionalSingleQueryValue(c *gin.Context, key string) (string, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		return "", false
	}
	values, exists := query[key]
	if !exists {
		return "", true
	}
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func readCapped(reader io.Reader, limit int64) ([]byte, bool, error) {
	if reader == nil || limit < 1 {
		return nil, false, io.ErrShortBuffer
	}
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if int64(len(data)) > limit {
		return data[:limit], true, nil
	}
	return data, false, err
}

type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(value []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	originalLength := len(value)
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(value) > remaining {
			value = value[:remaining]
		}
		_, _ = b.buf.Write(value)
	}
	return originalLength, nil
}

func (b *cappedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type maxBytesWriter struct {
	writer   io.Writer
	limit    int64
	written  int64
	exceeded bool
}

func (w *maxBytesWriter) Write(value []byte) (int, error) {
	if w.written >= w.limit {
		w.exceeded = true
		return 0, io.ErrShortWrite
	}

	remaining := w.limit - w.written
	if int64(len(value)) > remaining {
		value = value[:remaining]
		w.exceeded = true
	}

	n, err := w.writer.Write(value)
	w.written += int64(n)
	if err != nil {
		return n, err
	}
	if w.exceeded {
		return n, io.ErrShortWrite
	}
	return n, nil
}
