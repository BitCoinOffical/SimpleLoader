package handlers

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lrstanley/go-ytdlp"
)

func siteOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "rutube.ru" {
		return "rutube"
	}
	for _, s := range []string{"instagram.com", "instagr.am"} {
		if host == s || strings.HasSuffix(host, "."+s) {
			return "instagram"
		}
	}
	return ""
}

func socialOptions(cmd *ytdlp.Command, site, id string, audio bool, section *mediaSection, attempt int) {
	cmd.SocketTimeout(25)
	if site == "instagram" && section != nil {
		// Some Reels expose duration only inside the MP4, not in the page JSON.
		cmd.UnsetMatchFilters().MatchFilters(fmt.Sprintf("!is_live&duration>=?%.3f", section.End))
	}
	if id != "" {
		return
	}
	if site == "rutube" {
		// Prefer a single rendition with sound. Retry against the other CDN.
		// Never change an explicitly selected format.
		pick := "best"
		if audio {
			// Avoid pulling HD video when there is no separate audio track.
			pick = "worst"
		}
		hls := pick + "[protocol^=m3u8]"
		selector := hls + "/best"
		if attempt > 0 {
			selector = hls + "[url*='.rtbcdn.ru/']/" + selector
		} else if audio {
			selector = "bestaudio/" + hls + "[url*='.rutube.ru/']/" + selector
		}
		cmd.Format(selector)
		return
	}
	selector := "best[protocol=https][ext=mp4]/best"
	if audio {
		if section == nil && attempt == 0 {
			selector = "bestaudio/" + selector
		} else {
			selector += "/bestaudio"
		}
	}
	cmd.Format(selector)
}

// Read only standard, bounded ISO BMFF boxes. No media decoding or disk file.
func mp4Duration(data []byte) float64 {
	box := func(data []byte, key string) []byte {
		for len(data) >= 8 {
			size := int(binary.BigEndian.Uint32(data))
			if size < 8 || size > len(data) {
				break
			}
			if string(data[4:8]) == key {
				return data[8:size]
			}
			data = data[size:]
		}
		return nil
	}
	hdr := box(box(data, "moov"), "mvhd")
	var duration, scale uint64
	switch {
	case len(hdr) >= 20 && hdr[0] == 0:
		scale = uint64(binary.BigEndian.Uint32(hdr[12:16]))
		duration = uint64(binary.BigEndian.Uint32(hdr[16:20]))
	case len(hdr) >= 32 && hdr[0] == 1:
		scale = uint64(binary.BigEndian.Uint32(hdr[20:24]))
		duration = binary.BigEndian.Uint64(hdr[24:32])
	}
	if scale == 0 || duration == 0 || duration > maxVideoPosition*scale {
		return 0
	}
	return float64(duration) / float64(scale)
}

func (h *VideoHandler) reelDuration(ctx context.Context, formats []rawFormatMetadata) float64 {
	proxy, err := url.Parse(h.proxyURL)
	if err != nil || proxy.Scheme != "http" || proxy.Host == "" {
		return 0
	}
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 9 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, f := range formats {
		if f.Ext != "mp4" || f.VCodec == "none" || f.ACodec == "none" || !validDirectMedia("instagram", f.URL) {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Range", "bytes=0-524287")
		resp, err := client.Do(req)
		if err != nil {
			return 0
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 && resp.StatusCode != 206 {
			return 0
		}
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, io.LimitReader(resp.Body, 512<<10))
		return mp4Duration(buf.Bytes())
	}
	return 0
}
