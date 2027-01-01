package utils

import (
	"errors"
	"testing"
)

func TestValidateSafeURL(t *testing.T) {
	allowed := []string{
		"",
		"   ",
		"https://example.com",
		"http://example.com/path?a=1#b",
		"HTTPS://EXAMPLE.COM/FOO",
		"/api/v3/media/fests/123/logo.webp",
	}
	for _, in := range allowed {
		if _, err := ValidateSafeURL(in); err != nil {
			t.Errorf("ValidateSafeURL(%q) unexpected error: %v", in, err)
		}
	}

	rejected := []string{
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"vbscript:msgbox(1)",
		"file:///etc/passwd",
		"//evil.com/xss.js",
		"/other/relative/path",
		"/api/v3/media/foo\\bar",
		"https:///no-host",
		"ftp://example.com/file",
	}
	for _, in := range rejected {
		if _, err := ValidateSafeURL(in); !errors.Is(err, ErrInvalidURLScheme) {
			t.Errorf("ValidateSafeURL(%q) expected ErrInvalidURLScheme, got %v", in, err)
		}
	}
}
