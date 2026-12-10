package api

import (
	"net/http"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/handlers"
	"github.com/gin-gonic/gin"
)

type Server struct {
	engine *gin.Engine
	server *http.Server
	h      *handlers.Handlers
}

func NewServer(h *handlers.Handlers) *Server {
	engine := gin.New()
	return &Server{
		engine: engine,
		h:      h,
		server: &http.Server{
			Addr:    ":8080",
			Handler: engine,
		},
	}
}

func (s *Server) Run() error {
	api := s.engine.Group("/api/v1")
	video := api.Group("/video")
	{
		video.POST("/info", s.h.Video.GetInfoVideo)
		video.GET("/download", s.h.Video.DownloadFile)
	}

	return s.server.ListenAndServe()
}
