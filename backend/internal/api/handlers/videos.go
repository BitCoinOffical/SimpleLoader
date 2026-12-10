package handlers

import (
	"bytes"
	"io"
	"net/http"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/response"
	"github.com/BitCoinOffical/SimpleLoader/internal/domain"
	"github.com/BitCoinOffical/SimpleLoader/internal/domain/models"
	"github.com/gin-gonic/gin"
	"github.com/lrstanley/go-ytdlp"
	"go.uber.org/zap"
)

type VideoHandler struct {
	logger *zap.Logger
}

func NewVideoHandler(logger *zap.Logger) *VideoHandler {
	return &VideoHandler{logger: logger}
}

func (h *VideoHandler) GetInfoVideo(c *gin.Context) {
	videoURL := c.Query("url")
	h.logger.Debug("Received video info request", zap.String("url", videoURL))

	cmd := ytdlp.New()
	info, _, err := cmd.ExtractInfo(c.Request.Context(), videoURL)
	if err != nil {
		h.logger.Debug("ExtractInfo failed", zap.Error(err))
		response.BadRequest(c, err, "failed extract video", h.logger)
		return
	}

	h.logger.Debug("Video info extracted",
		zap.Int("formats_count", len(info[0].Formats)),
		zap.String("title", *info[0].Title),
	)

	video := models.Video{
		Title:     info[0].Title,
		Thumbnail: info[0].Thumbnail,
		FPS:       info[0].FPS,
		FileSize:  info[0].FileSize,
	}

	for _, f := range info[0].Formats {
		video.Formats = append(video.Formats, &models.Formats{
			FormatID: f.FormatID,
			Height:   f.Height,
		})
	}

	h.logger.Debug("Video response prepared")
	c.JSON(http.StatusOK, video)
}

func (h *VideoHandler) DownloadFile(c *gin.Context) {
	videoURL := c.Query("url")
	format := c.Query("format_id")

	h.logger.Debug("Received download request",
		zap.String("url", videoURL),
		zap.String("format_id", format),
	)

	if videoURL == "" && format == "" {
		h.logger.Debug("Empty query parameters")
		response.BadRequest(c, domain.ErrEmptyQuery, "failed get query", h.logger)
		return
	}

	cmd := ytdlp.New()
	raw := cmd.BuildCommand(c.Request.Context(), videoURL)

	args := []string{"-o", "-"}
	if format != "" {
		args = append(args, "-f", format)
	}

	raw.Args = append(raw.Args[:1], append(args, raw.Args[1:]...)...)

	h.logger.Debug("Command prepared",
		zap.String("path", raw.Path),
		zap.Strings("args", raw.Args[1:]),
	)

	stdout, err := raw.StdoutPipe()
	if err != nil {
		h.logger.Debug("StdoutPipe failed", zap.Error(err))
		response.InternalServerError(c, err, "failed connect stdout", h.logger)
		return
	}

	var stderr bytes.Buffer
	raw.Stderr = &stderr

	if err := raw.Start(); err != nil {
		h.logger.Debug("Process start failed",
			zap.Error(err),
			zap.String("stderr", stderr.String()),
		)
		response.InternalServerError(c, err, "failed start", h.logger)
		return
	}

	h.logger.Debug("Process started")

	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", `attachment; filename="video.mp4"`)

	n, copyErr := io.Copy(c.Writer, stdout)

	h.logger.Debug("Stream finished", zap.Int64("bytes_sent", n), zap.Error(copyErr))

	waitErr := raw.Wait()

	h.logger.Debug("Process finished", zap.Error(waitErr), zap.String("stderr", stderr.String()))
}
