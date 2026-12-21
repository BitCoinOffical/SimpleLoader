package validators

import "testing"

func TestRutubeLinks(t *testing.T) {
	const id = "3eac3b4561676c17df9132a9a1e62e3e"
	const want = "https://rutube.ru/video/" + id + "/"
	for _, source := range []string{
		want, "https://m.rutube.ru/shorts/" + id + "/?share=1",
		"https://www.rutube.ru/play/embed/" + id,
		"https://RUTUBE.RU:443/embed/" + id + "/?pl_id=90",
	} {
		got, err := NormalizeSourceURL(source)
		if got != want || err != nil {
			t.Errorf("%s => %q, %v", source, got, err)
		}
	}
	for _, source := range []string{
		"https://ok.ru/video/12", "https://m.odnoklassniki.ru/video/12",
		"https://vkvd640.okcdn.ru/video/12", "https://www.ok.ru/video/12",
		"https://rutube.ru/channel/3/", "https://rutube.ru/shorts/123",
		"https://rutube.ru/video/private/" + id + "/", "https://rutube.ru/live/video/" + id,
		"https://rutube.ru/video/" + id + "a", want + "extra",
		"https://rutube.ru.example.org/video/" + id, "https://river-1.rutube.ru/video/" + id,
		"https://cdn.rtbcdn.ru/video/" + id, "https://rutube.ru:8000/video/" + id,
		"http://rutube.ru/video/" + id, "https://user@rutube.ru/video/" + id,
	} {
		if got, err := NormalizeSourceURL(source); err == nil {
			t.Errorf("accepted %q as %q", source, got)
		}
	}
}

func TestRutubeShortLinks(t *testing.T) {
	const code = "AbC123x"
	for _, source := range []string{"https://r2be.ru/" + code + "?r=wd", "https://R2BE.RU:443/" + code + "/?r=wm", "https://r2be.ru/" + code} {
		if got, err := NormalizeSourceURL(source); err != nil || got != "https://r2be.ru/"+code {
			t.Fatalf("%q -> %q, %v", source, got, err)
		}
	}
	for _, source := range []string{"https://r2be.ru/", "https://r2be.ru/AbC/123", "http://r2be.ru/AbC123x", "https://r2be.ru.example.org/AbC123x", "https://r2be.ru:444/AbC123x", "https://r2be.ru/AbC%2F123", "https://other.r2be.ru/AbC123x"} {
		if got, err := NormalizeSourceURL(source); err == nil {
			t.Fatalf("accepted %q as %q", source, got)
		}
	}
}
