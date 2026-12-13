package response

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func Unauthorized(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Warn(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusUnauthorized, gin.H{"error": msg})
}

func BadRequest(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Info(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusBadRequest, gin.H{"error": msg})
}

func InternalServerError(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Error(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusInternalServerError, gin.H{"error": "internal server error"})
}

func Conflict(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Info(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusConflict, gin.H{"error": msg})
}

func BadGateway(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Warn(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusBadGateway, gin.H{"error": "upstream service error"})
}

func Forbidden(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Warn(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusForbidden, gin.H{"error": msg})
}

func ManyRequest(c *gin.Context, err error, msg string, logger *zap.Logger) {
	logger.Info(msg, zap.String("path", c.FullPath()))
	c.JSON(http.StatusTooManyRequests, gin.H{"error": msg})
}
