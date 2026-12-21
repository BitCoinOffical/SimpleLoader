package handlers

import (
	"context"
	"crypto/sha256"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
)

// A successful anonymous metadata request already contains the media URLs.
// Reuse those briefly instead of asking the source page again on each click.
// No user-supplied media URLs, cookies, headers or files are kept.
type directSource struct {
	video, audio, referer string
	rutube                []byte
	duration              float64
	expiry                time.Time
}
type directLinks struct {
	mu    sync.Mutex
	items map[[32]byte]directSource
}

func directSite(source string) string {
	if site := siteOf(source); site == "instagram" {
		return site
	}
	if validators.IsVK(source) {
		return "vk"
	}
	return ""
}

func validDirectMedia(site, raw string) bool {
	if len(raw) > 8192 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	switch site {
	case "instagram":
		return strings.HasSuffix(host, ".cdninstagram.com") || strings.HasSuffix(host, ".fbcdn.net")
	case "vk":
		return strings.HasSuffix(host, ".vkuser.net") || strings.HasSuffix(host, ".userapi.com") || strings.HasSuffix(host, ".okcdn.ru")
	}
	return false
}

func (links *directLinks) remember(source string, formats []rawFormatMetadata, duration float64) {
	if duration <= 0 || duration > maxVideoPosition {
		return
	}
	if siteOf(source) == "rutube" {
		if data := rutubeInfo(formats, duration); data != nil {
			links.store(source, directSource{rutube: data, duration: duration})
		}
		return
	}
	site := directSite(source)
	var value directSource
	switch site {
	case "instagram":
		value.referer = "https://www.instagram.com/"
	case "vk":
		value.referer = "https://vk.com/"
	default:
		return
	}
	// yt-dlp returns formats in ascending order of preference.
	for _, f := range formats {
		if f.Protocol != "https" || !validDirectMedia(site, f.URL) {
			continue
		}
		if f.Ext == "mp4" && f.VCodec != "none" && f.ACodec != "none" {
			value.video = f.URL
		}
		if f.Ext == "m4a" && f.VCodec == "none" && f.ACodec != "none" {
			value.audio = f.URL
		}
	}
	if value.video == "" {
		return
	}
	if value.audio == "" {
		value.audio = value.video
	}
	value.duration = duration
	links.store(source, value)
}

func (links *directLinks) store(source string, value directSource) {
	key := sha256.Sum256([]byte(source))
	links.mu.Lock()
	defer links.mu.Unlock()
	if links.items == nil {
		links.items = make(map[[32]byte]directSource)
	}
	if _, exists := links.items[key]; !exists && len(links.items) >= 64 {
		return
	}
	const ttl = 3 * time.Minute
	value.expiry = time.Now().Add(ttl)
	links.items[key] = value
	expires := value.expiry
	time.AfterFunc(ttl, func() { links.remove(key, expires) })
}

func (links *directLinks) remove(key [32]byte, expires time.Time) {
	links.mu.Lock()
	defer links.mu.Unlock()
	if links.items[key].expiry == expires {
		delete(links.items, key)
	}
}

func (h *VideoHandler) streamCachedMedia(ctx context.Context, source string, audio bool, section *mediaSection, out io.Writer) (int64, error, bool) {
	key := sha256.Sum256([]byte(source))
	h.directMedia.mu.Lock()
	value, ok := h.directMedia.items[key]
	h.directMedia.mu.Unlock()
	if !ok || value.video == "" || !time.Now().Before(value.expiry) || (section != nil && section.End > value.duration) {
		return 0, nil, false
	}
	media := value.video
	if audio {
		media = value.audio
	}
	cmd := newCDNCommand(ctx, h.proxyURL, media, value.referer, section, audio, "pipe:1", true)
	n, err := runStreamPipeline(ctx, cmd, nil, "", out)
	if err != nil || n == 0 {
		h.directMedia.remove(key, value.expiry)
	}
	return n, err, true
}
