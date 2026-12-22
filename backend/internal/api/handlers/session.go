package handlers

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/BitCoinOffical/SimpleLoader/internal/api/validators"
	"github.com/BitCoinOffical/SimpleLoader/internal/platforms"
	"github.com/gin-gonic/gin"
)

func sessionEnabled() bool { return os.Getenv("SL_YOUTUBE_SESSION") == "1" }

func useSession(raw string) bool {
	if !sessionEnabled() {
		return false
	}
	u, err := validators.ParseAllowedURL(raw)
	return err == nil && platforms.Name(strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")) == "YouTube"
}

func sessionCommand(cmd *exec.Cmd) {
	if filepath.Base(cmd.Path) != "yt-dlp" || len(cmd.Args) < 3 || cmd.Args[len(cmd.Args)-2] != "--" || !useSession(cmd.Args[len(cmd.Args)-1]) {
		return
	}
	cmd.Path = "/usr/local/bin/python"
	cmd.Args = append([]string{cmd.Path, "-I", "/app/youtube_session.py"}, cmd.Args[1:]...)
}

func sessionDenied(s string) bool { return strings.Contains(s, "SL_YOUTUBE_DENIED") }
func sessionError(c *gin.Context) {
	c.Set("event_reason", "denied")
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusForbidden, gin.H{"code": "youtube_access_denied", "error": "YouTube не предоставил доступ. Поддерживаются только общедоступные видео без возрастных ограничений."})
}
