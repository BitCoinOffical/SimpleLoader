package validators

import (
	"regexp"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"
)

const PasswordPattern = `\A[^\r\n]{12,128}\z`

var passwordPattern = regexp.MustCompile(PasswordPattern)

func IsValidPassword(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	return passwordPattern.MatchString(value)
}

func ValidatorPassword(fl validator.FieldLevel) bool {
	return IsValidPassword(fl.Field().String())
}
