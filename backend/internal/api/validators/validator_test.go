package validators

import (
	"strings"
	"testing"
)

func TestParseAllowedURL(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{name: "youtube watch URL", input: "https://www.youtube.com/watch?v=example"},
		{name: "short YouTube URL", input: "https://youtu.be/example"},
		{name: "uppercase hostname", input: "https://WWW.YOUTUBE.COM/watch?v=example"},
		{name: "trailing DNS dot", input: "https://youtube.com./watch?v=example"},
		{name: "explicit HTTPS port", input: "https://youtube.com:443/watch?v=example"},
		{name: "HTTP rejected", input: "http://youtube.com/watch?v=example", wantErr: true},
		{name: "unlisted host rejected", input: "https://youtube.com.attacker.invalid/video", wantErr: true},
		{name: "credentials rejected", input: "https://user:pass@youtube.com/watch?v=example", wantErr: true},
		{name: "nonstandard port rejected", input: "https://youtube.com:8443/watch?v=example", wantErr: true},
		{name: "IP literal rejected", input: "https://127.0.0.1/video", wantErr: true},
		{name: "surrounding whitespace rejected", input: " https://youtube.com/watch?v=example", wantErr: true},
		{name: "missing host rejected", input: "https:///watch?v=example", wantErr: true},
		{name: "empty port rejected", input: "https://youtube.com:/watch?v=example", wantErr: true},
		{name: "oversized URL rejected", input: "https://youtube.com/" + strings.Repeat("a", maxSourceURLLength), wantErr: true},
		{name: "backslash rejected", input: "https://youtube.com\\@attacker.invalid", wantErr: true},
		{name: "newline rejected", input: "https://youtube.com/\nwatch", wantErr: true},
		{name: "numeric IPv4 rejected", input: "https://2130706433/watch", wantErr: true},
		{name: "lookalike host rejected", input: "https://youtube.com.attacker.invalid/watch", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseAllowedURL(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ParseAllowedURL() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
