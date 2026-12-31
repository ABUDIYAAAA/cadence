package media

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateAttachment(t *testing.T) {
	base, ext, ct, err := ValidateAttachment("my report (final).PDF", 1024, 15<<20)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ext != ".pdf" || ct != "application/pdf" {
		t.Fatalf("got ext=%q ct=%q, want .pdf / application/pdf", ext, ct)
	}
	if strings.ContainsAny(base, " ()") {
		t.Fatalf("expected sanitized filename stem, got %q", base)
	}

	if _, _, _, err := ValidateAttachment("evil.exe", 1024, 15<<20); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for .exe, got %v", err)
	}
	if _, _, _, err := ValidateAttachment("big.png", 16<<20, 15<<20); !errors.Is(err, ErrAttachmentTooLarge) {
		t.Fatalf("expected ErrAttachmentTooLarge, got %v", err)
	}
	if _, _, _, err := ValidateAttachment("empty.png", 0, 15<<20); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for 0 bytes, got %v", err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	if got := SanitizeFilename("  hello@world!!  "); got != "hello-world" {
		t.Fatalf("got %q, want %q", got, "hello-world")
	}
	if got := SanitizeFilename("..."); got != "file" {
		t.Fatalf("got %q, want %q", got, "file")
	}
	if got := SanitizeFilename(strings.Repeat("a", 100)); len(got) != 64 {
		t.Fatalf("got len %d, want 64", len(got))
	}
}
