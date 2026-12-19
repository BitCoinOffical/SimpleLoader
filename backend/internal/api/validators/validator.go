package validators

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"github.com/go-playground/validator/v10"
)

const maxSourceURLLength = 2048

var allowedHosts = map[string]struct{}{
	"youtube.com":       {},
	"www.youtube.com":   {},
	"m.youtube.com":     {},
	"music.youtube.com": {},
	"youtu.be":          {},
	"tiktok.com":        {},
	"www.tiktok.com":    {},
	"m.tiktok.com":      {},
	"vm.tiktok.com":     {},
	"vt.tiktok.com":     {},
	"twitch.tv":         {},
	"www.twitch.tv":     {},
	"m.twitch.tv":       {},
	"clips.twitch.tv":   {},
	"instagram.com":     {},
	"www.instagram.com": {},
	"instagr.am":        {},
	"vk.com":            {},
	"www.vk.com":        {},
	"m.vk.com":          {},
	"vkvideo.ru":        {},
	"pinterest.com":     {},
	"www.pinterest.com": {},
	"pinterest.ru":      {},
	"www.pinterest.ru":  {},
	"pin.it":            {},
}

func ParseAllowedURL(value string) (*url.URL, error) {
	if value == "" || len(value) > maxSourceURLLength || value != strings.TrimSpace(value) || strings.ContainsAny(value, "\r\n\t\\") {
		return nil, errors.New("invalid URL")
	}

	parsed, err := url.ParseRequestURI(value)
	if err != nil {
		return nil, errors.New("invalid URL")
	}

	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.User != nil || parsed.Host == "" {
		return nil, errors.New("invalid URL authority or scheme")
	}

	if strings.HasSuffix(parsed.Host, ":") {
		return nil, errors.New("invalid URL port")
	}

	port := parsed.Port()
	if port != "" && port != "443" {
		return nil, errors.New("only port 443 is allowed")
	}

	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return nil, errors.New("URL hostname is empty")
	}

	if _, err := netip.ParseAddr(host); err == nil {
		return nil, errors.New("IP address URLs are not allowed")
	}

	if _, ok := allowedHosts[host]; !ok {
		return nil, errors.New("URL hostname is not allowed")
	}

	return parsed, nil
}

func ValidatorURL(fl validator.FieldLevel) bool {
	_, err := ParseAllowedURL(fl.Field().String())
	return err == nil
}
