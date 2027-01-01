package judging

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseCSVScoreRows_FullAndSingleCriterion(t *testing.T) {
	csvData := []byte("team_name,pitch,tech,judge_email\nAlpha,4.5,8,j1@example.com\nBeta,3,bad,\n")
	rows, errs, err := ParseCSVScoreRows(csvData, CSVScoreImportOptions{
		EntryColumn: "team_name",
		JudgeColumn: "judge_email",
		ColumnToCriterion: map[string]string{
			"pitch": "c1",
			"tech":  "c2",
		},
	})
	if err != nil {
		t.Fatalf("ParseCSVScoreRows failed: %v", err)
	}
	if len(rows) != 1 || rows[0].EntryKey != "Alpha" || rows[0].JudgeKey != "j1@example.com" {
		t.Fatalf("unexpected parsed rows: %+v", rows)
	}
	if *rows[0].Values["c1"] != 4.5 || *rows[0].Values["c2"] != 8 {
		t.Fatalf("unexpected values: %+v", rows[0].Values)
	}
	if len(errs) != 1 {
		t.Fatalf("expected 1 parse error for Beta, got %+v", errs)
	}
}

func TestMergeAndComputeCSVScore_SingleCriterionMerge(t *testing.T) {
	rubric := &Rubric{
		ScoringMode:    ScoringModeWeighted,
		TargetMaxScore: 100,
		Criteria: []RubricCriterion{
			{ID: "c1", Name: "Pitch", MinScore: 0, MaxScore: 5, Weight: 20, AllowEmpty: false},
			{ID: "c2", Name: "Tech", MinScore: 0, MaxScore: 10, Weight: 80, AllowEmpty: false},
		},
	}

	// Upload only c1 first -> should save as draft (c2 still missing).
	status, _, comp, err := MergeAndComputeCSVScore(rubric, nil, map[string]*float64{
		"c1": floatPtr(4),
	})
	if err != nil {
		t.Fatalf("unexpected err on partial upload: %v", err)
	}
	if status != ScorecardStatusDraft || len(comp) != 1 || comp[0].EffectiveValue != 4 {
		t.Fatalf("expected draft with c1=4, got status=%s comp=%+v", status, comp)
	}

	// Now upload only c2, merging with existing c1=4 -> all required filled -> submitted with total 76!
	existing := map[string]*float64{"c1": floatPtr(4)}
	status2, total2, comp2, err := MergeAndComputeCSVScore(rubric, existing, map[string]*float64{
		"c2": floatPtr(7.5),
	})
	if err != nil {
		t.Fatalf("unexpected err on second merge: %v", err)
	}
	if status2 != ScorecardStatusSubmitted || total2 != 76 || len(comp2) != 2 {
		t.Fatalf("expected submitted total=76, got status=%s total=%v comp=%+v", status2, total2, comp2)
	}
}

func TestShouldAutoLockPanelEntry(t *testing.T) {
	if ShouldAutoLockPanelEntry(0, 0) {
		t.Fatalf("0 assigned judges must not auto-lock")
	}
	if ShouldAutoLockPanelEntry(3, 2) {
		t.Fatalf("2 of 3 judges must not auto-lock")
	}
	if !ShouldAutoLockPanelEntry(3, 3) {
		t.Fatalf("3 of 3 judges must auto-lock")
	}
}

func TestExportFormatters(t *testing.T) {
	lbCSV := string(FormatLeaderboardCSV(&LeaderboardResponse{
		Entries: []LeaderboardEntry{
			{
				Rank:            1,
				TeamName:        "Alpha",
				PanelName:       "Panel A",
				AvgScore:        88.5,
				AggregatedScore: 177,
				Percentile:      100,
				JudgeCount:      2,
				CriterionAvgs:   map[string]float64{"Pitch": 4.5},
			},
		},
	}))
	if !strings.Contains(lbCSV, "avg_Pitch") || !strings.Contains(lbCSV, "Alpha") {
		t.Fatalf("unexpected leaderboard CSV:\n%s", lbCSV)
	}

	judgeCSV := string(FormatJudgeAnalyticsCSV([]JudgeAnalyticsRow{
		{
			JudgeName:         "Dr. Ada",
			JudgeEmail:        "ada@example.com",
			TeamsScored:       5,
			AvgScoringSeconds: 420.5,
			OverallAvgScore:   82,
			ByCriterion:       []JudgeCriterionAvg{{CriterionName: "Tech", AvgScore: 8.2}},
		},
	}))
	if !strings.Contains(judgeCSV, "avg_Tech") || !strings.Contains(judgeCSV, "Dr. Ada") {
		t.Fatalf("unexpected judge analytics CSV:\n%s", judgeCSV)
	}

	rawCSV := string(FormatRawScorecardsCSV([]rawExportScorecard{
		{
			PanelName:       "Panel A",
			EntryName:       "Alpha",
			JudgeName:       "Dr. Ada",
			JudgeEmail:      "ada@example.com",
			Source:          ScorecardSourceCSVUpload,
			Status:          ScorecardStatusSubmitted,
			TotalScore:      76,
			DurationSeconds: 300,
			Criteria:        map[string]float64{"Pitch": 4},
		},
	}))
	if !strings.Contains(rawCSV, "csv_upload") || !strings.Contains(rawCSV, "Pitch") {
		t.Fatalf("unexpected raw scorecards CSV:\n%s", rawCSV)
	}
}

func TestPhase3HandlersRequireAuth(t *testing.T) {
	h := NewHandler(nil)
	checks := []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"ListJudgingAuditLogs", h.HandleListJudgingAuditLogs},
		{"SetPanelEntryLock", h.HandleSetPanelEntryLock},
		{"SetRoundLock", h.HandleSetRoundLock},
		{"SetTrackLock", h.HandleSetTrackLock},
		{"SetEventLock", h.HandleSetEventLock},
		{"SetFestLock", h.HandleSetFestLock},
		{"ImportScoresCSV", h.HandleImportScoresCSV},
		{"ExportRoundAnalyticsCSV", h.HandleExportRoundAnalyticsCSV},
		{"ExportJudgeAnalyticsCSV", h.HandleExportJudgeAnalyticsCSV},
		{"ExportRawScorecardsCSV", h.HandleExportRawScorecardsCSV},
		{"ExportTrackLeaderboardCSV", h.HandleExportTrackLeaderboardCSV},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
		})
	}
}
