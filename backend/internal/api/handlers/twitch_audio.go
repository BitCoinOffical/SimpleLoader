package handlers

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BitCoinOffical/SimpleLoader/internal/security/egressproxy"
	"go.uber.org/zap"
)

// Use the VOD audio rendition. yt-dlp resolves the public playlist once.
// The proxy still validates every connection. Only complete segments enter
// the one continuous MP3 encoder, so retrying one cannot duplicate audio.
var twitchVODPath = regexp.MustCompile(`^/videos/[0-9]+/?$`)
var twitchInitMap = regexp.MustCompile(`^#EXT-X-MAP:URI="([^"]+)"$`)
var errUnsupportedHLS = errors.New("unsupported Twitch playlist")

func isTwitchVOD(source string) bool {
	u, err := url.Parse(source)
	return err == nil && isTwitchSource(source) && twitchVODPath.MatchString(u.Path)
}

func twitchCDN(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && egressproxy.IsAllowedEgressHost(strings.ToLower(u.Hostname()))
}

type audioRange struct {
	parts          []string
	skip, duration float64
}

func parseAudioRange(base *url.URL, body []byte, section *mediaSection) (audioRange, error) {
	var r audioRange
	start, end := 0.0, math.Inf(1)
	if section != nil {
		start, end = section.Start, section.End
	}
	var offset, seconds float64
	var init string
	ended := false
	playlist := strings.TrimSpace(string(body))
	if !strings.HasPrefix(playlist, "#EXTM3U") {
		return r, errUnsupportedHLS
	}
	for raw := range strings.SplitSeq(playlist, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "":
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			match := twitchInitMap.FindStringSubmatch(line)
			if match == nil || offset > 0 {
				return r, errUnsupportedHLS
			}
			u, e := base.Parse(match[1])
			if e != nil || !twitchCDN(u) {
				return r, errUnsupportedHLS
			}
			init = u.String()
		case strings.HasPrefix(line, "#EXT-X-KEY:"), strings.HasPrefix(line, "#EXT-X-BYTERANGE:"), line == "#EXT-X-GAP", line == "#EXT-X-DISCONTINUITY":
			return r, errUnsupportedHLS
		case line == "#EXT-X-ENDLIST":
			ended = true
		case strings.HasPrefix(line, "#EXTINF:"):
			value, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			n, e := strconv.ParseFloat(value, 64)
			if e != nil || math.IsNaN(n) || n <= 0 || n > 60 || seconds != 0 {
				return r, errUnsupportedHLS
			}
			seconds = n
		case strings.HasPrefix(line, "#"):
		default:
			if seconds == 0 || ended {
				return r, errUnsupportedHLS
			}
			if offset+seconds > start && offset < end {
				u, e := base.Parse(line)
				if e != nil || !twitchCDN(u) {
					return r, errUnsupportedHLS
				}
				if len(r.parts) == 0 {
					r.skip = start - offset
					if init != "" {
						r.parts = append(r.parts, init)
					}
				}
				r.parts = append(r.parts, u.String())
			}
			offset += seconds
			seconds = 0
		}
	}
	if !ended || len(r.parts) == 0 || seconds != 0 {
		return r, errUnsupportedHLS
	}
	if section != nil && end > offset+0.25 {
		return r, errors.New("requested range exceeds playlist duration")
	}
	r.duration = min(offset, end) - start
	return r, nil
}

func (h *VideoHandler) audioPlaylist(ctx context.Context, source string) (*url.URL, error) {
	child, cancel := context.WithTimeout(ctx, infoTimeout)
	defer cancel()
	cmd := newDownloader(h.proxyURL).Format("bestaudio[protocol^=m3u8]/worst[protocol^=m3u8]").DumpJSON().BuildCommand(child, source)
	prepareDownloaderProcess(cmd)
	cmd.Cancel = func() error { killDownloaderProcess(cmd); return nil }
	info, diag := &cappedBuffer{limit: int(maxInfoBytes)}, &tailBuffer{limit: maxStderrBytes}
	cmd.Stdout, cmd.Stderr = info, diag
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("Twitch metadata%s", processFailureDetail("yt-dlp", err, diag))
	}
	var meta struct {
		URL  string `json:"url"`
		Live bool   `json:"is_live"`
	}
	if json.Unmarshal([]byte(info.String()), &meta) != nil || meta.Live {
		return nil, errUnsupportedHLS
	}
	u, err := url.Parse(meta.URL)
	if err != nil || !twitchCDN(u) {
		return nil, errors.New("invalid Twitch playlist destination")
	}
	return u, nil
}

type audioOrigin struct {
	client *http.Client
	logger *zap.Logger
}

// Reject truncated top-level boxes before feeding fragmented MP4 to FFmpeg.
// A short chunked response may be missing its tail even without a read error.
func completeMP4(data []byte) bool {
	hasPayload := false
	for len(data) > 0 {
		if len(data) < 8 {
			return false
		}
		size := uint64(binary.BigEndian.Uint32(data))
		switch size {
		case 0:
			size = uint64(len(data))
		case 1:
			if len(data) < 16 {
				return false
			}
			size = binary.BigEndian.Uint64(data[8:])
			if size < 16 {
				return false
			}
		}
		if size < 8 || size > uint64(len(data)) {
			return false
		}
		switch string(data[4:8]) {
		case "mdat", "moov":
			hasPayload = true
		}
		data = data[size:]
	}
	return hasPayload
}

func (o audioOrigin) get(ctx context.Context, addr string, index int) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if o.logger != nil {
				o.logger.Warn("Retrying Twitch HLS part", zap.Int("part", index), zap.Int("retry", attempt), zap.Error(last))
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 400 * time.Millisecond):
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil || !twitchCDN(req.URL) {
			return nil, errors.New("invalid Twitch segment destination")
		}
		res, err := o.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = errors.New("Twitch CDN network failure")
			continue
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			last = fmt.Errorf("Twitch CDN HTTP %d", res.StatusCode)
			if res.StatusCode < 500 && res.StatusCode != 408 && res.StatusCode != 429 {
				break
			}
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
		res.Body.Close()
		if len(b) > 2<<20 {
			return nil, errUnsupportedHLS
		}
		valid := len(b) > 0 && (res.ContentLength < 0 || int64(len(b)) == res.ContentLength)
		if strings.HasSuffix(strings.ToLower(req.URL.Path), ".mp4") {
			valid = valid && completeMP4(b)
		}
		if readErr == nil && valid {
			return b, nil
		}
		last = errors.New("incomplete Twitch HLS response")
	}
	return nil, fmt.Errorf("part %d: %w", index, last)
}

// Sliding window, bounded even when the first segment stalls or the
// downstream client is slow. Results are consumed in playlist order.
func (o audioOrigin) feed(ctx context.Context, parts []string, w io.Writer) error {
	child, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	type result struct {
		data []byte
		err  error
	}
	const window = 4
	var slots [window]chan result
	launch := func(i int) {
		ch := make(chan result, 1)
		slots[i%window] = ch
		wg.Go(func() {
			b, err := o.get(child, parts[i], i)
			ch <- result{b, err}
		})
	}
	for i := 0; i < min(window, len(parts)); i++ {
		launch(i)
	}
	for i := range parts {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part := <-slots[i%window]:
			if part.err != nil {
				return part.err
			}
			if _, err := w.Write(part.data); err != nil {
				// atrim may finish partway through the final segment. The encoder
				// exit code and its duration check below still have to succeed.
				if i == len(parts)-1 && errors.Is(err, syscall.EPIPE) {
					return nil
				}
				return err
			}
			if i+window < len(parts) {
				launch(i + window)
			}
		}
	}
	return nil
}

func (o audioOrigin) encode(ctx context.Context, r audioRange, out io.Writer) (int64, error) {
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	filter := fmt.Sprintf("asetpts=N/SR/TB,atrim=start=%.6f:duration=%.6f,asetpts=PTS-STARTPTS", r.skip, r.duration)
	cmd := exec.CommandContext(child, "/usr/bin/ffmpeg", "-v", "error", "-nostdin", "-nostats",
		"-progress", "pipe:2", "-threads", "1", "-protocol_whitelist", "pipe",
		"-i", "pipe:0", "-map", "0:a:0", "-vn", "-af", filter,
		"-codec:a", "libmp3lame", "-q:a", "2", "-f", "mp3", "pipe:1")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	log := &tailBuffer{limit: maxStderrBytes}
	dst := &maxBytesWriter{writer: out, limit: maxDownloadBytes}
	cmd.Stderr, cmd.Stdout = log, dst
	input, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		return 0, err
	}
	done := make(chan error, 1)
	go func() {
		e := o.feed(child, r.parts, input)
		input.Close()
		done <- e
	}()
	waitErr := cmd.Wait()
	cancel()
	feedErr := <-done
	if ctx.Err() != nil {
		return dst.written, ctx.Err()
	}
	if feedErr != nil {
		return dst.written, feedErr
	}
	if waitErr != nil {
		return dst.written, fmt.Errorf("Twitch MP3 encoder%s", processFailureDetail("ffmpeg", waitErr, log))
	}
	var micros int64
	for line := range strings.SplitSeq(log.String(), "\n") {
		if v, ok := strings.CutPrefix(line, "out_time_us="); ok {
			micros, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	actual := float64(micros) / 1e6
	if actual <= 0 || math.Abs(actual-r.duration) > 0.5 {
		return dst.written, fmt.Errorf("unexpected Twitch MP3 duration %.3fs of %.3fs", actual, r.duration)
	}
	return dst.written, nil
}

func (h *VideoHandler) streamTwitchAudio(ctx context.Context, source string, section *mediaSection, out io.Writer) (int64, error) {
	proxy, err := url.Parse(h.proxyURL)
	if err != nil || proxy.Scheme != "http" || proxy.Host == "" {
		return 0, errors.New("missing Twitch proxy")
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxy), MaxConnsPerHost: 4, MaxIdleConnsPerHost: 4, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 8 * time.Second}
	defer transport.CloseIdleConnections()
	origin := audioOrigin{client: &http.Client{Transport: transport, Timeout: 18 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, logger: h.logger}
	return h.retryStartup(ctx, out, func(child context.Context, dst io.Writer, _ int) (int64, error) {
		u, e := h.audioPlaylist(child, source)
		if e != nil {
			return 0, e
		}
		body, e := origin.get(child, u.String(), -1)
		if e != nil {
			return 0, e
		}
		r, e := parseAudioRange(u, body, section)
		if e != nil {
			return 0, e
		}
		return origin.encode(child, r, dst)
	}, 95*time.Second, 700*time.Millisecond)
}
