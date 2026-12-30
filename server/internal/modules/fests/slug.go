package fests

import (
	"errors"
	"regexp"
	"strings"
)

const (
	minSlugLen = 3
	maxSlugLen = 64
)

var (
	slugRegex = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

	reservedSlugs = map[string]struct{}{
		"mine":       {},
		"check-slug": {},
		"new":        {},
		"create":     {},
		"admin":      {},
		"api":        {},
	}

	ErrInvalidSlug  = errors.New("slug must be 3-64 lowercase letters, digits, or single hyphens")
	ErrReservedSlug = errors.New("slug is reserved")
	ErrSlugTaken    = errors.New("slug is already in use")
)

// NormalizeSlug trims and lowercases a candidate slug.
func NormalizeSlug(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// ValidateSlug checks format, length, and reserved-word constraints.
func ValidateSlug(slug string) error {
	slug = NormalizeSlug(slug)
	if len(slug) < minSlugLen || len(slug) > maxSlugLen || !slugRegex.MatchString(slug) {
		return ErrInvalidSlug
	}
	if _, reserved := reservedSlugs[slug]; reserved {
		return ErrReservedSlug
	}
	return nil
}

// Slugify converts a fest name into a clean lowercase hyphenated base slug.
func Slugify(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	prevHyphen := false
	for _, r := range lower {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevHyphen = false
		case !prevHyphen && b.Len() > 0:
			b.WriteByte('-')
			prevHyphen = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > maxSlugLen-10 {
		slug = strings.TrimRight(slug[:maxSlugLen-10], "-")
	}
	if len(slug) < minSlugLen {
		slug = "fest"
	}
	if _, reserved := reservedSlugs[slug]; reserved {
		slug = "fest-" + slug
	}
	return slug
}

// AppendUUIDChunk appends the first chunkLen hex characters of festUUID onto baseSlug.
func AppendUUIDChunk(baseSlug, festUUID string, chunkLen int) string {
	hex := strings.ReplaceAll(strings.ToLower(festUUID), "-", "")
	if chunkLen <= 0 {
		chunkLen = 4
	}
	if chunkLen > len(hex) {
		chunkLen = len(hex)
	}
	suffix := hex[:chunkLen]
	maxBase := maxSlugLen - len(suffix) - 1
	if len(baseSlug) > maxBase {
		baseSlug = strings.TrimRight(baseSlug[:maxBase], "-")
	}
	if baseSlug == "" {
		baseSlug = "fest"
	}
	return baseSlug + "-" + suffix
}
