package judging

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func floatPtr(v float64) *float64 { return &v }

func TestComputeScorecardTotal_WeightedAndSimple(t *testing.T) {
	// Weighted out of 100: c1 is 0..5 (weight 20), c2 is 0..10 (weight 80).
	// Scoring 4/5 on c1 -> 16 pts; 7.5/10 on c2 -> 60 pts => total 76.0.
	rubric := &Rubric{
		ScoringMode:    ScoringModeWeighted,
		TargetMaxScore: 100,
		Criteria: []RubricCriterion{
			{ID: "c1", Name: "Pitch", MinScore: 0, MaxScore: 5, Weight: 20},
			{ID: "c2", Name: "Tech", MinScore: 0, MaxScore: 10, Weight: 80},
		},
	}

	total, computed, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{
		{CriterionID: "c1", Value: floatPtr(4)},
		{CriterionID: "c2", Value: floatPtr(7.5)},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if total != 76 {
		t.Fatalf("expected weighted total 76, got %v", total)
	}
	if len(computed) != 2 || computed[0].EffectiveValue != 4 || computed[1].EffectiveValue != 7.5 {
		t.Fatalf("unexpected computed criteria: %+v", computed)
	}

	// Same rubric out of 200 should yield 152.
	rubric.TargetMaxScore = 200
	total200, _, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{
		{CriterionID: "c1", Value: floatPtr(4)},
		{CriterionID: "c2", Value: floatPtr(7.5)},
	})
	if err != nil || total200 != 152 {
		t.Fatalf("expected weighted total 152 out of 200, got %v (err=%v)", total200, err)
	}

	// Simple mode sums raw values: 4 + 7.5 = 11.5.
	rubric.ScoringMode = ScoringModeSimple
	totalSimple, _, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{
		{CriterionID: "c1", Value: floatPtr(4)},
		{CriterionID: "c2", Value: floatPtr(7.5)},
	})
	if err != nil || totalSimple != 11.5 {
		t.Fatalf("expected simple total 11.5, got %v (err=%v)", totalSimple, err)
	}
}

func TestComputeScorecardTotal_EmptyDefaultsAndNegativeMarking(t *testing.T) {
	// Rejects missing required criterion when allow_empty is false.
	rubric := &Rubric{
		ScoringMode:     ScoringModeSimple,
		NegativeMarking: false,
		Criteria: []RubricCriterion{
			{ID: "c1", MinScore: 0, MaxScore: 10, AllowEmpty: false, DefaultValue: 2},
		},
	}
	if _, _, err := ComputeScorecardTotal(rubric, nil); !errors.Is(err, ErrMissingRequiredScore) {
		t.Fatalf("expected ErrMissingRequiredScore, got %v", err)
	}

	// Allows empty and uses default_value when allow_empty = true.
	rubric.Criteria[0].AllowEmpty = true
	tot, comp, err := ComputeScorecardTotal(rubric, nil)
	if err != nil || tot != 2 || !comp[0].WasEmpty || comp[0].EffectiveValue != 2 {
		t.Fatalf("expected default value 2 for empty criterion, got tot=%v comp=%+v err=%v", tot, comp, err)
	}

	// Rejects negative score when negative_marking = false.
	if _, _, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{{CriterionID: "c1", Value: floatPtr(-2)}}); !errors.Is(err, ErrInvalidScoreValue) {
		t.Fatalf("expected ErrInvalidScoreValue when negative_marking=false, got %v", err)
	}

	// Accepts negative score within [min_score, max_score] when negative_marking = true.
	rubric.NegativeMarking = true
	rubric.Criteria[0].MinScore = -5
	negTot, _, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{{CriterionID: "c1", Value: floatPtr(-2.5)}})
	if err != nil || negTot != -2.5 {
		t.Fatalf("expected -2.5 with negative marking enabled, got %v (err=%v)", negTot, err)
	}
}

func TestComputeDynamicETAs_AndOnCallWindow(t *testing.T) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	entries := []LineupEntry{
		{PanelEntryID: "e1", QueueStatus: QueueStatusCompleted},
		{PanelEntryID: "e2", QueueStatus: QueueStatusInProgress},
		{PanelEntryID: "e3", QueueStatus: QueueStatusWaiting},
		{PanelEntryID: "e4", QueueStatus: QueueStatusWaiting},
		{PanelEntryID: "e5", QueueStatus: QueueStatusWaiting},
	}

	finish, remaining := ComputeDynamicETAs(now, nil, 10, 2, entries)
	if remaining != 4 {
		t.Fatalf("expected 4 remaining entries, got %d", remaining)
	}
	if entries[0].ETA != nil || entries[0].IsOnCall {
		t.Fatalf("completed entry should have nil ETA and IsOnCall=false")
	}
	if entries[1].ETA == nil || !entries[1].ETA.Equal(now) {
		t.Fatalf("in_progress entry should anchor at now, got %v", entries[1].ETA)
	}
	// Next 2 waiting entries (e3, e4) should be on-call; e5 should not.
	if !entries[2].IsOnCall || !entries[3].IsOnCall || entries[4].IsOnCall {
		t.Fatalf("unexpected on_call flags: e3=%v e4=%v e5=%v", entries[2].IsOnCall, entries[3].IsOnCall, entries[4].IsOnCall)
	}
	if !entries[2].ETA.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("expected e3 ETA +10m, got %v", entries[2].ETA)
	}
	if finish == nil || !finish.Equal(now.Add(40*time.Minute)) {
		t.Fatalf("expected panel finish +40m, got %v", finish)
	}
}

func TestComputeLeaderboard_MetricsTieBreakersAndPercentiles(t *testing.T) {
	entries := []LeaderboardEntry{
		{TeamName: "Alpha", AvgScore: 80, AggregatedScore: 160},
		{TeamName: "Beta", AvgScore: 90, AggregatedScore: 180},
		{TeamName: "Gamma", AvgScore: 80, AggregatedScore: 240},
		{TeamName: "Delta", AvgScore: 60, AggregatedScore: 120},
	}

	// Avg + Competition rank: Beta(1), Alpha(2), Gamma(2), Delta(4)
	comp := ComputeLeaderboard(entries, RankingMetricAvg, TieBreakerCompetition)
	if comp[0].TeamName != "Beta" || comp[0].Rank != 1 || comp[0].Percentile != 100 {
		t.Fatalf("unexpected rank 1: %+v", comp[0])
	}
	if comp[1].Rank != 2 || comp[2].Rank != 2 || comp[3].Rank != 4 {
		t.Fatalf("expected competition ranks 1,2,2,4 got %d,%d,%d,%d", comp[0].Rank, comp[1].Rank, comp[2].Rank, comp[3].Rank)
	}

	// Dense rank: 1, 2, 2, 3
	dense := ComputeLeaderboard(entries, RankingMetricAvg, TieBreakerDense)
	if dense[3].Rank != 3 {
		t.Fatalf("expected dense rank 3 for last entry, got %d", dense[3].Rank)
	}

	// Row-number rank: 1, 2, 3, 4
	rowNum := ComputeLeaderboard(entries, RankingMetricAvg, TieBreakerRowNumber)
	if rowNum[2].Rank != 3 || rowNum[3].Rank != 4 {
		t.Fatalf("expected row_number ranks 1,2,3,4 got %d,%d,%d,%d", rowNum[0].Rank, rowNum[1].Rank, rowNum[2].Rank, rowNum[3].Rank)
	}

	// Sum metric: Gamma(240) should be #1
	bySum := ComputeLeaderboard(entries, RankingMetricSum, TieBreakerCompetition)
	if bySum[0].TeamName != "Gamma" || bySum[0].Rank != 1 {
		t.Fatalf("expected Gamma #1 by sum, got %+v", bySum[0])
	}
}

func TestPhase2HandlersRequireAuth(t *testing.T) {
	h := NewHandler(nil)
	checks := []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"GetRubric", h.HandleGetRubric},
		{"UpsertRubric", h.HandleUpsertRubric},
		{"CopyRubric", h.HandleCopyRubric},
		{"AdvanceEntries", h.HandleAdvanceEntries},
		{"GetRoundLineup", h.HandleGetRoundLineup},
		{"GetMyLineup", h.HandleGetMyLineup},
		{"ReorderQueue", h.HandleReorderQueue},
		{"UpdateQueueStatus", h.HandleUpdateQueueStatus},
		{"ListPanelScorecards", h.HandleListPanelScorecards},
		{"StartScoringEntry", h.HandleStartScoringEntry},
		{"SubmitScorecard", h.HandleSubmitScorecard},
		{"GetRoundAnalytics", h.HandleGetRoundAnalytics},
		{"GetRoundLeaderboard", h.HandleGetRoundLeaderboard},
		{"GetTrackLeaderboard", h.HandleGetTrackLeaderboard},
		{"RotatePublicLeaderboardToken", h.HandleRotatePublicLeaderboardToken},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
		})
	}
}

func TestValidateSubjectsEligible_RejectsForeignSubjects(t *testing.T) {
	uOK, uBad := "u-ok", "u-foreign"
	eligible := []EligibleEntry{{UserID: &uOK}}

	if err := validateSubjectsEligible([]EntrySubject{{UserID: &uOK}}, eligible); err != nil {
		t.Fatalf("expected confirmed user to pass, got %v", err)
	}
	if err := validateSubjectsEligible([]EntrySubject{{UserID: &uBad}}, eligible); err != ErrEntryNotConfirmed {
		t.Fatalf("AUD-007: expected ErrEntryNotConfirmed for unconfirmed/foreign user, got %v", err)
	}
	if err := validateSubjectsEligible([]EntrySubject{{UserID: &uOK}, {UserID: &uBad}}, eligible); err != ErrEntryNotConfirmed {
		t.Fatalf("AUD-007: expected ErrEntryNotConfirmed when batch contains foreign user, got %v", err)
	}
}

func TestRejectsNaNAndInfScores(t *testing.T) {
	rubric := &Rubric{
		ScoringMode: ScoringModeSimple,
		Criteria: []RubricCriterion{
			{ID: "c1", Name: "Impact", MinScore: 0, MaxScore: 10},
		},
	}

	// ComputeScorecardTotal must reject NaN, +Inf, -Inf.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		v := bad
		if _, _, err := ComputeScorecardTotal(rubric, []CriterionScoreInput{{CriterionID: "c1", Value: &v}}); err != ErrInvalidScoreValue {
			t.Fatalf("AUD-010: ComputeScorecardTotal(%v) err=%v, want ErrInvalidScoreValue", bad, err)
		}
	}

	// ParseCSVScoreRows must reject NaN, +Inf, -Inf cells.
	opts := CSVScoreImportOptions{
		EntryColumn:       "email",
		ColumnToCriterion: map[string]string{"Impact": "c1"},
	}
	for _, cell := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		csvData := []byte("email,Impact\na@example.com," + cell + "\n")
		rows, errs, err := ParseCSVScoreRows(csvData, opts)
		if err != nil {
			t.Fatalf("ParseCSVScoreRows(%q) unexpected fatal err: %v", cell, err)
		}
		if len(rows) != 0 || len(errs) == 0 {
			t.Fatalf("AUD-010: expected %q to be rejected with row error, got rows=%d errs=%d", cell, len(rows), len(errs))
		}
	}
}
