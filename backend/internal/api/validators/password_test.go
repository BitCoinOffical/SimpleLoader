package validators

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"
)

func TestIsValidPassword(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "minimum length", value: "abcdefghijkl", want: true},
		{name: "below minimum", value: "abcdefghijk", want: false},
		{name: "maximum length", value: strings.Repeat("a", 128), want: true},
		{name: "above maximum", value: strings.Repeat("a", 129), want: false},
		{name: "unicode code points", value: strings.Repeat("я", 12), want: true},
		{name: "emoji code points", value: strings.Repeat("🔐", 12), want: true},
		{name: "spaces are allowed", value: "hello world!", want: true},
		{name: "carriage return rejected", value: "abcdefghijkl\r", want: false},
		{name: "line feed rejected", value: "abcdefghijkl\n", want: false},
		{name: "embedded newline rejected", value: "abcdef\nghijkl", want: false},
		{name: "empty rejected", value: "", want: false},
		{name: "invalid UTF-8 rejected", value: string([]byte{0xff, 0xfe, 0xfd, 0xfc, 0xfb, 0xfa, 0xf9, 0xf8, 0xf7, 0xf6, 0xf5, 0xf4}), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsValidPassword(tt.value); got != tt.want {
				t.Fatalf("IsValidPassword() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPasswordPatternCountsUnicodeCodePoints(t *testing.T) {
	value := strings.Repeat("🔐", 12)
	if !utf8.ValidString(value) || !passwordPattern.MatchString(value) {
		t.Fatal("password pattern should count Unicode code points")
	}
}

func TestValidatorPassword(t *testing.T) {
	validation := validator.New()
	validation.SetTagName("binding")
	if err := validation.RegisterValidation("password", ValidatorPassword); err != nil {
		t.Fatal(err)
	}

	type payload struct {
		Password string `binding:"required,password"`
	}

	if err := validation.Struct(payload{Password: "abcdefghijkl"}); err != nil {
		t.Fatalf("valid password rejected: %v", err)
	}
	if err := validation.Struct(payload{Password: "short"}); err == nil {
		t.Fatal("short password unexpectedly accepted")
	}
}
