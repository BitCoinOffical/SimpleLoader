package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chromedp/cdproto/network"
)

// FormatNetscape converts CDP cookies into the Netscape HTTP Cookie File format
// compatible with youtube_session.py (strictly .youtube.com / youtube.* domains).
func FormatNetscape(cookies []*network.Cookie) []byte {
	var buf bytes.Buffer
	buf.WriteString("# Netscape HTTP Cookie File\n")
	for _, c := range cookies {
		domain := strings.TrimSpace(c.Domain)
		if domain == "" {
			continue
		}
		trimmed := strings.TrimPrefix(domain, ".")
		switch trimmed {
		case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		default:
			continue
		}

		flag := "FALSE"
		if strings.HasPrefix(domain, ".") {
			flag = "TRUE"
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		secure := "FALSE"
		if c.Secure {
			secure = "TRUE"
		}
		var expires int64
		if c.Expires > 0 {
			expires = int64(c.Expires)
		} else {
			expires = time.Now().Add(24 * time.Hour).Unix()
		}

		name := strings.ReplaceAll(c.Name, "\t", "")
		value := strings.ReplaceAll(c.Value, "\t", "")
		value = strings.ReplaceAll(value, "\n", "")
		value = strings.ReplaceAll(value, "\r", "")

		fmt.Fprintf(&buf, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n",
			domain, flag, path, secure, expires, name, value)
	}
	return buf.Bytes()
}

func writeNetscapeAtomic(target string, cookies []*network.Cookie, mode os.FileMode) error {
	data := FormatNetscape(cookies)
	return writeFileAtomic(target, data, mode)
}

func writeJSONAtomic(target string, cookies []*network.Cookie, mode os.FileMode) error {
	data, err := json.MarshalIndent(struct {
		UpdatedAt time.Time         `json:"updated_at"`
		Cookies   []*network.Cookie `json:"cookies"`
	}{
		UpdatedAt: time.Now().UTC(),
		Cookies:   cookies,
	}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(target, append(data, '\n'), mode)
}

func writeFileAtomic(target string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".cookies-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	return os.Rename(tmpName, target)
}
