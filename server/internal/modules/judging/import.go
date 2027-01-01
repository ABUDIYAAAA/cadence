package judging

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
)

type parsedEntryRow struct {
	RowNumber int
	EntryKey  string
	TrackName string
}

// ParseSingleTrackInput parses either a plain-text newline list (one team name or email per line)
// or a CSV file (optionally selecting a named column, or auto-detecting team_name/team/email).
func ParseSingleTrackInput(raw []byte, columnName string) ([]parsedEntryRow, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, ErrInvalidImportData
	}

	// Detect CSV vs plain TXT: if there are commas or quotes on the first non-empty line, parse as CSV.
	firstLine := string(bytes.SplitN(trimmed, []byte("\n"), 2)[0])
	if strings.Contains(firstLine, ",") || strings.Contains(firstLine, `"`) || strings.TrimSpace(columnName) != "" {
		return parseSingleColumnCSV(trimmed, columnName)
	}

	lines := strings.Split(strings.ReplaceAll(string(trimmed), "\r\n", "\n"), "\n")
	out := make([]parsedEntryRow, 0, len(lines))
	for i, line := range lines {
		val := strings.TrimSpace(line)
		if val == "" || strings.HasPrefix(val, "#") {
			continue
		}
		// Skip common header line in plain single-column files.
		if i == 0 && isKnownEntryHeader(val) {
			continue
		}
		out = append(out, parsedEntryRow{RowNumber: i + 1, EntryKey: val})
	}
	if len(out) == 0 {
		return nil, ErrInvalidImportData
	}
	return out, nil
}

func parseSingleColumnCSV(raw []byte, columnName string) ([]parsedEntryRow, error) {
	reader := csv.NewReader(bytes.NewReader(raw))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	records, err := reader.ReadAll()
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("%w: %v", ErrInvalidImportData, err)
	}
	if len(records) == 0 {
		return nil, ErrInvalidImportData
	}

	colIdx := 0
	startRow := 0
	wantCol := strings.ToLower(strings.TrimSpace(columnName))

	if wantCol != "" {
		found := -1
		for idx, h := range records[0] {
			if strings.EqualFold(strings.TrimSpace(h), wantCol) {
				found = idx
				break
			}
		}
		if found == -1 {
			return nil, fmt.Errorf("%w: column %q not found", ErrInvalidImportData, columnName)
		}
		colIdx = found
		startRow = 1
	} else {
		for idx, h := range records[0] {
			if isKnownEntryHeader(h) {
				colIdx = idx
				startRow = 1
				break
			}
		}
	}

	out := make([]parsedEntryRow, 0, len(records)-startRow)
	for i := startRow; i < len(records); i++ {
		rec := records[i]
		if colIdx >= len(rec) {
			continue
		}
		val := strings.TrimSpace(rec[colIdx])
		if val == "" {
			continue
		}
		out = append(out, parsedEntryRow{RowNumber: i + 1, EntryKey: val})
	}
	if len(out) == 0 {
		return nil, ErrInvalidImportData
	}
	return out, nil
}

// ParseMultiTrackCSV parses a 2-column (or multi-column) CSV mapping entries to track names.
func ParseMultiTrackCSV(raw []byte, entryColumn, trackColumn string) ([]parsedEntryRow, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, ErrInvalidImportData
	}

	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	records, err := reader.ReadAll()
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("%w: %v", ErrInvalidImportData, err)
	}
	if len(records) == 0 {
		return nil, ErrInvalidImportData
	}

	entryIdx := 0
	trackIdx := 1
	startRow := 0

	wantEntry := strings.ToLower(strings.TrimSpace(entryColumn))
	wantTrack := strings.ToLower(strings.TrimSpace(trackColumn))

	if wantEntry != "" || wantTrack != "" {
		entryIdx, trackIdx = -1, -1
		for idx, h := range records[0] {
			norm := strings.ToLower(strings.TrimSpace(h))
			if wantEntry != "" && norm == wantEntry {
				entryIdx = idx
			} else if wantEntry == "" && entryIdx == -1 && isKnownEntryHeader(norm) {
				entryIdx = idx
			}
			if wantTrack != "" && norm == wantTrack {
				trackIdx = idx
			} else if wantTrack == "" && trackIdx == -1 && isKnownTrackHeader(norm) {
				trackIdx = idx
			}
		}
		if entryIdx == -1 || trackIdx == -1 {
			return nil, fmt.Errorf("%w: required entry and track columns not found", ErrInvalidImportData)
		}
		startRow = 1
	} else {
		// Auto-detect header row if present.
		detectedEntry, detectedTrack := -1, -1
		for idx, h := range records[0] {
			if detectedEntry == -1 && isKnownEntryHeader(h) {
				detectedEntry = idx
			}
			if detectedTrack == -1 && isKnownTrackHeader(h) {
				detectedTrack = idx
			}
		}
		if detectedEntry != -1 && detectedTrack != -1 {
			entryIdx = detectedEntry
			trackIdx = detectedTrack
			startRow = 1
		}
	}

	out := make([]parsedEntryRow, 0, len(records)-startRow)
	for i := startRow; i < len(records); i++ {
		rec := records[i]
		if entryIdx >= len(rec) || trackIdx >= len(rec) {
			continue
		}
		ek := strings.TrimSpace(rec[entryIdx])
		tk := strings.TrimSpace(rec[trackIdx])
		if ek == "" && tk == "" {
			continue
		}
		out = append(out, parsedEntryRow{
			RowNumber: i + 1,
			EntryKey:  ek,
			TrackName: tk,
		})
	}
	if len(out) == 0 {
		return nil, ErrInvalidImportData
	}
	return out, nil
}

func isKnownEntryHeader(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "team", "team_name", "team name", "email", "user_email", "leader_email", "participant", "name":
		return true
	default:
		return false
	}
}

func isKnownTrackHeader(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "track", "track_name", "track name", "category", "domain":
		return true
	default:
		return false
	}
}

// extractAnswerString pulls a human-readable string value for a given CanvasFlow fieldId.
func extractAnswerString(answers []formAnswer, fieldID string) string {
	if fieldID == "" {
		return ""
	}
	for _, a := range answers {
		if a.FieldID != fieldID || a.Value == nil {
			continue
		}
		switch v := a.Value.(type) {
		case string:
			return strings.TrimSpace(v)
		case []any:
			if len(v) > 0 {
				if s, ok := v[0].(string); ok {
					return strings.TrimSpace(s)
				}
			}
		default:
			return strings.TrimSpace(fmt.Sprintf("%v", v))
		}
	}
	return ""
}
