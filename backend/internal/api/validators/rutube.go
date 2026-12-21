package validators

import (
	"errors"
	"net/url"
	"regexp"
)

const RutubeShortPrefix = "https://r2be.ru/"

var (
	rutubeNumeric   = regexp.MustCompile(`^/(video|play)/embed/([0-9]{1,20})/?$`)
	rutubeShortPath = regexp.MustCompile(`^/([A-Za-z0-9_-]{3,64})/?$`)
	rutubePath      = regexp.MustCompile(`^/(?:video|shorts|(?:play/)?embed)/([a-z0-9]{32})/?$`)
	ErrRutubeLink   = errors.New("expected a public RUTUBE recording")
)

func normalizeRutubeShort(u *url.URL) (string, error) {
	match := rutubeShortPath.FindStringSubmatch(u.EscapedPath())
	if match == nil {
		return "", ErrRutubeLink
	}
	return RutubeShortPrefix + match[1], nil
}

// Shorts and embeds share the public video ID. Only pass the canonical page
// to the extractor, without playlist, time, or tracking parameters.
func normalizeRutube(u *url.URL) (string, error) {
	if m := rutubeNumeric.FindStringSubmatch(u.EscapedPath()); m != nil {
		return "https://rutube.ru/" + m[1] + "/embed/" + m[2], nil
	}
	match := rutubePath.FindStringSubmatch(u.EscapedPath())
	if match == nil {
		return "", ErrRutubeLink
	}
	return "https://rutube.ru/video/" + match[1] + "/", nil
}
