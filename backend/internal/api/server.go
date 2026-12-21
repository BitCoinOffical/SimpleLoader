package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/handlers"
	"github.com/BitCoinOffical/SimpleLoader/internal/api/middleware"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type ServerConfig struct {
	Address         string
	TrustedProxies  []string
	ShutdownTimeout time.Duration
	Limiter         middleware.ClientLimiterConfig
}

type Server struct {
	engine *gin.Engine
	server *http.Server
	logger *zap.Logger
	config ServerConfig
}

func NewServer(h *handlers.Handlers, cfg ServerConfig, logger *zap.Logger) (*Server, error) {
	if h == nil || h.Video == nil {
		return nil, errors.New("video handlers are required")
	}
	if logger == nil {
		return nil, errors.New("logger is required")
	}
	if cfg.Address == "" {
		return nil, errors.New("server address is required")
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}

	limiter, err := middleware.NewClientLimiterWithConfig(cfg.Limiter)
	if err != nil {
		return nil, fmt.Errorf("invalid client limiter configuration: %w", err)
	}

	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	if err := engine.SetTrustedProxies(cfg.TrustedProxies); err != nil {
		return nil, fmt.Errorf("configure trusted proxies: %w", err)
	}
	engine.HandleMethodNotAllowed = true
	engine.Use(
		middleware.ErrorEvents(),
		middleware.RequestLogger(logger),
		recoverRequests(logger),
		middleware.SecurityHeaders(),
		middleware.DownloadReceipt(),
		middleware.RequestLimits(),
	)

	engine.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	apiGroup := engine.Group("/api/v1")
	video := apiGroup.Group("/video")
	video.Use(limiter.Middleware())
	video.POST("/info", h.Video.GetInfoVideo)
	video.GET("/download", h.Video.DownloadFile)
	video.GET("/preview", h.Video.PreviewFragment)
	video.GET("/download-all", h.Video.DownloadAll)

	return &Server{
		engine: engine,
		logger: logger,
		config: cfg,
		server: &http.Server{
			Addr:              cfg.Address,
			Handler:           engine,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      145 * time.Minute,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    32 << 10,
		},
	}, nil
}

func (s *Server) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("server context is nil")
	}
	if ctx.Err() != nil {
		return nil
	}

	listener, err := net.Listen("tcp", s.server.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.server.Addr, err)
	}

	s.logger.Info("HTTP server listening", zap.String("address", listener.Addr().String()))
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- s.server.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve HTTP: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.config.ShutdownTimeout)
		defer cancel()

		if err := s.server.Shutdown(shutdownCtx); err != nil {
			_ = s.server.Close()
			return fmt.Errorf("shutdown HTTP server: %w", err)
		}

		err := <-serveErr
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("HTTP server stopped: %w", err)
		}
		return nil
	}
}

// Gin Recovery swallows ErrAbortHandler, which would finalize a broken body.
func recoverRequests(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if v := recover(); v != nil {
				if v != http.ErrAbortHandler {
					logger.Error("HTTP handler panic", zap.String("route", c.FullPath()), zap.Stack("stack"))
				}
				if v == http.ErrAbortHandler || c.Writer.Written() {
					panic(http.ErrAbortHandler)
				}
				c.Header("Content-Disposition", "")
				c.Header("Content-Length", "")
				c.AbortWithStatus(http.StatusInternalServerError)
			}
		}()
		c.Next()
	}
}
