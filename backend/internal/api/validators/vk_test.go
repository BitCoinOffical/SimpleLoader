package validators

import "testing"

func TestVKSourceLinks(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"https://vk.ru/clip-74006511_456247211?c=1", "https://vk.ru/clip-74006511_456247211"},
		{"https://www.vk.ru/clips?z=clip-74006511_456247211%2Ffeed", "https://vk.ru/clip-74006511_456247211"},
		{"https://m.vk.ru/clip30014565_456240946", "https://m.vk.ru/clip30014565_456240946"},
		{"https://www.vk.com/clips-74006511?z=clip-74006511_456247211", "https://vk.com/clip-74006511_456247211"},
		{"https://vk.com/?z=clip1234_56789", "https://vk.com/clip1234_56789"},
		{"https://www.vkvideo.ru/video-99_106?list=ln-123&ref=home", "https://vkvideo.ru/video-99_106?list=ln-123"},
		{"https://m.vkvideo.ru/clip/-44_33", "https://m.vkvideo.ru/clip-44_33"},
		{"https://vk.ru/feed?z=video-77_18%2Fclub77", "https://vk.ru/video-77_18"},
		{"https://vk.com/video_ext.php?oid=-44&id=37&hash=abc", "https://vk.com/video_ext.php?oid=-44&id=37&hash=abc"},
		{"https://www.youtube.com/watch?v=abc&z=clip-11_22", "https://www.youtube.com/watch?v=abc&z=clip-11_22"},
		{"https://vk.ru/clips", ""},
		{"https://vk.ru/clips?z=https%3A%2F%2Fexample.org", ""},
		{"https://vk.ru/clips?z=clip-33_44a", ""},
		{"https://vk.ru.invalid/clip-1_2", ""},
		{"https://vk.ru:1234/clip-1_2", ""},
		{"https://other.vk.ru/clip-1_2", ""},
		{"https://user@vk.ru/clip-1_2", ""},
		{"http://vk.ru/clip-1_2", ""},
	} {
		got, err := NormalizeSourceURL(tc.source)
		if (err != nil) != (tc.want == "") || got != tc.want {
			t.Errorf("%s => %q, %v; want %q", tc.source, got, err, tc.want)
		}
	}
}
