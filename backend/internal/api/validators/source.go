package validators

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/BitCoinOffical/SimpleLoader/internal/platforms"
)

var (
	ErrRecording    = errors.New("expected an individual recording")
	pinPath         = regexp.MustCompile(`^/pin/(?:[^/]+--)?([0-9]{5,30})/?$`)
	youtubeEmbed    = regexp.MustCompile(`^/embed/([A-Za-z0-9_-]{11})/?$`)
	twitchRecording = regexp.MustCompile(`^v?([0-9]{1,20})$`)
	twitchGo        = regexp.MustCompile(`^/(?:videos/[0-9]+|(?:[A-Za-z0-9_]+/)?clip/[A-Za-z0-9_-]+|[A-Za-z0-9_]+/v(?:ideo)?/[0-9]+)/?$`)
	vkRecording     = regexp.MustCompile(`^/([A-Za-z0-9_.-]{1,100})/record/([a-fA-F0-9]{8}(?:-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12})(?:/records)?/?$`)
	vkShareCode     = regexp.MustCompile(`^/([A-Za-z0-9_-]{3,64})/?$`)
	instagramShare  = regexp.MustCompile(`^/share/(?:reels?/|p/)?[a-zA-Z0-9_-]{3,128}/?$`)
	instagramPost   = regexp.MustCompile(`^/(?:[A-Za-z0-9_.]+/)?(?:reels?|p|tv)/[a-zA-Z0-9_-]{3,128}/?$`)
	tikPost         = regexp.MustCompile(`^/(@[A-Za-z0-9._-]{1,64}|share)/(?:video|photo)/([0-9]{5,24})/?$`)
	tikMobile       = regexp.MustCompile(`^/(?:v|embed|embed/v2|video)/([0-9]{5,24})(?:\.html)?/?$`)
	tikShort        = regexp.MustCompile(`^/t/([A-Za-z0-9_-]{3,80})/?$`)
)

// NormalizeSourceURL runs before metadata, downloads, previews and ZIP.
// Convert alternate input domains to known platform URLs locally, so the
// proxy need not allow every country site or embedded player.
func NormalizeSourceURL(source string) (string, error) {
	u, err := ParseAllowedURL(source)
	if err != nil {
		return "", err
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	path := u.EscapedPath()
	switch host {
	case "r2be.ru":
		return normalizeRutubeShort(u)
	case "rutube.ru", "www.rutube.ru", "m.rutube.ru":
		return normalizeRutube(u)
	case "vk.cc":
		if m := vkShareCode.FindStringSubmatch(path); m != nil {
			return "https://vk.cc/" + m[1], nil
		}
		return "", ErrRecording
	case "live.vkvideo.ru":
		if m := vkRecording.FindStringSubmatch(path); m != nil {
			return "https://live.vkvideo.ru/" + m[1] + "/record/" + strings.ToLower(m[2]), nil
		}
		return "", ErrRecording
	case "youtube-nocookie.com", "www.youtube-nocookie.com":
		if m := youtubeEmbed.FindStringSubmatch(path); m != nil {
			return "https://www.youtube.com/watch?v=" + m[1], nil
		}
		return "", ErrRecording
	case "player.twitch.tv":
		ids := u.Query()["video"]
		if len(ids) == 1 {
			if m := twitchRecording.FindStringSubmatch(ids[0]); m != nil {
				return "https://www.twitch.tv/videos/" + m[1], nil
			}
		}
		return "", ErrRecording
	case "go.twitch.tv":
		if !twitchGo.MatchString(path) {
			return "", ErrRecording
		}
		return "https://www.twitch.tv" + path, nil
	case "www.instagram.com", "instagram.com", "instagr.am":
		if strings.HasPrefix(path, "/share/") {
			if !instagramShare.MatchString(path) {
				return "", ErrRecording
			}
			return "https://www.instagram.com" + path, nil
		}
		if host == "instagr.am" && instagramPost.MatchString(path) {
			return "https://www.instagram.com" + path, nil
		}
	case "m.tiktok.com", "tiktok.com", "www.tiktok.com", "www.tiktokv.com":
		if m := tikPost.FindStringSubmatch(path); m != nil {
			return "https://www.tiktok.com/" + m[1] + "/video/" + m[2], nil
		}
		if m := tikMobile.FindStringSubmatch(path); m != nil {
			return "https://www.tiktok.com/share/video/" + m[1], nil
		}
		if m := tikShort.FindStringSubmatch(path); m != nil {
			return "https://www.tiktok.com/t/" + m[1] + "/", nil
		}
		if host == "www.tiktokv.com" {
			return "", ErrRecording
		}
	}
	if isVKHost(host) {
		return normalizeVK(u, host, source)
	}
	if platforms.Name(host) == "Pinterest" && host != "pin.it" && host != "pinterest.com" && host != "www.pinterest.com" && host != "pinterest.ru" && host != "www.pinterest.ru" {
		if m := pinPath.FindStringSubmatch(u.Path); m != nil {
			return "https://www.pinterest.com/pin/" + m[1] + "/", nil
		}
		return "", ErrRecording
	}
	return source, nil
}

// ShortPlatform accepts only the canonical forms produced by NormalizeSourceURL.
func ShortPlatform(source string) string {
	switch {
	case strings.HasPrefix(source, RutubeShortPrefix):
		return "RUTUBE"
	case strings.HasPrefix(source, "https://vk.cc/"):
		return "VK"
	case strings.HasPrefix(source, "https://www.instagram.com/share/"):
		return "Instagram"
	}
	return ""
}

// ResolveShareTarget never requests a redirect destination. Decode at most
// one VK wrapper and validate the final individual post against its origin.
func ResolveShareTarget(source, location string) (string, error) {
	provider := ShortPlatform(source)
	location, _, _ = strings.Cut(location, "#")
	if provider == "VK" {
		u, err := url.Parse(location)
		if err != nil {
			return "", ErrRecording
		}
		if u.Scheme == "https" && u.User == nil && (u.Host == "vk.com" || u.Host == "vk.ru" || u.Host == "vkontakte.ru") && u.Path == "/away.php" {
			dst := u.Query()["to"]
			if len(dst) != 1 {
				return "", ErrRecording
			}
			location = dst[0]
		}
	}
	if provider == "Instagram" && strings.HasPrefix(location, "/") && !strings.HasPrefix(location, "//") {
		location = "https://www.instagram.com" + location
	}
	page, err := NormalizeSourceURL(location)
	if err != nil || ShortPlatform(page) != "" {
		return "", ErrRecording
	}
	u, err := url.Parse(page)
	if err != nil {
		return "", ErrRecording
	}
	switch provider {
	case "RUTUBE":
		if u.Host == "rutube.ru" {
			return page, nil
		}
	case "Instagram":
		if (u.Host == "instagram.com" || u.Host == "www.instagram.com") && instagramPost.MatchString(u.EscapedPath()) {
			return "https://www.instagram.com" + u.EscapedPath(), nil
		}
	case "VK":
		if u.Host == "live.vkvideo.ru" || (isVKHost(u.Hostname()) && vkMediaPath.MatchString(strings.TrimPrefix(u.Path, "/"))) {
			return page, nil
		}
	}
	return "", ErrRecording
}
