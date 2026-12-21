package validators

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
)

var (
	vkMediaPath   = regexp.MustCompile(`^(clip|video)/?(-?[0-9]+_[0-9]+)(?:/|$)`)
	ErrVKClipLink = errors.New("VK clip link does not identify a clip")
)

func isVKHost(host string) bool {
	for _, suffix := range []string{"vk.com", "vk.ru", "vkvideo.ru"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

func IsVK(source string) bool {
	u, err := ParseAllowedURL(source)
	return err == nil && isVKHost(strings.TrimSuffix(strings.ToLower(u.Hostname()), "."))
}

// VK's feed links carry the selected clip in z. Only extract numeric IDs.
func normalizeVK(u *url.URL, host, source string) (string, error) {
	// The VK extractor understands bare domains but does not recognize www.
	u.Host = strings.TrimPrefix(host, "www.")
	q := u.Query()
	path := strings.TrimPrefix(u.Path, "/")
	match := vkMediaPath.FindStringSubmatch(strings.TrimPrefix(q.Get("z"), "/"))
	if match == nil {
		match = vkMediaPath.FindStringSubmatch(path)
	}
	if match != nil {
		result := url.URL{Scheme: "https", Host: u.Host, Path: "/" + match[1] + match[2]}
		// Some public shares need their original list parameter.
		if list := q.Get("list"); list != "" {
			result.RawQuery = url.Values{"list": {list}}.Encode()
		}
		return result.String(), nil
	}
	if strings.HasPrefix(path, "clip") {
		return "", ErrVKClipLink
	}
	// Preserve existing embed and wall links including their parameters.
	return u.String(), nil
}
