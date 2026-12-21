package validators

import "testing"

func TestSourceAliases(t *testing.T) {
	for in, want := range map[string]string{
		"de.pinterest.com/pin/name--123456/":                                       "www.pinterest.com/pin/123456/",
		"pinterest.co.uk/pin/123456":                                               "www.pinterest.com/pin/123456/",
		"pinterest.de/pin/123456":                                                  "www.pinterest.com/pin/123456/",
		"www.youtube-nocookie.com/embed/YE7VzlLtp-4":                               "www.youtube.com/watch?v=YE7VzlLtp-4",
		"player.twitch.tv/?video=v123":                                             "www.twitch.tv/videos/123",
		"go.twitch.tv/videos/123":                                                  "www.twitch.tv/videos/123",
		"m.tiktok.com/v/123456.html":                                               "www.tiktok.com/share/video/123456",
		"www.tiktokv.com/embed/123456":                                             "www.tiktok.com/share/video/123456",
		"live.vkvideo.ru/test/record/f5e6e3b5-dc52-4d14-965d-0680dd2882da/records": "live.vkvideo.ru/test/record/f5e6e3b5-dc52-4d14-965d-0680dd2882da",
		"rutube.ru/play/embed/6722881?x=y":                                         "rutube.ru/play/embed/6722881",
		"r2be.ru/4LfqjGC?r=wd":                                                     "r2be.ru/4LfqjGC",
	} {
		if got, err := NormalizeSourceURL("https://" + in); err != nil || got != "https://"+want {
			t.Errorf("%s -> %s %v", in, got, err)
		}
	}
	for _, in := range []string{"vk.cc.evil.org/123", "ru.pinterest.com.example.org/pin/123456", "player.twitch.tv/?video=v1&video=v2", "live.vkvideo.ru/test", "www.tiktokv.com/redirect", "instagram.com/share/../abc"} {
		if _, err := NormalizeSourceURL("https://" + in); err == nil {
			t.Error(in)
		}
	}
}
func TestShareTargets(t *testing.T) {
	for short, dst := range map[string]string{"https://vk.cc/abcdef": "https://vkontakte.ru/away.php?to=https%3A%2F%2Fvk.ru%2Fclip-128776180_456257020", "https://www.instagram.com/share/reel/abcdef": "/reel/DHLYHCryI9u/?foo=1"} {
		if _, err := ResolveShareTarget(short, dst); err != nil {
			t.Error(dst, err)
		}
		for _, bad := range []string{short, "https://youtu.be/YE7VzlLtp-4", "https://vk.com/away.php?to=https://example.com", "https://127.0.0.1/", "//example.org/reel/abc/", "https://vk.cc/xyz"} {
			if _, err := ResolveShareTarget(short, bad); err == nil {
				t.Error(short, bad)
			}
		}
	}
}
