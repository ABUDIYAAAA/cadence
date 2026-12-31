package media

import (
	"errors"
	"net/http"
	"path"
	"regexp"
	"strings"
)

var (
	ErrAttachmentTooLarge = errors.New("attachment exceeds maximum allowed size")
	ErrInvalidAttachment  = errors.New("unsupported attachment file type")
)

var unsafeFilenameChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// allowedAttachmentTypes is the single authoritative extension-to-MIME allowlist
// shared across event file uploads and chat message attachments.
var allowedAttachmentTypes = map[string]string{
	".pdf":  "application/pdf",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".csv":  "text/csv",
	".txt":  "text/plain",
	".md":   "text/markdown",
}

// ValidateAttachment checks size bounds, extension allowlist, and returns a sanitized
// base filename (without extension), lowercase extension, and canonical MIME type.
func ValidateAttachment(fileName string, size, maxBytes int64) (safeBase, ext, contentType string, err error) {
	if size <= 0 {
		return "", "", "", ErrInvalidAttachment
	}
	if maxBytes > 0 && size > maxBytes {
		return "", "", "", ErrAttachmentTooLarge
	}
	base := path.Base(strings.TrimSpace(fileName))
	ext = strings.ToLower(path.Ext(base))
	ct, ok := allowedAttachmentTypes[ext]
	if !ok {
		return "", "", "", ErrInvalidAttachment
	}
	safeBase = SanitizeFilename(strings.TrimSuffix(base, path.Ext(base)))
	return safeBase, ext, ct, nil
}

// SanitizeFilename strips unsafe characters from a filename stem and bounds its length.
func SanitizeFilename(base string) string {
	cleaned := unsafeFilenameChars.ReplaceAllString(strings.TrimSpace(base), "-")
	cleaned = strings.Trim(cleaned, "-._")
	if cleaned == "" {
		return "file"
	}
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}

// IsSniffedContentCompatible performs basic magic-byte compatibility checks between
// an allowlisted extension and the uploaded bytes.
func IsSniffedContentCompatible(ext string, raw []byte) bool {
	detected := http.DetectContentType(raw)
	switch ext {
	case ".pdf":
		return strings.HasPrefix(detected, "application/pdf")
	case ".png":
		return strings.HasPrefix(detected, "image/png")
	case ".jpg", ".jpeg":
		return strings.HasPrefix(detected, "image/jpeg")
	case ".webp":
		return strings.HasPrefix(detected, "image/webp")
	case ".gif":
		return strings.HasPrefix(detected, "image/gif")
	case ".docx", ".xlsx", ".pptx":
		return strings.HasPrefix(detected, "application/zip") || strings.HasPrefix(detected, "application/octet-stream")
	case ".doc", ".xls", ".ppt":
		return strings.HasPrefix(detected, "application/octet-stream") || strings.HasPrefix(detected, "application/msword") || strings.HasPrefix(detected, "application/zip")
	case ".csv", ".txt", ".md":
		return strings.HasPrefix(detected, "text/") || strings.HasPrefix(detected, "application/octet-stream")
	default:
		return false
	}
}
