package xstring

import (
	"fmt"
	"math/rand"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unsafe"
)

const (
	Letters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

var (
	ValidModelRegex *regexp.Regexp
	ValidCharsRegex *regexp.Regexp
	Delimiters1     *regexp.Regexp
	Delimiters2     *regexp.Regexp
)

func init() {
	ValidModelRegex = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./:-]*$`)
	ValidCharsRegex = regexp.MustCompile(`^[a-zA-Z0-9/\-_\.:]+$`)
	Delimiters1 = regexp.MustCompile(`[,;]+`)
	Delimiters2 = regexp.MustCompile(`[,;\s]+`)
}

func Match(pattern *regexp.Regexp, str string) bool {
	return pattern.MatchString(str)
}

func RandString(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = Letters[uint32(rand.Int63())%62]
	}
	return *(*string)(unsafe.Pointer(&b))
}

func SplitString(input string, delimiters ...*regexp.Regexp) []string {
	delimiter := Delimiters1
	if len(delimiters) > 0 && delimiters[0] != nil {
		delimiter = delimiters[0]
	}
	return delimiter.Split(strings.TrimSpace(input), -1)
}

func NormalizeEmail(str string) string {
	return strings.ToLower(strings.TrimSpace(str))
}

func IsValidPath(path string) bool {
	if !strings.HasPrefix(path, "/") {
		return false
	}

	u, err := url.Parse(path)
	if err != nil {
		return false
	}

	if u.Path != path {
		return false
	}

	if ValidCharsRegex == nil || !ValidCharsRegex.MatchString(path) {
		return false
	}

	if strings.Contains(path, "..") {
		return false
	}

	return true
}

func ParseHTTPURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("url cannot be empty")
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("unsupported url scheme: %s", u.Scheme)
	}

	if u.Host == "" {
		return nil, fmt.Errorf("url host cannot be empty")
	}

	return u, nil
}

func IsValidName(name string) bool {
	if len(name) < 2 || len(name) > 63 {
		return false
	}

	hasLetter := false
	for _, char := range name {
		if !unicode.IsLetter(char) && !unicode.IsDigit(char) && char != '_' && char != '-' {
			return false
		}
		if unicode.IsLetter(char) {
			hasLetter = true
		}
	}

	return hasLetter
}

func IsValidEmail(str string) bool {
	str = strings.TrimSpace(str)
	if str == "" || len(str) > 128 {
		return false
	}
	_, err := mail.ParseAddress(str)
	return err == nil
}

func IsValidEmails(str string) bool {
	str = strings.TrimSpace(str)
	if str == "" || len(str) > 256 {
		return false
	}

	emails := Delimiters2.Split(str, -1)
	validCount := 0

	for _, email := range emails {
		email = strings.TrimSpace(email)
		if email == "" {
			continue
		}

		_, err := mail.ParseAddress(email)
		if err != nil {
			return false
		}
		validCount++
	}

	return validCount > 0
}

func SplitEmails(str string) []string {
	str = strings.TrimSpace(str)
	if str == "" {
		return []string{}
	}

	emails := Delimiters2.Split(str, -1)
	var validEmails []string

	for _, email := range emails {
		email = strings.TrimSpace(email)
		if email == "" {
			continue
		}

		if IsValidEmail(email) {
			validEmails = append(validEmails, email)
		}
	}

	return validEmails
}

func EmailStrings(emailStrs ...string) []string {
	var result []string
	for _, str := range emailStrs {
		emails := SplitEmails(str)
		result = append(result, emails...)
	}
	return result
}

func IsValidKey(key, prefix string) bool {
	return strings.HasPrefix(key, prefix) && len(key) == 51
}

func IsURL(str string) bool {
	u, err := ParseHTTPURL(str)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && len(str) < 128
}

func IsNum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func Contains[T comparable](list []T, value T) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}
