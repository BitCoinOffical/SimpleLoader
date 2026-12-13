package handlers

import (
	"errors"
	"net/url"

	"go.uber.org/zap"
)

type Handlers struct {
	Video *VideoHandler
}

func NewHandlers(logger *zap.Logger, proxyURL string) (*Handlers, error) {
	parsed, err := url.Parse(proxyURL)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return nil, errors.New("invalid egress proxy URL")
	}

	return &Handlers{Video: NewVideoHandler(logger, proxyURL)}, nil
}
