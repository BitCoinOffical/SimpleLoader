package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testAudioBase = "https://dgeft87wbj63p.cloudfront.net/vod/audio_only/"

func TestTwitchAudioRange(t *testing.T) {
	base, _ := url.Parse(testAudioBase + "index.m3u8")
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-MAP:URI=\"init-0.mp4\"\n")
	for i := range 1914 {
		fmt.Fprintf(&b, "#EXTINF:10.000,\n%d.mp4\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	for _, test := range []struct {
		start, end         float64
		first, last, count int
		skip               float64
	}{
		{0, 2866, 0, 286, 287, 0},
		{100.25, 120, 10, 11, 2, 0.25},
		{109, 110, 10, 10, 1, 9},
	} {
		r, e := parseAudioRange(base, []byte(b.String()), &mediaSection{Start: test.start, End: test.end})
		if e != nil || len(r.parts) != test.count+1 || r.parts[0] != testAudioBase+"init-0.mp4" || r.parts[1] != fmt.Sprintf("%s%d.mp4", testAudioBase, test.first) || r.parts[test.count] != fmt.Sprintf("%s%d.mp4", testAudioBase, test.last) || r.skip != test.skip || r.duration != test.end-test.start {
			t.Fatalf("range %+v parts=%d err=%v", test, len(r.parts), e)
		}
	}
	r, e := parseAudioRange(base, []byte(b.String()), nil)
	if e != nil || r.duration != 19140 || len(r.parts) != 1915 {
		t.Fatal("full recording", e)
	}
	for _, part := range []string{"#EXT-X-KEY:METHOD=AES-128\npart.ts", "https://unrelated.cloudfront.net/abc", "http://v.ttvnw.net/seg.ts", "//127.0.0.1/seg", "https://v.ttvnw.net:8080/a"} {
		if _, e := parseAudioRange(base, []byte("#EXTM3U\n#EXTINF:10,\n"+part+"\n#EXT-X-ENDLIST"), nil); e == nil {
			t.Fatal("accepted", part)
		}
	}
}

type audioTestTransport func(*http.Request) (*http.Response, error)

func (f audioTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testAudioResponse(s string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s)), ContentLength: int64(len(s)), Header: http.Header{}}
}

func TestTwitchRetriesOnlyIncompletePartInOrder(t *testing.T) {
	var calls [6]atomic.Int32
	origin := audioOrigin{client: &http.Client{Transport: audioTestTransport(func(req *http.Request) (*http.Response, error) {
		i := int(req.URL.Path[len(req.URL.Path)-1] - '0')
		n := calls[i].Add(1)
		if i == 2 && n == 1 {
			r := testAudioResponse("bad-prefix")
			r.ContentLength = 1000
			return r, nil
		}
		if i == 3 && n == 1 {
			r := testAudioResponse("unavailable")
			r.StatusCode = 503
			return r, nil
		}
		return testAudioResponse(fmt.Sprint(i)), nil
	})}}
	var parts []string
	for i := range calls {
		parts = append(parts, fmt.Sprintf("%s%d", testAudioBase, i))
	}
	var dst bytes.Buffer
	if e := origin.feed(context.Background(), parts, &dst); e != nil || dst.String() != "012345" {
		t.Fatalf("body=%q err=%v", dst.String(), e)
	}
	for i := range calls {
		want := int32(1)
		if i == 2 || i == 3 {
			want = 2
		}
		if calls[i].Load() != want {
			t.Fatalf("part %d fetched %d times", i, calls[i].Load())
		}
	}
}

func TestTwitchCancelPendingParts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var live atomic.Int32
	started := make(chan struct{}, 5)
	origin := audioOrigin{client: &http.Client{Transport: audioTestTransport(func(r *http.Request) (*http.Response, error) {
		live.Add(1)
		defer live.Add(-1)
		started <- struct{}{}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}}
	done := make(chan error, 1)
	parts := []string{testAudioBase, testAudioBase, testAudioBase, testAudioBase, testAudioBase}
	go func() { done <- origin.feed(ctx, parts, io.Discard) }()
	for range 4 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("workers did not start")
		}
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) || live.Load() != 0 || len(started) != 0 {
			t.Fatal(e, live.Load())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("workers still running")
	}
}

func TestTwitchPartialMP4Box(t *testing.T) {
	data := []byte("\x00\x00\x00\x08moof\x00\x00\x00\x0amdatOK")
	if !completeMP4(data) || completeMP4(data[:len(data)-1]) || completeMP4(data[:8]) || completeMP4([]byte("<html>error")) {
		t.Fatal("MP4 boundary check")
	}
}

func TestTwitchEncodeRange(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=600:sample_rate=48000", "-t", "10", "-c:a", "aac", "-b:a", "160k", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	o := audioOrigin{client: &http.Client{Transport: audioTestTransport(func(*http.Request) (*http.Response, error) { return testAudioResponse(string(data)), nil })}}
	var buf bytes.Buffer
	r := audioRange{parts: []string{testAudioBase + "part.mp4"}, skip: 1.75, duration: 3.25}
	n, err := o.encode(ctx, r, &buf)
	if err != nil || n != int64(buf.Len()) || n == 0 {
		t.Fatalf("encode n=%d: %v", n, err)
	}
	decode := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", "pipe:0", "-ac", "1", "-ar", "48000", "-f", "s16le", "pipe:1")
	decode.Stdin = &buf
	pcm, err := decode.Output()
	if d := float64(len(pcm)) / 96000; err != nil || d < 3.23 || d > 3.32 {
		t.Fatalf("decoded %.3fs: %v", d, err)
	}
	r.duration = 30
	if _, err = o.encode(ctx, r, io.Discard); err == nil {
		t.Fatal("truncated output accepted")
	}
}
