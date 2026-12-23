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
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/BitCoinOffical/SimpleLoader/internal/domain/models"
	"github.com/gin-gonic/gin"
	"github.com/lrstanley/go-ytdlp"
	"go.uber.org/zap"
)

const (
	infoTimeout             = 45 * time.Second
	downloadTimeout         = 140 * time.Minute
	fragmentDownloadTimeout = 45 * time.Minute
	// A streamed fragment has no length limit, so its time limit is the same
	// as for a batch archive and stays below the HTTP server write timeout.
	sectionStreamTimeout = 140 * time.Minute
	previewTimeout       = 3 * time.Minute
	maxDownloadBytes     = int64(8 << 30)
	maxPreviewBytes      = int64(24 << 20)
	maxFormatsInReply    = 100
	maxInfoBytes         = int64(4 << 20)
	maxStderrBytes       = 16 << 10
	// Twitch keeps recordings of up to 48 hours.
	maxVideoPosition = 48 * 60 * 60.0
	// Fragments up to these lengths are first assembled in the RAM-backed
	// scratch directory, which yields a regular seekable file with a known
	// size. Anything longer is streamed and never touches the scratch space.
	preparedAudioSectionSeconds = 60 * 60.0
	preparedVideoSectionSeconds = 10 * 60.0
	previewDuration             = 30.0
)

var formatIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type mediaStreamer func(context.Context, string, string, bool, io.Writer) (int64, error)
type sectionMediaStreamer func(context.Context, string, string, bool, *mediaSection, bool, io.Writer) (int64, error)

type liveSectionStreamer func(context.Context, string, string, bool, *mediaSection, io.Writer) (int64, error)

type mediaSection struct {
	Start float64
	End   float64
}

type VideoHandler struct {
	wd              wdCache
	shares          shareLinks
	directMedia     directLinks
	tikTok          tikTokLinks
	logger          *zap.Logger
	proxyURL        string
	pinterest       *pinterestExtractor
	streamer        mediaStreamer
	sectionStreamer sectionMediaStreamer
	liveSection     liveSectionStreamer
}

func NewVideoHandler(logger *zap.Logger, proxyURL string) *VideoHandler {
	handler := &VideoHandler{logger: logger, proxyURL: proxyURL, pinterest: newPinterestExtractor(proxyURL)}
	handler.shares.client = newShareClient(proxyURL)
	handler.streamer = handler.streamDownloadedMedia
	handler.sectionStreamer = handler.streamDownloadedSection
	handler.liveSection = handler.streamSectionLive
	return handler
}

type rawFormatMetadata struct {
	Protocol       string          `json:"protocol"`
	DRM            json.RawMessage `json:"has_drm"`
	URL            string          `json:"url"`
	FormatID       string          `json:"format_id"`
	Height         float64         `json:"height"`
	Width          float64         `json:"width"`
	FPS            float64         `json:"fps"`
	Ext            string          `json:"ext"`
	VCodec         string          `json:"vcodec"`
	ACodec         string          `json:"acodec"`
	FileSize       int64           `json:"filesize"`
	FileSizeApprox int64           `json:"filesize_approx"`
	TBR            float64         `json:"tbr"`
	FormatNote     string          `json:"format_note"`
	Resolution     string          `json:"resolution"`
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

	ctx, cancel := context.WithTimeout(clientContext(c), infoTimeout)
	defer cancel()

	videoURL, ok = h.normalizeSourceURL(c, videoURL)
	if !ok {
		return
	}

	if isPinterestURL(videoURL) {
		pin, err := h.pinterest.extract(ctx, videoURL)
		if err != nil {
			h.logger.Warn("Pinterest metadata extraction failed", zap.Error(err))
			c.JSON(http.StatusBadGateway, gin.H{"error": "Не удалось получить публичные данные этого пина. Возможно, публикация недоступна без входа или Pinterest временно ограничил запросы."})
			return
		}
		c.JSON(http.StatusOK, pinterestVideoModel(pin))
		return
	}

	key := wdKey(videoURL)
	if entry := h.wd.get(key); entry != nil {
		c.JSON(http.StatusOK, entry.info)
		return
	}
	lookup := newDownloader(h.proxyURL).DumpJSON()
	vk, tiktok := validators.IsVK(videoURL), isTikTok(videoURL)
	if tiktok || vk || siteOf(videoURL) != "" {
		lookup.SocketTimeout(25)
	}
	var output []byte
	for attempt := 0; ; attempt++ {
		var exceeded bool
		var readErr error
		cmd := lookup.BuildCommand(ctx, h.tikTok.resolve(videoURL, time.Now()))
		if tiktok {
			tikTokCommand(cmd, "info")
		}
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

		output, exceeded, readErr = readCapped(stdout, maxInfoBytes)
		if exceeded || readErr != nil || ctx.Err() != nil {
			killDownloaderProcess(cmd)
		}
		waitErr := cmd.Wait()
		close(processFinished)
		if !exceeded && readErr == nil && waitErr == nil && ctx.Err() == nil {
			break
		}
		if key != "" && waitErr != nil && !exceeded && readErr == nil && ctx.Err() == nil &&
			(strings.Contains(stderr.String(), "SL_YOUTUBE_FAILURE") || strings.Contains(stderr.String(), "SL_YOUTUBE_LOGIN") || strings.Contains(strings.ToLower(stderr.String()), "sign in to confirm")) {
			if entry, err := h.wdInfo(ctx, key); err == nil {
				c.JSON(http.StatusOK, entry.info)
				return
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Резервный сервис YouTube временно недоступен."})
			return
		}
		if waitErr != nil && sessionDenied(stderr.String()) {
			sessionError(c)
			return
		}
		if siteOf(videoURL) == "rutube" && waitErr != nil && ctx.Err() == nil && strings.Contains(strings.ToLower(stderr.String()), "http error 404") {
			c.Set("event_reason", "upstream")
			c.JSON(http.StatusNotFound, gin.H{"code": "rutube_unavailable", "error": "RUTUBE не предоставил видео. Запись могла быть удалена или недоступна в регионе сервера."})
			return
		}
		if siteOf(videoURL) == "rutube" && waitErr != nil && ctx.Err() == nil && rutubeDenied(stderr.String()) {
			c.Set("event_reason", "denied")
			c.JSON(http.StatusForbidden, gin.H{"code": "rutube_access_denied", "error": "RUTUBE не предоставил доступ к ролику. Проверь, открывается ли он без входа, или попробуй позже."})
			return
		}
		if vk && waitErr != nil && ctx.Err() == nil && vkAccessDenied(stderr.String()) {
			c.Set("event_reason", "denied")
			h.logger.Warn("VK metadata request denied", zap.String("cause", "vk_access_denied"))
			c.JSON(http.StatusBadGateway, gin.H{"code": "vk_access_denied", "error": vkAccessMessage})
			return
		}
		if ctx.Value(clientAttemptKey{}) == nil && attempt == 0 && waitErr != nil && !exceeded && readErr == nil && ctx.Err() == nil && (vk || tiktok) && metadataNetworkFailure(stderr.String()) {
			h.logger.Warn("Retrying metadata within the original deadline", zap.Bool("vk", vk), zap.Bool("tiktok", tiktok))
			continue
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			c.Set("event_reason", "timeout")
		}
		fields := []zap.Field{
			zap.Bool("size_limit_exceeded", exceeded),
			zap.Bool("tiktok", tiktok), zap.Bool("vk", vk),
			zap.Bool("read_failed", readErr != nil),
			zap.Bool("process_failed", waitErr != nil),
			zap.Int("stderr_bytes", stderr.Len()),
			zap.Int("stdout_bytes", len(output)),
			zap.Bool("request_cancelled_or_timed_out", ctx.Err() != nil),
		}
		if h.logger.Core().Enabled(zap.DebugLevel) {
			if waitErr != nil {
				fields = append(fields, zap.Error(waitErr))
			}
			if readErr != nil {
				fields = append(fields, zap.NamedError("stdout_read_error", readErr))
			}
			if ctx.Err() != nil {
				fields = append(fields, zap.NamedError("context_error", ctx.Err()))
			}
			if diagnostic := sanitizeProcessDiagnostic(stderr.String(), 4096); diagnostic != "" {
				fields = append(fields, zap.String("yt_dlp_stderr", diagnostic))
			}
			h.logger.Debug("Video metadata extraction diagnostics", fields...)
		} else {
			h.logger.Warn("Video metadata extraction failed", fields...)
		}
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
		Previews   []string            `json:"sl_previews"`
		Photos     int                 `json:"sl_photos"`
		Audio      bool                `json:"sl_audio"`
		ID         string              `json:"id"`
		WebpageURL string              `json:"webpage_url"`
		Formats    []rawFormatMetadata `json:"formats"`
	}
	if err := json.Unmarshal(output, &metadata); err == nil {
		enrichVideoFormats(&video, metadata.Formats)
		if siteOf(videoURL) == "instagram" && (video.Duration == nil || *video.Duration <= 0) {
			if d := h.reelDuration(ctx, metadata.Formats); d > 0 {
				video.Duration = &d
			}
		}
		if video.Duration != nil && (video.IsLive == nil || !*video.IsLive) {
			h.directMedia.remember(videoURL, metadata.Formats, *video.Duration)
		}
		h.tikTok.remember(videoURL, metadata.WebpageURL, metadata.ID, time.Now())
		if tiktok && (metadata.Audio || metadata.Photos > 0) {
			c.JSON(http.StatusOK, gin.H{"title": video.Title, "tiktok_photos": metadata.Photos, "tiktok_audio": metadata.Audio, "tiktok_previews": metadata.Previews})
			return
		}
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
		c.JSON(http.StatusBadRequest, gin.H{"error": "Проверь время начала и конца фрагмента: конец должен быть позже начала минимум на секунду."})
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
	if mode == "photos" && section == nil && formatID == "" && isTikTok(videoURL) {
		h.downloadPhotos(c, videoURL)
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
	delivery, ok := optionalSingleQueryValue(c, "delivery")
	if !ok || (delivery != "file" && delivery != "stream" && delivery != "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Некорректный способ передачи файла."})
		return
	}
	videoURL, ok = h.normalizeSourceURL(c, videoURL)
	if !ok {
		return
	}

	// Short fragments are assembled first (regular file, known size); long
	// ones, and any fragment the client asks to stream, go straight from the
	// downloader to the response.
	streamSection := section != nil && h.liveSection != nil &&
		(delivery == "stream" || !sectionFitsScratch(section, audioOnly))

	timeout := downloadTimeout
	if streamSection {
		timeout = sectionStreamTimeout
	} else if section != nil {
		timeout = fragmentDownloadTimeout
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(clientContext(c), timeout)
	defer cancel()

	streamMode := streamSection || (section == nil && delivery == "stream")
	var mediaURL, referer string
	var isPinterestMedia bool
	if !streamMode {
		var resolveErr error
		mediaURL, referer, isPinterestMedia, resolveErr = h.resolvePinterestMedia(ctx, videoURL, formatID)
		if resolveErr != nil {
			h.logger.Warn("Pinterest media resolution failed", zap.Error(resolveErr))
			c.JSON(http.StatusBadGateway, gin.H{"error": "Не удалось получить публичный видеофайл Pinterest. Проверь ссылку или повтори попытку позже."})
			return
		}
	} else if !audioOnly {
		ext = "mp4"
	}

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
	if streamMode {
		if !audioOnly {
			c.Header("Content-Type", "video/mp4")
		}
		written, err = h.streamWebMedia(ctx, videoURL, formatID, audioOnly, section, c.Writer)
		h.finishStream(c, ctx, "Media stream did not complete successfully", err, written, started)
		return
	}
	if section != nil {
		if h.sectionStreamer == nil && !isPinterestMedia {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Обрезка временно недоступна. Попробуй позже."})
			return
		}
		if isPinterestMedia {
			written, err = h.streamDownloadedSectionWithReferer(ctx, mediaURL, "", audioOnly, section, false, referer, c.Writer)
		} else {
			written, err = h.sectionStreamer(ctx, videoURL, formatID, audioOnly, section, false, c.Writer)
		}
		if err != nil && !c.Writer.Written() {
			if h.logger != nil {
				h.logger.Warn("Fragment preparation failed", streamFailureFields(c, ctx, err, written, started)...)
			}
			c.Writer.Header().Del("Content-Disposition")
			c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
			if sessionDenied(err.Error()) {
				sessionError(c)
				return
			}
			if errors.Is(err, errSectionSizeLimit) {
				// The site retries such a request with delivery=stream.
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"code": "fragment_needs_stream", "error": "Фрагмент слишком большой для предварительной сборки на сервере. Его можно скачать потоком."})
			} else {
				c.JSON(http.StatusBadGateway, gin.H{"error": "Ой, не удалось подготовить фрагмент. Попробуй другой отрывок или повтори позже."})
			}
			return
		}
		if err != nil {
			if h.logger != nil {
				h.logger.Warn("Fragment stream did not complete successfully", streamFailureFields(c, ctx, err, written, started)...)
			}
			abortResponse(c)
		}
		return
	}
	if section == nil {
		if h.streamer == nil && !isPinterestMedia {
			if h.logger != nil {
				h.logger.Error("Media stream function is unavailable")
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Загрузка временно недоступна. Попробуй позже."})
			return
		}
		if isPinterestMedia {
			written, err = h.streamDownloadedMediaWithReferer(ctx, mediaURL, "", audioOnly, referer, c.Writer)
		} else {
			written, err = h.streamer(ctx, videoURL, formatID, audioOnly, c.Writer)
		}
	}
	h.finishStream(c, ctx, "Media stream did not complete successfully", err, written, started)
}

// finishStream reports a stream that produced nothing or broke off.
//
// Before the first byte the client gets a real JSON gateway error. After
// that the status line is already sent, so the only honest signal left is to
// drop the connection without the terminating chunk: the browser then marks
// the download as failed instead of presenting a truncated file as complete.
func (h *VideoHandler) finishStream(c *gin.Context, ctx context.Context, message string, err error, written int64, started time.Time) {
	if err == nil && written > 0 {
		return
	}
	if err == nil {
		err = errors.New("media stream completed without producing data")
	}
	if h.logger != nil {
		h.logger.Warn(message, streamFailureFields(c, ctx, err, written, started)...)
	}
	if errors.Is(err, errNoProgress) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		c.Set("event_reason", "timeout")
	}
	if !c.Writer.Written() {
		c.Writer.Header().Del("Content-Disposition")
		c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		if sessionDenied(err.Error()) {
			sessionError(c)
			return
		}
		if validators.IsVK(c.Query("url")) && vkAccessDenied(err.Error()) {
			c.JSON(http.StatusForbidden, gin.H{"error": vkAccessMessage, "code": "vk_access_denied"})
			return
		}
		if errors.Is(err, errMissingAudio) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "Источник не вернул звуковую дорожку."})
			return
		}
		c.JSON(http.StatusBadGateway, gin.H{"error": "Не удалось получить медиапоток. Попробуй повторить загрузку позже."})
		return
	}
	abortResponse(c)
}

// net/http suppresses the final chunk (HTTP/1) or resets the stream
// (HTTP/2). Gin 1.12 refuses Hijack after a body write.
func abortResponse(c *gin.Context) {
	c.Abort()
	panic(http.ErrAbortHandler)
}

// sectionFitsScratch reports whether a fragment is short enough to be
// assembled in the scratch directory before it is sent.
func sectionFitsScratch(section *mediaSection, audioOnly bool) bool {
	if section == nil {
		return false
	}
	length := section.End - section.Start
	if audioOnly {
		return length <= preparedAudioSectionSeconds
	}
	return length <= preparedVideoSectionSeconds
}

// streamFailureFields records who ended a download. "context canceled" alone
// is ambiguous, so the log states explicitly whether the HTTP client (browser
// or a reverse proxy in front of the API) dropped the connection, whether the
// server-side time limit expired, or whether the downloader itself failed
// while the client was still connected.
func streamFailureFields(c *gin.Context, ctx context.Context, err error, written int64, started time.Time) []zap.Field {
	clientGone := c != nil && c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled)
	timedOut := ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
	cause := "downloader_failed"
	switch {
	case timedOut:
		cause = "server_time_limit"
	case clientGone:
		cause = "client_disconnected"
	}
	return []zap.Field{
		zap.Error(err),
		zap.String("cause", cause),
		zap.Int64("bytes_written", written),
		zap.Bool("request_cancelled", ctx != nil && ctx.Err() != nil),
		zap.Bool("client_disconnected", clientGone),
		zap.Bool("timed_out", timedOut),
		zap.Duration("elapsed", time.Since(started)),
	}
}

// processFailureDetail renders the exit status and a sanitized, bounded tail
// of stderr for an external process. URLs lose their query strings and
// credentials are redacted by sanitizeProcessDiagnostic.
func processFailureDetail(name string, waitErr error, stderr fmt.Stringer) string {
	var detail strings.Builder
	if waitErr != nil {
		detail.WriteString("; " + name + " exit: " + waitErr.Error())
	}
	if stderr != nil {
		if diagnostic := diagnosticTail(stderr.String(), 2048); diagnostic != "" {
			detail.WriteString("; " + name + " stderr: " + diagnostic)
		}
	}
	return detail.String()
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
	videoURL, ok = h.normalizeSourceURL(c, videoURL)
	if !ok {
		return
	}
	if h.sectionStreamer == nil && !isPinterestURL(videoURL) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Предпросмотр временно недоступен. Попробуй позже."})
		return
	}

	previewSection := *section
	if previewSection.End-previewSection.Start > previewDuration {
		previewSection.End = previewSection.Start + previewDuration
	}
	ctx, cancel := context.WithTimeout(clientContext(c), previewTimeout)
	defer cancel()

	mediaURL, referer, isPinterestMedia, resolveErr := h.resolvePinterestMedia(ctx, videoURL, "")
	if resolveErr != nil {
		h.logger.Warn("Pinterest preview resolution failed", zap.Error(resolveErr))
		c.JSON(http.StatusBadGateway, gin.H{"error": "Не удалось получить публичное видео Pinterest для предпросмотра."})
		return
	}
	if !isPinterestMedia {
		mediaURL = videoURL
	}

	var preview bytes.Buffer
	var written int64
	var err error
	if isPinterestMedia {
		written, err = h.streamDownloadedSectionWithReferer(ctx, mediaURL, "", audioOnly, &previewSection, true, referer, &preview)
	} else {
		written, err = h.sectionStreamer(ctx, videoURL, "", audioOnly, &previewSection, true, &preview)
	}
	if err != nil || ctx.Err() != nil {
		if h.logger != nil {
			fields := []zap.Field{
				zap.Int64("bytes_written", written),
				zap.Bool("request_cancelled", ctx.Err() != nil),
			}
			if err != nil {
				fields = append(fields, zap.Error(err))
			}
			h.logger.Warn("Fragment preview did not complete", fields...)
		}
		if err != nil && sessionDenied(err.Error()) {
			sessionError(c)
			return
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
	if start < 0 || end <= start || end > maxVideoPosition || end-start < 1 {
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

func (h *VideoHandler) normalizeSourceURL(c *gin.Context, videoURL string) (string, bool) {
	source, err := validators.NormalizeSourceURL(videoURL)
	if err != nil {
		message := "Эта ссылка не поддерживается или указана неверно."
		if errors.Is(err, validators.ErrRecording) {
			message = "Скопируй ссылку на отдельную запись, клип или видеопин."
		}
		if errors.Is(err, validators.ErrRutubeLink) {
			message = "Открой публичное видео или Shorts на RUTUBE и скопируй ссылку через «Поделиться»."
		}
		if errors.Is(err, validators.ErrVKClipLink) {
			message = "Открой конкретный клип в VK и скопируй ссылку через «Поделиться»."
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": message})
		return "", false
	}
	return h.resolveShare(c, source)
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

// streamConcurrentFragments is deliberately 1 for downloads piped to stdout.
// yt-dlp downloads fragments ahead of the consumer when several workers are
// used; with a slow client the finished fragments pile up in the scratch
// directory (RAM-backed tmpfs) faster than they can be streamed. One worker
// gives natural back-pressure: at most one fragment exists at any time.
const (
	streamConcurrentFragments  = 1
	sectionConcurrentFragments = 4
)

// audioFormatSelector prefers an audio-only stream and falls back to the best
// combined stream. TikTok, Instagram, Pinterest and many VK videos have no
// audio-only variant, so a bare "bestaudio" fails there before any byte is
// produced. FFmpeg extracts the audio track from either kind of input.
const audioFormatSelector = "bestaudio/best"

// videoFormatSelector keeps the exact quality the user selected and makes
// sure the result has sound:
//  1. the selected format when it already contains audio (Twitch, TikTok...);
//  2. otherwise the selected video-only format merged with the best audio
//     (high-resolution YouTube);
//  3. otherwise the selected format as is (audio codec unknown, or the source
//     has no separate audio at all).
func videoFormatSelector(formatID string) string {
	return formatID + "[acodec!=none]/" + formatID + "+bestaudio/" + formatID
}

func newDownloadCommand(proxyURL, formatID string, audioOnly bool) *ytdlp.Command {
	command := newDownloader(proxyURL).Output("-").ConcurrentFragments(streamConcurrentFragments)
	if audioOnly {
		return command.Format(audioFormatSelector)
	}
	if formatID != "" {
		command.Format(videoFormatSelector(formatID))
	}
	return command
}

func newAudioTranscoder(ctx context.Context, input io.Reader, environment []string) *exec.Cmd {
	command := exec.CommandContext(ctx,
		"/usr/bin/ffmpeg",
		"-hide_banner",
		"-loglevel", "error",
		"-threads", "1", "-i", "pipe:0",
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
		AbortOnUnavailableFragments().
		Retries("0").
		ExtractorRetries("0").
		FragmentRetries("2").
		RetrySleep("fragment:exp=1:4").
		NoPlaylist().
		Downloader("m3u8:native").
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

// sanitizeProcessDiagnostic keeps development diagnostics useful without logging
// credentials, query strings, or unbounded output from an external process.
var (
	// The optional scheme keeps "Authorization: Bearer <value>" from leaking
	// the value that follows the scheme word.
	credentialPattern = regexp.MustCompile(`(?i)(authorization|cookie|set-cookie|token|access_token|refresh_token|api[_-]?key|password)(\s*[:=]\s*)((?:bearer|basic|digest|oauth)\s+)?([^\s,;]+)`)
	urlPattern        = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

func sanitizeProcessDiagnostic(value string, maxBytes int) string {
	value = strings.ToValidUTF8(value, "�")
	value = credentialPattern.ReplaceAllString(value, "$1$2[REDACTED]")
	value = urlPattern.ReplaceAllStringFunc(value, func(raw string) string {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "[URL_REDACTED]"
		}
		parsed.User = nil
		parsed.RawQuery = ""
		parsed.Fragment = ""
		return parsed.String()
	})
	value = strings.TrimSpace(value)
	if len(value) > maxBytes {
		for len(value) > maxBytes {
			_, size := utf8.DecodeLastRuneInString(value)
			value = value[:len(value)-size]
		}
		value += "…[truncated]"
	}
	return value
}

// diagnosticTail sanitizes process output and keeps its end: the reason a
// downloader or FFmpeg gave up is in the last lines, after any warnings.
func diagnosticTail(value string, maxBytes int) string {
	value = sanitizeProcessDiagnostic(value, len(value)+1)
	if len(value) <= maxBytes {
		return value
	}
	value = value[len(value)-maxBytes:]
	for len(value) > 0 && !utf8.RuneStart(value[0]) {
		value = value[1:]
	}
	return "[earlier output omitted]…" + value
}

// tailBuffer keeps the last limit bytes written to it. FFmpeg can print many
// warnings before the error that ends a long download.
type tailBuffer struct {
	mu    sync.Mutex
	data  []byte
	limit int
}

func (b *tailBuffer) Write(value []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, value...)
	if excess := len(b.data) - b.limit; excess > 0 {
		b.data = append(b.data[:0], b.data[excess:]...)
	}
	return len(value), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.data)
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

func metadataNetworkFailure(message string) bool {
	msg := strings.ToLower(message)
	return strings.Contains(msg, "timed out") || strings.Contains(msg, "connection reset by peer") ||
		strings.Contains(msg, "temporary failure in name resolution") ||
		strings.Contains(msg, "http error 502") || strings.Contains(msg, "http error 503") || strings.Contains(msg, "http error 504")
}

// The site owns the initial attempt and two retries. API clients without try keep the
// existing single retry. Never multiply both retry loops.
type clientAttemptKey struct{}

func clientContext(c *gin.Context) context.Context {
	ctx := c.Request.Context()
	if value := c.Query("try"); len(value) == 1 && value[0] >= '0' && value[0] <= '2' {
		return context.WithValue(ctx, clientAttemptKey{}, int(value[0]-'0'))
	}
	return ctx
}
