package handlers

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestDirectSources(t *testing.T) {
	const base = "https://www.instagram.com/reel/abcd/"
	const media = "https://scontent.cdninstagram.com/movie.mp4"
	const soundtrack = "https://scontent.fbcdn.net/movie.m4a"
	for _, s := range []string{"http://scontent.cdninstagram.com/", "https://cdninstagram.com.example.org/video", "https://notfbcdn.net/x", "https://user@x.fbcdn.net/m", "https://x.fbcdn.net:8443/media"} {
		if validDirectMedia("instagram", s) {
			t.Errorf("accepted %q", s)
		}
	}
	h := &VideoHandler{}
	entries := []rawFormatMetadata{{Protocol: "https", URL: media, Ext: "mp4"}, {Protocol: "https", URL: soundtrack, Ext: "m4a", VCodec: "none"}, {Protocol: "https", URL: "https://cdn.example.org/test", Ext: "mp4"}}
	h.directMedia.remember("https://rutube.ru/video/3eac3b4561676c17df9132a9a1e62e3e/", entries, 15)
	h.directMedia.remember(base, entries, 0)
	if len(h.directMedia.items) != 0 {
		t.Fatal("cached invalid media")
	}
	h.directMedia.remember(base, entries, 15)
	key := sha256.Sum256([]byte(base))
	v := h.directMedia.items[key]
	if v.video != media || v.audio != soundtrack {
		t.Fatal("wrong media selected")
	}
	if _, _, used := h.streamCachedMedia(context.Background(), base, true, &mediaSection{End: 18}, io.Discard); used {
		t.Fatal("out of range")
	}
	h.directMedia.remove(key, time.Time{})
	if len(h.directMedia.items) != 1 {
		t.Fatal("stale timer")
	}
	h.directMedia.remove(key, v.expiry)
	if len(h.directMedia.items) != 0 {
		t.Fatal("entry not removed")
	}
	for i := 0; i < 70; i++ {
		h.directMedia.remember(fmt.Sprintf("%s?ref=%d", base, i), entries, 15)
	}
	if len(h.directMedia.items) != 64 {
		t.Fatal("cache capacity")
	}
}

func TestSocialCDNUsesProgressiveMP4(t *testing.T) {
	for _, source := range []string{"https://vk.ru/clip-128776180_456257020", "https://vkvideo.ru/video-179281441_456240013"} {
		var links directLinks
		const valid = "https://vkvd640.okcdn.ru/stream.mp4"
		entries := []rawFormatMetadata{{URL: valid, Ext: "mp4", Protocol: "https"}, {URL: "https://vd560.okcdn.ru/list.m3u8", Ext: "mp4", Protocol: "m3u8_native"}, {URL: "https://x.fbcdn.net/movie.mp4", Ext: "mp4", Protocol: "https"}}
		links.remember(source, entries, 15)
		value := links.items[sha256.Sum256([]byte(source))]
		if value.video != valid || value.audio != valid {
			t.Fatalf("invalid format for %s", source)
		}
	}
}
