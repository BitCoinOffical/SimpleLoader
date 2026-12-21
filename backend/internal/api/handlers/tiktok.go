package handlers

import (
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/lrstanley/go-ytdlp"
)

// Keep only the public page URL. CDN links, headers and user data never
// enter this cache. All media is resolved afresh by the downloader.
type tikTokLink struct {
	page  string
	until time.Time
}
type tikTokLinks struct {
	mu      sync.Mutex
	entries map[string]tikTokLink
}

var tikTokShortCode = regexp.MustCompile(`^/[a-zA-Z0-9_-]{3,80}$`)
var tikTokPostPath = regexp.MustCompile(`^/@[A-Za-z0-9._-]{1,64}/video/([0-9]{5,24})/?$`)

func isTikTok(source string) bool {
	u, err := validators.ParseAllowedURL(source)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "tiktok.com" || strings.HasSuffix(host, ".tiktok.com")
}

func shortTikTokKey(source string) string {
	u, err := validators.ParseAllowedURL(source)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	switch host {
	case "www.tiktok.com":
		if !strings.HasPrefix(path, "/t/") {
			return ""
		}
		path = strings.TrimPrefix(path, "/t")
	case "vt.tiktok.com", "vm.tiktok.com":
	default:
		return ""
	}
	if !tikTokShortCode.MatchString(path) {
		return ""
	}
	return host + path
}

func (links *tikTokLinks) remember(source, page, id string, now time.Time) {
	key := shortTikTokKey(source)
	if key == "" {
		return
	}
	u, err := validators.ParseAllowedURL(page)
	if err != nil || !strings.EqualFold(u.Hostname(), "www.tiktok.com") {
		return
	}
	m := tikTokPostPath.FindStringSubmatch(u.Path)
	if m == nil || m[1] != id {
		return
	}
	canonical := (&url.URL{Scheme: "https", Host: "www.tiktok.com", Path: u.Path}).String()
	links.mu.Lock()
	defer links.mu.Unlock()
	if links.entries == nil {
		links.entries = make(map[string]tikTokLink)
	}
	const capacity = 128
	if len(links.entries) >= capacity {
		var oldestKey string
		var oldest time.Time
		for k, v := range links.entries {
			if oldestKey == "" || v.until.Before(oldest) {
				oldestKey, oldest = k, v.until
			}
		}
		delete(links.entries, oldestKey)
	}
	links.entries[key] = tikTokLink{page: canonical, until: now.Add(10 * time.Minute)}
}

func (links *tikTokLinks) resolve(source string, now time.Time) string {
	key := shortTikTokKey(source)
	if key == "" {
		return source
	}
	links.mu.Lock()
	defer links.mu.Unlock()
	if entry, ok := links.entries[key]; ok {
		if now.Before(entry.until) {
			return entry.page
		}
		delete(links.entries, key)
	}
	return source
}

// The separate TikTok music track may differ from the actual clip.
// Prefer its embedded sound, and try a different rendition on startup failure.
func tikTokOptions(cmd *ytdlp.Command, formatID string, audio bool, attempt int) {
	cmd.SocketTimeout(25)
	if audio {
		cmd.Format("best/bestaudio")
	}
	if attempt > 0 && formatID == "" {
		if audio {
			cmd.Format("best[format_id$=-0]/best/bestaudio")
		} else {
			cmd.Format("best[format_id$=-0]/best")
		}
	}
}
