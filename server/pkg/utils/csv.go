package utils

import "strings"

// SanitizeCSVCell neutralizes spreadsheet formula injection (CWE-1236) by prefixing
// cells beginning with =, +, -, @, tab, or carriage return with a single quote.
func SanitizeCSVCell(cell string) string {
	if cell == "" {
		return cell
	}
	switch cell[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + cell
	default:
		return cell
	}
}

// SanitizeCSVRow returns a copy of row with every cell passed through SanitizeCSVCell.
func SanitizeCSVRow(row []string) []string {
	out := make([]string, len(row))
	for i, cell := range row {
		out[i] = SanitizeCSVCell(cell)
	}
	return out
}

// SanitizeFilePart restricts a dynamic Content-Disposition filename segment to [a-z0-9_-].
func SanitizeFilePart(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "export"
	}
	return out
}
