package validators

import "testing"

func TestOKSource(t *testing.T) {
	for _, host := range []string{"ok.ru", "odnoklassniki.ru"} {
		u, err := NormalizeSourceURL("https://m." + host + "/video/20079905452")
		if err != nil || u != "https://"+host+"/video/20079905452" {
			t.Errorf("%s %v", u, err)
		}
	}
	for _, u := range []string{"https://notok.ru/video/5", "https://ok.ru.example.org/video/5", "https://vkvd640.okcdn.ru/video/5"} {
		if _, err := NormalizeSourceURL(u); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
}
