package utils

import (
	"errors"
	"net/url"
	"strings"
)

// ErrInvalidURLScheme is returned when a user-supplied URL uses a disallowed scheme.
var ErrInvalidURLScheme = errors.New("URL must use http, https, or a relative /api/v3/media/ path")

// ValidateSafeURL trims raw and enforces that it is either an absolute http/https URL
// with a non-empty host, or a safe relative media path starting with "/api/v3/media/".
// Empty strings return "", nil. Disallowed schemes (javascript:, data:, vbscript:, file:,
// protocol-relative //, etc.) return ErrInvalidURLScheme.
func ValidateSafeURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/api/v3/media/") {
		if strings.ContainsAny(trimmed, "\\\x00\r\n") {
			return "", ErrInvalidURLScheme
		}
		return trimmed, nil
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrInvalidURLScheme
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", ErrInvalidURLScheme
	}
	return trimmed, nil
}
