package judging

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestComputeBalancedDistribution_EvenAndRemainder(t *testing.T) {
	panels := []Panel{
		{ID: "p1", Name: "Panel A"},
		{ID: "p2", Name: "Panel B"},
		{ID: "p3", Name: "Panel C"},
	}
	var pending []EntrySubject
	for i := 1; i <= 10; i++ {
		pending = append(pending, EntrySubject{TeamID: strPtr(fmt.Sprintf("t-%d", i))})
	}

	plan := ComputeBalancedDistribution(panels, pending, map[string]int{}, false, nil)
	if len(plan["p1"]) != 4 || len(plan["p2"]) != 3 || len(plan["p3"]) != 3 {
		t.Fatalf("expected 4/3/3 split, got %d/%d/%d", len(plan["p1"]), len(plan["p2"]), len(plan["p3"]))
	}
}

func TestComputeBalancedDistribution_RespectsExistingLoads(t *testing.T) {
	panels := []Panel{
		{ID: "p1", Name: "Panel A"},
		{ID: "p2", Name: "Panel B"},
		{ID: "p3", Name: "Panel C"},
	}
	existing := map[string]int{
		"p1": 5,
		"p2": 1,
		"p3": 0,
	}
	var pending []EntrySubject
	for i := 1; i <= 6; i++ {
		pending = append(pending, EntrySubject{TeamID: strPtr(fmt.Sprintf("t-%d", i))})
	}

	plan := ComputeBalancedDistribution(panels, pending, existing, false, nil)
	totalP1 := existing["p1"] + len(plan["p1"])
	totalP2 := existing["p2"] + len(plan["p2"])
	totalP3 := existing["p3"] + len(plan["p3"])

	// Starting at 5/1/0 + 6 entries = 12 total -> should fill p3 and p2 first to reach 5/3/4 or 5/4/3.
	if totalP1 != 5 {
		t.Fatalf("expected heavily loaded p1 to receive 0 new entries (stay 5), got %d", totalP1)
	}
	if totalP2+totalP3 != 7 || abs(totalP2-totalP3) > 1 {
		t.Fatalf("expected p2/p3 to balance around 3/4, got %d/%d", totalP2, totalP3)
	}
}

func TestComputeBalancedDistribution_ShufflePreservesAllEntries(t *testing.T) {
	panels := []Panel{{ID: "p1"}, {ID: "p2"}}
	pending := []EntrySubject{
		{TeamID: strPtr("t1")},
		{TeamID: strPtr("t2")},
		{TeamID: strPtr("t3")},
		{TeamID: strPtr("t4")},
	}
	// Deterministic reverse-ish randIntn
	plan := ComputeBalancedDistribution(panels, pending, map[string]int{}, true, func(n int) int { return 0 })
	seen := make(map[string]bool)
	for _, list := range plan {
		for _, s := range list {
			seen[s.Key()] = true
		}
	}
	if len(seen) != 4 {
		t.Fatalf("expected all 4 entries assigned after shuffle, got %d", len(seen))
	}
}

func TestParseSingleTrackInput_TXTAndCSV(t *testing.T) {
	txt := []byte("team_name\n# comment\nAlpha Squad\n\nBeta Builders\n")
	rows, err := ParseSingleTrackInput(txt, "")
	if err != nil {
		t.Fatalf("ParseSingleTrackInput txt failed: %v", err)
	}
	if len(rows) != 2 || rows[0].EntryKey != "Alpha Squad" || rows[1].EntryKey != "Beta Builders" {
		t.Fatalf("unexpected txt rows: %+v", rows)
	}

	csvData := []byte("id,team_name,notes\n1,Gamma Labs,ok\n2,Delta Force,ok\n")
	csvRows, err := ParseSingleTrackInput(csvData, "")
	if err != nil {
		t.Fatalf("ParseSingleTrackInput csv failed: %v", err)
	}
	if len(csvRows) != 2 || csvRows[0].EntryKey != "Gamma Labs" || csvRows[1].EntryKey != "Delta Force" {
		t.Fatalf("unexpected csv rows: %+v", csvRows)
	}
}

func TestParseMultiTrackCSV(t *testing.T) {
	csvData := []byte("team_name,track_name\nAlpha Squad,AI / ML\nBeta Builders,Web3\n")
	rows, err := ParseMultiTrackCSV(csvData, "", "")
	if err != nil {
		t.Fatalf("ParseMultiTrackCSV failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if rows[0].EntryKey != "Alpha Squad" || rows[0].TrackName != "AI / ML" {
		t.Fatalf("unexpected row 0: %+v", rows[0])
	}
	if rows[1].EntryKey != "Beta Builders" || rows[1].TrackName != "Web3" {
		t.Fatalf("unexpected row 1: %+v", rows[1])
	}
}

func TestHandlersRequireAuth(t *testing.T) {
	h := NewHandler(nil)
	checks := []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"ListFestJudges", h.HandleListFestJudges},
		{"ListMyPanels", h.HandleListMyPanels},
		{"ListTracks", h.HandleListTracks},
		{"CreateTrack", h.HandleCreateTrack},
		{"UpdateTrack", h.HandleUpdateTrack},
		{"DeleteTrack", h.HandleDeleteTrack},
		{"ListTrackEntries", h.HandleListTrackEntries},
		{"AssignTrackEntries", h.HandleAssignTrackEntries},
		{"RemoveTrackEntry", h.HandleRemoveTrackEntry},
		{"ImportSingleTrack", h.HandleImportSingleTrack},
		{"ImportMultiTrack", h.HandleImportMultiTrack},
		{"AssignTracksFromForm", h.HandleAssignTracksFromForm},
		{"ListRounds", h.HandleListRounds},
		{"CreateRound", h.HandleCreateRound},
		{"UpdateRound", h.HandleUpdateRound},
		{"DeleteRound", h.HandleDeleteRound},
		{"ListPanels", h.HandleListPanels},
		{"CreatePanel", h.HandleCreatePanel},
		{"UpdatePanel", h.HandleUpdatePanel},
		{"DeletePanel", h.HandleDeletePanel},
		{"CopyPanels", h.HandleCopyPanels},
		{"AssignPanelJudges", h.HandleAssignPanelJudges},
		{"RemovePanelJudge", h.HandleRemovePanelJudge},
		{"ListPanelEntries", h.HandleListPanelEntries},
		{"AssignPanelEntries", h.HandleAssignPanelEntries},
		{"RemovePanelEntry", h.HandleRemovePanelEntry},
		{"AutoDistribute", h.HandleAutoDistribute},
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

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
