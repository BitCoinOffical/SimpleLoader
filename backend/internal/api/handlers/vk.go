package handlers

import (
	"strings"

	"github.com/lrstanley/go-ytdlp"
)

// VK may publish the same recording both as a progressive MP4 and as HLS.
// On automatic quality only, try HLS after a failed startup. A manually
// selected format must not be silently replaced by another quality.
func vkOptions(cmd *ytdlp.Command, formatID string, audio bool, attempt int) {
	cmd.SocketTimeout(25)
	if formatID != "" || attempt == 0 {
		return
	}
	selector := "best[protocol^=m3u8]/best[protocol=https][ext=mp4]/best"
	if audio {
		selector += "/bestaudio"
	}
	cmd.Format(selector)
}

func vkAccessDenied(detail string) bool {
	s := strings.ToLower(detail)
	return strings.Contains(s, "http error 403") || strings.Contains(s, "403 forbidden") ||
		strings.Contains(s, "http error 401") || strings.Contains(s, "login required") ||
		strings.Contains(s, "only available for registered users") || strings.Contains(s, "only available to followers")
}

const vkAccessMessage = "Серверу не удалось получить доступ к ролику VK. Проверь, открывается ли он без входа, или попробуй позже."
