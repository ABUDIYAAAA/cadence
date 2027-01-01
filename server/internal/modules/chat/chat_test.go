package chat

import (
	"errors"
	"strings"
	"testing"
)

func TestSanitizeMessageBody(t *testing.T) {
	got, err := SanitizeMessageBody("  Hello\r\n\r\n\r\n\r\nWorld\x00\x07!  ", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "Hello\n\nWorld!"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	if _, err := SanitizeMessageBody("   \x00  ", false); !errors.Is(err, ErrInvalidMessageBody) {
		t.Fatalf("expected ErrInvalidMessageBody for empty body, got %v", err)
	}

	empty, err := SanitizeMessageBody("   ", true)
	if err != nil || empty != "" {
		t.Fatalf("expected empty allowed with attachments, got %q err=%v", empty, err)
	}

	tooLong := strings.Repeat("a", MaxMessageRunes+1)
	if _, err := SanitizeMessageBody(tooLong, false); !errors.Is(err, ErrInvalidMessageBody) {
		t.Fatalf("expected ErrInvalidMessageBody for >2000 runes, got %v", err)
	}

	exact := strings.Repeat("é", MaxMessageRunes)
	if out, err := SanitizeMessageBody(exact, false); err != nil || len([]rune(out)) != MaxMessageRunes {
		t.Fatalf("expected 2000 multibyte runes to succeed, got len=%d err=%v", len([]rune(out)), err)
	}
}

func TestValidateMentions(t *testing.T) {
	users, roles, err := ValidateMentions(
		[]string{"u1", "u2", "u1", "author", "  ", "u3"},
		[]string{"r1", "r1", "r2"},
		"author",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(users) != 3 || users[0] != "u1" || users[1] != "u2" || users[2] != "u3" {
		t.Fatalf("unexpected users: %v", users)
	}
	if len(roles) != 2 || roles[0] != "r1" || roles[1] != "r2" {
		t.Fatalf("unexpected roles: %v", roles)
	}

	manyUsers := make([]string, MaxMentionedUsers+1)
	for i := range manyUsers {
		manyUsers[i] = "u" + string(rune('a'+i))
	}
	if _, _, err := ValidateMentions(manyUsers, nil, "author"); !errors.Is(err, ErrTooManyMentions) {
		t.Fatalf("expected ErrTooManyMentions for users, got %v", err)
	}

	manyRoles := []string{"r1", "r2", "r3", "r4", "r5", "r6"}
	if _, _, err := ValidateMentions(nil, manyRoles, "author"); !errors.Is(err, ErrTooManyMentions) {
		t.Fatalf("expected ErrTooManyMentions for roles, got %v", err)
	}
}

func TestValidateAttachment(t *testing.T) {
	name, ct, err := ValidateAttachment("my report (final).PDF", 1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ct != "application/pdf" {
		t.Fatalf("got content type %q, want application/pdf", ct)
	}
	if strings.ContainsAny(name, " ()") {
		t.Fatalf("expected sanitized filename, got %q", name)
	}

	if _, _, err := ValidateAttachment("malware.exe", 1024); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for .exe, got %v", err)
	}
	if _, _, err := ValidateAttachment("big.png", MaxAttachmentBytes+1); !errors.Is(err, ErrAttachmentTooLarge) {
		t.Fatalf("expected ErrAttachmentTooLarge, got %v", err)
	}
	if _, _, err := ValidateAttachment("empty.png", 0); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for 0 bytes, got %v", err)
	}

	// Spoofed extension: HTML bytes claiming to be PNG/PDF must be rejected.
	if _, _, err := ValidateAttachmentContent("fake.png", []byte("<html><script>alert(1)</script></html>")); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for spoofed PNG, got %v", err)
	}
	if _, _, err := ValidateAttachmentContent("fake.pdf", []byte("<html>not a pdf</html>")); !errors.Is(err, ErrInvalidAttachment) {
		t.Fatalf("expected ErrInvalidAttachment for spoofed PDF, got %v", err)
	}
	// Valid PNG header passes.
	if _, ct, err := ValidateAttachmentContent("ok.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0}); err != nil || ct != "image/png" {
		t.Fatalf("expected valid PNG to pass, got ct=%q err=%v", ct, err)
	}
}

func TestValidateEmoji(t *testing.T) {
	got, err := ValidateEmoji(" 👍 ")
	if err != nil || got != "👍" {
		t.Fatalf("expected trimmed emoji, got %q err=%v", got, err)
	}
	if _, err := ValidateEmoji(""); !errors.Is(err, ErrInvalidEmoji) {
		t.Fatalf("expected ErrInvalidEmoji for empty emoji, got %v", err)
	}
	if _, err := ValidateEmoji(strings.Repeat("a", 17)); !errors.Is(err, ErrInvalidEmoji) {
		t.Fatalf("expected ErrInvalidEmoji for overly long emoji, got %v", err)
	}
}
