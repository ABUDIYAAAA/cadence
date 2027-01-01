package utils

import "testing"

func TestSanitizeCSVCell(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"normal text", "normal text"},
		{"=SUM(A1:A2)", "'=SUM(A1:A2)"},
		{"+1+2", "'+1+2"},
		{"-5", "'-5"},
		{"@cmd|' /C calc'!A0", "'@cmd|' /C calc'!A0"},
		{"\tevil", "'\tevil"},
		{"\revil", "'\revil"},
	}
	for _, tc := range cases {
		if got := SanitizeCSVCell(tc.in); got != tc.want {
			t.Errorf("SanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSanitizeFilePart(t *testing.T) {
	if got := SanitizeFilePart(`Main Gate"; filename="evil.exe`); got != "main-gate-filenameevil.exe" && got != "main-gate-filenameevilexe" {
		t.Fatalf("unexpected sanitized filename: %q", got)
	}
	if got := SanitizeFilePart(`Main Gate"; evil.exe`); got != "main-gate-evilexe" {
		t.Fatalf("got %q, want main-gate-evilexe", got)
	}
	if got := SanitizeFilePart(`";;..`); got != "export" {
		t.Fatalf("got %q, want export", got)
	}
}
