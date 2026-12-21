package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

func rutubeDenied(detail string) bool {
	msg := strings.ToLower(detail)
	return strings.Contains(msg, "http error 403") || strings.Contains(msg, "http error 401")
}

// Keep only validated public HLS renditions, never a raw extractor response,
// cookies, arbitrary headers or a fallback page URL. The native downloader
// retains its per-fragment retry policy and uses the same restricted proxy.
func rutubeInfo(formats []rawFormatMetadata, duration float64) []byte {
	type rendition struct {
		URL      string  `json:"url"`
		ID       string  `json:"format_id"`
		Protocol string  `json:"protocol"`
		Ext      string  `json:"ext"`
		Height   float64 `json:"height"`
		Width    float64 `json:"width"`
		TBR      float64 `json:"tbr"`
		VCodec   string  `json:"vcodec"`
		ACodec   string  `json:"acodec"`
	}
	if len(formats) == 0 || len(formats) > maxFormatsInReply {
		return nil
	}
	list := make([]rendition, 0, len(formats))
	for _, f := range formats {
		if f.Protocol != "m3u8_native" || f.Ext != "mp4" || !formatIDPattern.MatchString(f.FormatID) || len(f.URL) > 8192 ||
			(len(f.DRM) > 0 && string(f.DRM) != "false" && string(f.DRM) != "null") {
			return nil
		}
		u, err := url.Parse(f.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" || !strings.HasSuffix(u.Path, ".m3u8") {
			return nil
		}
		host := strings.ToLower(u.Hostname())
		if !strings.HasSuffix(host, ".rutube.ru") && !strings.HasSuffix(host, ".rtbcdn.ru") {
			return nil
		}
		list = append(list, rendition{f.URL, f.FormatID, f.Protocol, f.Ext, f.Height, f.Width, f.TBR, f.VCodec, f.ACodec})
	}
	data, err := json.Marshal(map[string]any{"id": "rutube", "title": "RUTUBE", "extractor": "rutube", "extractor_key": "Rutube", "is_live": false, "duration": duration, "formats": list})
	if err != nil || len(data) > 64<<10 {
		return nil
	}
	return data
}

// Use stdin instead of a JSON file or a signed URL on the command line.
// The next attempt always resolves the public page again after a failure.
func (h *VideoHandler) runPageStream(ctx context.Context, page string, attempt int, cmd *exec.Cmd, stage streamStage, name string, out io.Writer) (int64, error) {
	last := len(cmd.Args) - 1
	if attempt != 0 || siteOf(page) != "rutube" || last < 2 || cmd.Args[last] != page || cmd.Args[last-1] != "--" {
		return runStreamPipeline(ctx, cmd, stage, name, out)
	}
	key := sha256.Sum256([]byte(page))
	h.directMedia.mu.Lock()
	v := h.directMedia.items[key]
	h.directMedia.mu.Unlock()
	if len(v.rutube) == 0 || !time.Now().Before(v.expiry) {
		return runStreamPipeline(ctx, cmd, stage, name, out)
	}
	cmd.Args[last-1], cmd.Args[last] = "--load-info-json", "-"
	cmd.Stdin = bytes.NewReader(v.rutube)
	n, err := runStreamPipeline(ctx, cmd, stage, name, out)
	if err != nil || n == 0 {
		h.directMedia.remove(key, v.expiry)
	}
	return n, err
}
