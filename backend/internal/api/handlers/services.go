package handlers

import "go.uber.org/zap"

type Handlers struct {
	Video *VideoHandler
}

func NewHandlers(logger *zap.Logger) *Handlers {
	video := NewVideoHandler(logger)
	return &Handlers{Video: video}
}
