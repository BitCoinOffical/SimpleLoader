package validators

import "testing"

func TestTikTokPhoto(t *testing.T) {
	got, err := NormalizeSourceURL("https://www.tiktok.com/@creator/photo/7536151447012986120?lang=en")
	if err != nil || got != "https://www.tiktok.com/@creator/video/7536151447012986120" {
		t.Fatal(got, err)
	}
}
