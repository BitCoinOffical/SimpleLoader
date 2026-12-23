package handlers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const wdBase = "https://save.brianrianrehan.com/api/v1/"

var wdID = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
var wdUnavailable = errors.New("YouTube backup unavailable")

func wdKey(source string) string {
	if os.Getenv("SL_WEBDOWNLOADER") != "1" {
		return ""
	}
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	path := strings.Trim(u.Path, "/")
	var key string
	switch strings.ToLower(u.Hostname()) {
	case "youtu.be":
		key = path
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		kind, id, _ := strings.Cut(path, "/")
		if path == "watch" && len(u.Query()["v"]) == 1 {
			key = u.Query().Get("v")
		} else if kind == "shorts" || kind == "embed" || kind == "v" {
			key = id
		}
	}
	if !wdID.MatchString(key) {
		return ""
	}
	return key
}

type wdEntry struct {
	expires   time.Time
	info      map[string]any
	qualities map[string]string
}
type wdCache struct {
	sync.Mutex
	entries map[string]*wdEntry
	pause   time.Time
}

func (w *wdCache) get(key string) *wdEntry {
	w.Lock()
	defer w.Unlock()
	if v := w.entries[key]; v != nil && time.Now().Before(v.expires) {
		return v
	}
	return nil
}
func (w *wdCache) put(key string, v *wdEntry) {
	w.Lock()
	defer w.Unlock()
	if w.entries == nil {
		w.entries = make(map[string]*wdEntry)
	}
	for k, e := range w.entries {
		if time.Now().After(e.expires) {
			delete(w.entries, k)
		}
	}
	if len(w.entries) >= 256 {
		for k := range w.entries {
			delete(w.entries, k)
			break
		}
	}
	w.entries[key] = v
}
func (h *VideoHandler) wdPost(ctx context.Context, key, path string, params map[string]string) (io.ReadCloser, error) {
	if !wdID.MatchString(key) || h.shares.client == nil {
		return nil, wdUnavailable
	}
	h.wd.Lock()
	paused := time.Now().Before(h.wd.pause)
	h.wd.Unlock()
	if paused {
		return nil, wdUnavailable
	}
	params["url"] = "https://www.youtube.com/watch?v=" + key
	body, _ := json.Marshal(params)
	req, err := http.NewRequestWithContext(ctx, "POST", wdBase+path, bytes.NewReader(body))
	if err != nil {
		return nil, wdUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SimpleLoader/1.0")
	// Use the restricted transport, with no cookies, credentials or redirects.
	client := http.Client{Transport: h.shares.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, wdUnavailable
	}
	if res.StatusCode == 429 {
		delay, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		h.wd.Lock()
		h.wd.pause = time.Now().Add(time.Duration(min(max(delay, 60), 3600)) * time.Second)
		h.wd.Unlock()
	}
	if res.StatusCode != 200 || res.ContentLength > maxDownloadBytes {
		res.Body.Close()
		return nil, wdUnavailable
	}
	return res.Body, nil
}

func (h *VideoHandler) wdInfo(ctx context.Context, key string) (*wdEntry, error) {
	if entry := h.wd.get(key); entry != nil {
		return entry, nil
	}
	r, err := h.wdPost(ctx, key, "info", map[string]string{})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var reply struct {
		Success bool
		Data    struct {
			ID, Title                                string
			DurationSeconds                          float64
			IsLive, AgeRestricted, IsPrivate, HasDRM bool
			AgeLimit                                 int
			Availability                             string
			Formats                                  []struct {
				Height   int
				HasVideo bool
			}
		}
	}
	if json.NewDecoder(io.LimitReader(r, 2<<20)).Decode(&reply) != nil {
		return nil, wdUnavailable
	}
	d := reply.Data
	if !reply.Success || d.ID != key || d.Title == "" || len(d.Title) > 4096 || d.DurationSeconds <= 0 || d.DurationSeconds > maxVideoPosition || d.IsLive || d.IsPrivate || d.AgeRestricted || d.AgeLimit > 0 || d.HasDRM || (d.Availability != "" && d.Availability != "public") {
		return nil, wdUnavailable
	}
	choices := map[string]string{"": "best"}
	var formats []map[string]any
	maxHeight := 0
	for _, f := range d.Formats {
		if !f.HasVideo {
			continue
		}
		maxHeight = max(f.Height, maxHeight)
		switch f.Height {
		case 144, 360, 480, 720, 1080:
		default:
			continue
		}
		id := "wd" + strconv.Itoa(f.Height)
		if choices[id] != "" {
			continue
		}
		choices[id] = strconv.Itoa(f.Height) + "p"
		formats = append(formats, map[string]any{"format_id": id, "height": f.Height, "ext": "mp4"})
	}
	if maxHeight > 0 && maxHeight <= 4320 && choices["wd"+strconv.Itoa(maxHeight)] == "" {
		id := "wd" + strconv.Itoa(maxHeight)
		choices[id] = "best"
		formats = append(formats, map[string]any{"format_id": id, "height": maxHeight, "ext": "mp4"})
	}
	if len(formats) == 0 {
		return nil, wdUnavailable
	}
	e := &wdEntry{time.Now().Add(time.Hour), map[string]any{"title": d.Title, "duration": d.DurationSeconds, "formats": formats, "thumbnail": "https://i.ytimg.com/vi/" + key + "/hqdefault.jpg"}, choices}
	h.wd.put(key, e)
	return e, nil
}

func (h *VideoHandler) wdStream(ctx context.Context, key, format string, audio bool, section *mediaSection, preview bool, dst io.Writer) (int64, error) {
	e := h.wd.get(key)
	if e == nil {
		return 0, wdUnavailable
	}
	quality, ok := e.qualities[format]
	if !ok {
		return 0, wdUnavailable
	}
	params := map[string]string{"format": "video", "outputFormat": "mp4", "quality": quality}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	timer := time.AfterFunc(110*time.Second, cancel)
	defer timer.Stop()
	body, err := h.wdPost(ctx, key, "download?wait=true&download=true", params)
	if err != nil {
		return 0, err
	}
	defer body.Close()
	reader := bufio.NewReader(io.LimitReader(body, maxDownloadBytes+1))
	head, err := reader.Peek(12)
	if err != nil {
		return 0, wdUnavailable
	}
	if string(head[4:8]) != "ftyp" {
		return 0, wdUnavailable
	}
	timer.Stop()
	if section == nil && !audio {
		return copyMediaStream(dst, io.LimitReader(reader, maxDownloadBytes))
	}
	if section == nil {
		section = &mediaSection{Start: 0, End: e.info["duration"].(float64) + 2}
	}
	if section.Start < 0 || section.Start >= e.info["duration"].(float64) || section.End <= section.Start {
		return 0, wdUnavailable
	}
	args := []string{"-v", "error", "-nostdin", "-protocol_whitelist", "pipe", "-threads", "2", "-i", "pipe:0", "-ss", fmt.Sprintf("%.3f", section.Start), "-t", fmt.Sprintf("%.3f", section.End-section.Start), "-map_metadata", "-1"}
	if audio {
		args = append(args, "-map", "0:a:0", "-c:a", "libmp3lame", "-b:a", "192k", "-f", "mp3")
	} else {
		args = append(args, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-preset", "veryfast", "-threads", "2", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+frag_keyframe+empty_moov+default_base_moof", "-f", "mp4")
		if preview {
			args = append(args, "-vf", "scale=-2:min(480\\,ih)")
		}
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(args, "pipe:1")...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err = cmd.Start(); err != nil {
		return 0, err
	}
	go func() { defer in.Close(); _, _ = copyMediaStream(in, reader) }()
	n, err := copyMediaStream(dst, out)
	if err != nil {
		cancel()
	}
	wait := cmd.Wait()
	if err != nil {
		return n, err
	}
	if wait != nil || n == 0 {
		return n, wdUnavailable
	}
	return n, nil
}
