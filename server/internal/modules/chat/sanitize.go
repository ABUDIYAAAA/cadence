package chat

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"devclubxnst.com/cadence/internal/media"
)

var (
	controlCharsRegex   = regexp.MustCompile(`[\x00-\x08\x0B\x0C\x0E-\x1F\x7F]`)
	excessNewlinesRegex = regexp.MustCompile(`\n{3,}`)
)

// SanitizeMessageBody strips ASCII control characters, normalizes line endings,
// collapses excessive blank lines, and enforces the 2000-rune limit.
// Raw sanitized plaintext is stored; clients must escape on render.
func SanitizeMessageBody(raw string, allowEmpty bool) (string, error) {
	cleaned := strings.ReplaceAll(raw, "\r\n", "\n")
	cleaned = strings.ReplaceAll(cleaned, "\r", "\n")
	cleaned = controlCharsRegex.ReplaceAllString(cleaned, "")
	cleaned = excessNewlinesRegex.ReplaceAllString(cleaned, "\n\n")
	cleaned = strings.TrimSpace(cleaned)

	n := utf8.RuneCountInString(cleaned)
	if n == 0 {
		if allowEmpty {
			return "", nil
		}
		return "", ErrInvalidMessageBody
	}
	if n > MaxMessageRunes {
		return "", ErrInvalidMessageBody
	}
	return cleaned, nil
}

// TruncateSnippet returns a short preview snippet safe for notifications and reply quotes.
func TruncateSnippet(s string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 120
	}
	flat := strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(flat) <= maxRunes {
		return flat
	}
	runes := []rune(flat)
	return string(runes[:maxRunes]) + "…"
}

// ValidateAttachment delegates to the shared media.ValidateAttachment allowlist and sanitizer,
// enforcing chat's 15 MB cap and mapping sentinel errors to chat domain errors.
func ValidateAttachment(fileName string, size int64) (safeName, contentType string, err error) {
	safeBase, ext, ct, valErr := media.ValidateAttachment(fileName, size, MaxAttachmentBytes)
	if valErr != nil {
		if errors.Is(valErr, media.ErrAttachmentTooLarge) {
			return "", "", ErrAttachmentTooLarge
		}
		return "", "", ErrInvalidAttachment
	}
	return safeBase + ext, ct, nil
}

// ValidateAttachmentContent validates filename, size, and magic-byte compatibility
// against the declared extension using media.IsSniffedContentCompatible.
func ValidateAttachmentContent(fileName string, data []byte) (safeName, contentType string, err error) {
	safeBase, ext, ct, valErr := media.ValidateAttachment(fileName, int64(len(data)), MaxAttachmentBytes)
	if valErr != nil {
		if errors.Is(valErr, media.ErrAttachmentTooLarge) {
			return "", "", ErrAttachmentTooLarge
		}
		return "", "", ErrInvalidAttachment
	}
	if !media.IsSniffedContentCompatible(ext, data) {
		return "", "", ErrInvalidAttachment
	}
	return safeBase + ext, ct, nil
}

// ValidateMentions deduplicates mentions and enforces per-message caps.
func ValidateMentions(userIDs, roleIDs []string, authorID string) (users, roles []string, err error) {
	seenU := make(map[string]struct{}, len(userIDs))
	users = make([]string, 0, len(userIDs))
	for _, raw := range userIDs {
		id := strings.TrimSpace(raw)
		if id == "" || id == authorID {
			continue
		}
		if _, dup := seenU[id]; dup {
			continue
		}
		seenU[id] = struct{}{}
		users = append(users, id)
	}
	if len(users) > MaxMentionedUsers {
		return nil, nil, ErrTooManyMentions
	}

	seenR := make(map[string]struct{}, len(roleIDs))
	roles = make([]string, 0, len(roleIDs))
	for _, raw := range roleIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seenR[id]; dup {
			continue
		}
		seenR[id] = struct{}{}
		roles = append(roles, id)
	}
	if len(roles) > MaxMentionedRoles {
		return nil, nil, ErrTooManyMentions
	}
	return users, roles, nil
}

// ValidateEmoji ensures reaction emoji strings are short, non-empty, and free of control chars.
func ValidateEmoji(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(trimmed)
	if n == 0 || n > 16 || controlCharsRegex.MatchString(trimmed) {
		return "", ErrInvalidEmoji
	}
	return trimmed, nil
}
