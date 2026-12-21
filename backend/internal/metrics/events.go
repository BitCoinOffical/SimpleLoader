// Package metrics sends anonymous events. Only the local collector opens SQLite.
package metrics

import (
	"encoding/json"
	"log"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/platforms"
)

func Platform(raw string) string {
	host := raw
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "other"
		}
		host = u.Hostname()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if name := platforms.Name(host); name != "" {
		return name
	}
	if host == "api.vkplay.live" {
		return "VK"
	}
	for _, domain := range []string{"instagram.com", "instagr.am", "cdninstagram.com", "fbcdn.net", "vk.ru", "vk.com", "vkvideo.ru", "vkuser.net", "rutube.ru", "rtbcdn.ru", "okcdn.ru", "twitch.tv", "ttvnw.net", "youtube.com", "youtu.be", "googlevideo.com", "pinterest.com", "pinterest.ru", "pin.it", "pinimg.com", "tiktok.com", "tiktokcdn.com", "tiktokcdn-eu.com"} {
		if host != domain && !strings.HasSuffix(host, "."+domain) {
			continue
		}
		switch domain {
		case "instagram.com", "instagr.am", "cdninstagram.com", "fbcdn.net":
			return "Instagram"
		case "vk.ru", "vk.com", "vkvideo.ru", "vkuser.net":
			return "VK"
		case "okcdn.ru":
			if strings.HasPrefix(host, "vkvd") {
				return "VK"
			}
			return "other"
		case "rutube.ru", "rtbcdn.ru":
			return "RUTUBE"
		case "twitch.tv", "ttvnw.net":
			return "Twitch"
		case "youtube.com", "youtu.be", "googlevideo.com":
			return "YouTube"
		case "pinterest.com", "pinterest.ru", "pin.it", "pinimg.com":
			return "Pinterest"
		default:
			return "TikTok"
		}
	}
	return "other"
}

var lastWarning atomic.Int64

func Send(source, action, reason string, status, attempt int) {
	path := os.Getenv("SL_EVENT_PIPE")
	if path == "" {
		return
	}
	if attempt < 0 || attempt > 2 {
		attempt = 0
	}
	data, _ := json.Marshal([]any{Platform(source), action, reason, status, attempt})
	// No disk fallback and no waiting for a reader. One short write (well
	// under PIPE_BUF) keeps concurrent records separate even under load.
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CLOEXEC|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err == nil {
		defer syscall.Close(fd)
		var st syscall.Stat_t
		if err = syscall.Fstat(fd, &st); err == nil {
			if st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
				err = syscall.EINVAL
			} else {
				_, err = syscall.Write(fd, append(data, '\n'))
			}
		}
	}
	if err != nil {
		now := time.Now().Unix()
		last := lastWarning.Load()
		if now-last >= 60 && lastWarning.CompareAndSwap(last, now) {
			log.Print("Error collector unavailable, event dropped")
		}
	}
}
