package handlers

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/gin-gonic/gin"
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

// Re-resolve signed media URLs for each stream. Never pass the parent environment.
func tikTokStreamCommand(cmd *exec.Cmd) {
	if os.Getenv("SL_TIKWM") != "1" || len(cmd.Args) < 3 || cmd.Args[len(cmd.Args)-2] != "--" {
		return
	}
	if cmd.Path == "/usr/local/bin/yt-dlp" && isTikTok(cmd.Args[len(cmd.Args)-1]) {
		tikTokCommand(cmd, "stream")
	}
}

func tikTokCommand(cmd *exec.Cmd, action string) {
	if cmd.Path != "/usr/local/bin/yt-dlp" {
		return
	}
	if action != "photos" && os.Getenv("SL_TIKWM") == "1" {
		cmd.Env = append(cmd.Env, "SL_TIKWM=1")
	}
	cmd.Path = "/usr/local/bin/python"
	cmd.Args = append([]string{cmd.Path, "-I", "/app/tiktok_media.py", action}, cmd.Args[1:]...)
}

func photoSelection(value string) (int, bool) {
	if value == "" {
		return 0, true
	}
	if len(value) > 95 {
		return 0, false
	}
	last := 0
	parts := strings.Split(value, ",")
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n <= last || n > 35 || strconv.Itoa(n) != part {
			return 0, false
		}
		last = n
	}
	if len(parts) == 1 {
		return last, true
	}
	return 0, true
}

func (h *VideoHandler) downloadPhotos(c *gin.Context, source string) {
	pick, unique := optionalSingleQueryValue(c, "pick")
	single, valid := photoSelection(pick)
	if !unique || !valid {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	page, ok := h.normalizeSourceURL(c, source)
	if !ok {
		return
	}
	if !isTikTok(page) || h.proxyURL == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(clientContext(c), 100*time.Second)
	defer cancel()
	cmd := newDownloader(h.proxyURL).DumpJSON().BuildCommand(ctx, h.tikTok.resolve(page, time.Now()))
	tikTokCommand(cmd, "photos")
	if cmd.Path != "/usr/local/bin/python" {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	cmd.Env = append(cmd.Env, "SL_TIKTOK_PICK="+pick)
	prepareDownloaderProcess(cmd)
	// No response headers until all photos have been fetched and packaged.
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil || (single == 0 && !bytes.HasPrefix(buf.Bytes(), []byte("PK\x03\x04"))) || buf.Len() > 48<<20 {
		c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "Не удалось получить все фото TikTok."})
		return
	}
	if single > 0 {
		data := buf.Bytes()
		mime := http.DetectContentType(data)
		if len(data) >= 12 && (string(data[4:12]) == "ftypavif" || string(data[4:12]) == "ftypavis") {
			mime = "image/avif"
		}
		ext := map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/avif": "avif"}[mime]
		if ext == "" {
			c.AbortWithStatus(http.StatusBadGateway)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="tiktok-%02d.%s"`, single, ext))
		c.Data(http.StatusOK, mime, data)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="tiktok-photos.zip"`)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/zip", buf.Bytes())
}
