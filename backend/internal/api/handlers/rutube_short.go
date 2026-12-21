package handlers

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/gin-gonic/gin"
)

type shareLinks struct {
	client *http.Client
	mu     sync.Mutex
	pages  map[string]string
}

func newShareClient(proxyURL string) *http.Client {
	proxy, err := url.Parse(proxyURL)
	if err != nil || proxy.Scheme != "http" || proxy.Host == "" {
		return nil
	}
	return &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
		Timeout:   12 * time.Second,
		// Read only the first Location. Never follow it with this client.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// source is already normalized to the exact HTTPS host and a single code.
// Cache successful public page mappings only. No share parameters or media.
func (s *shareLinks) resolve(ctx context.Context, source string) (string, int) {
	s.mu.Lock()
	page := s.pages[source]
	s.mu.Unlock()
	if page != "" {
		return page, http.StatusOK
	}
	if s.client == nil {
		return "", http.StatusBadGateway
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return "", http.StatusBadRequest
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", http.StatusBadGateway
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 301, 302, 303, 307, 308:
	case 401, 403:
		return "", http.StatusForbidden
	case 404, 410:
		return "", http.StatusNotFound
	case 429:
		return "", http.StatusTooManyRequests
	default:
		return "", http.StatusBadGateway
	}
	page, err = validators.ResolveShareTarget(source, resp.Header.Get("Location"))
	if err != nil {
		return "", http.StatusBadRequest
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pages == nil {
		s.pages = make(map[string]string)
	}
	if len(s.pages) < 128 && s.pages[source] == "" {
		s.pages[source] = page
		time.AfterFunc(3*time.Minute, func() {
			s.mu.Lock()
			delete(s.pages, source)
			s.mu.Unlock()
		})
	}
	return page, http.StatusOK
}

func (h *VideoHandler) resolveShare(c *gin.Context, source string) (string, bool) {
	provider := validators.ShortPlatform(source)
	if provider == "" {
		return source, true
	}
	page, status := h.shares.resolve(c.Request.Context(), source)
	if status == http.StatusOK {
		return page, true
	}
	msg := "Не удалось открыть короткую ссылку " + provider + ". Попробуй скопировать полный адрес ролика."
	switch status {
	case http.StatusNotFound, http.StatusBadRequest:
		msg = "Короткая ссылка не ведёт на публичное видео " + provider + ". Скопируй адрес самого ролика."
	case http.StatusForbidden:
		msg = provider + " ограничил доступ к короткой ссылке. Попробуй вставить полный адрес ролика."
	case http.StatusTooManyRequests:
		c.Header("Retry-After", "5")
	}
	c.JSON(status, gin.H{"code": "short_link", "error": msg})
	return "", false
}
