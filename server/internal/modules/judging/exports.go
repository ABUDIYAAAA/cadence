package judging

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// FormatLeaderboardCSV renders a leaderboard (with dynamic per-criterion average columns) into CSV bytes.
func FormatLeaderboardCSV(lb *LeaderboardResponse) []byte {
	critSet := make(map[string]struct{})
	for _, e := range lb.Entries {
		for cname := range e.CriterionAvgs {
			critSet[cname] = struct{}{}
		}
	}
	critNames := make([]string, 0, len(critSet))
	for cname := range critSet {
		critNames = append(critNames, cname)
	}
	sort.Strings(critNames)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	header := []string{"rank", "entry_name", "panel_name", "track_name", "avg_score", "aggregated_score", "percentile", "judge_count"}
	for _, cn := range critNames {
		header = append(header, "avg_"+cn)
	}
	_ = cw.Write(utils.SanitizeCSVRow(header))

	for _, e := range lb.Entries {
		name := e.TeamName
		if name == "" {
			name = e.UserName
		}
		row := []string{
			strconv.Itoa(e.Rank),
			name,
			e.PanelName,
			e.TrackName,
			strconv.FormatFloat(e.AvgScore, 'f', 4, 64),
			strconv.FormatFloat(e.AggregatedScore, 'f', 4, 64),
			strconv.FormatFloat(e.Percentile, 'f', 2, 64),
			strconv.Itoa(e.JudgeCount),
		}
		for _, cn := range critNames {
			if val, ok := e.CriterionAvgs[cn]; ok {
				row = append(row, strconv.FormatFloat(val, 'f', 4, 64))
			} else {
				row = append(row, "")
			}
		}
		_ = cw.Write(utils.SanitizeCSVRow(row))
	}
	cw.Flush()
	return buf.Bytes()
}

// FormatJudgeAnalyticsCSV renders per-judge timing & per-criterion average analytics into CSV bytes.
func FormatJudgeAnalyticsCSV(judges []JudgeAnalyticsRow) []byte {
	critSet := make(map[string]struct{})
	for _, j := range judges {
		for _, c := range j.ByCriterion {
			critSet[c.CriterionName] = struct{}{}
		}
	}
	critNames := make([]string, 0, len(critSet))
	for cn := range critSet {
		critNames = append(critNames, cn)
	}
	sort.Strings(critNames)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	header := []string{"judge_name", "judge_email", "teams_scored", "avg_scoring_seconds", "overall_avg_score"}
	for _, cn := range critNames {
		header = append(header, "avg_"+cn)
	}
	_ = cw.Write(utils.SanitizeCSVRow(header))

	for _, j := range judges {
		byName := make(map[string]float64, len(j.ByCriterion))
		for _, c := range j.ByCriterion {
			byName[c.CriterionName] = c.AvgScore
		}
		row := []string{
			j.JudgeName,
			j.JudgeEmail,
			strconv.Itoa(j.TeamsScored),
			strconv.FormatFloat(j.AvgScoringSeconds, 'f', 2, 64),
			strconv.FormatFloat(j.OverallAvgScore, 'f', 4, 64),
		}
		for _, cn := range critNames {
			if val, ok := byName[cn]; ok {
				row = append(row, strconv.FormatFloat(val, 'f', 4, 64))
			} else {
				row = append(row, "")
			}
		}
		_ = cw.Write(utils.SanitizeCSVRow(row))
	}
	cw.Flush()
	return buf.Bytes()
}

type rawExportScorecard struct {
	PanelName       string
	EntryName       string
	JudgeName       string
	JudgeEmail      string
	Source          string
	Status          string
	TotalScore      float64
	DurationSeconds int
	Notes           string
	SubmittedAt     *time.Time
	Criteria        map[string]float64
}

func (r *Repository) ListRawScorecardsForExport(ctx context.Context, roundID string) ([]rawExportScorecard, error) {
	rows, err := r.db.Query(ctx, `
		SELECT sc.id::text, p.name,
		       COALESCE(NULLIF(t.name, ''), u.name, u.email, '') AS entry_name,
		       COALESCE(ju.name, ''), COALESCE(ju.email, ''),
		       sc.source, sc.status, sc.total_score::float8, sc.duration_seconds, sc.notes, sc.submitted_at
		FROM judging_scorecards sc
		JOIN judging_panel_entries pe ON pe.id = sc.panel_entry_id
		JOIN judging_panels p ON p.id = sc.panel_id
		LEFT JOIN event_teams t ON t.id = pe.team_id
		LEFT JOIN users u ON u.id = pe.user_id
		LEFT JOIN users ju ON ju.id = sc.judge_user_id
		WHERE sc.round_id = $1::uuid
		ORDER BY p.sort_order ASC, entry_name ASC, ju.name ASC
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("list raw scorecards for export: %w", err)
	}
	defer rows.Close()

	out := make([]rawExportScorecard, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var id string
		var item rawExportScorecard
		item.Criteria = make(map[string]float64)
		if err := rows.Scan(
			&id, &item.PanelName, &item.EntryName,
			&item.JudgeName, &item.JudgeEmail,
			&item.Source, &item.Status, &item.TotalScore, &item.DurationSeconds, &item.Notes, &item.SubmittedAt,
		); err != nil {
			return nil, err
		}
		byID[id] = len(out)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}

	cRows, err := r.db.Query(ctx, `
		SELECT cs.scorecard_id::text, COALESCE(c.name, ''), cs.effective_value::float8
		FROM judging_criterion_scores cs
		JOIN judging_scorecards sc ON sc.id = cs.scorecard_id
		LEFT JOIN judging_rubric_criteria c ON c.id = cs.criterion_id
		WHERE sc.round_id = $1::uuid
	`, roundID)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()

	for cRows.Next() {
		var scID, cname string
		var val float64
		if err := cRows.Scan(&scID, &cname, &val); err != nil {
			return nil, err
		}
		if idx, ok := byID[scID]; ok {
			out[idx].Criteria[cname] = val
		}
	}
	return out, cRows.Err()
}

// FormatRawScorecardsCSV renders every judge × team × criterion scorecard into CSV bytes.
func FormatRawScorecardsCSV(cards []rawExportScorecard) []byte {
	critSet := make(map[string]struct{})
	for _, c := range cards {
		for cname := range c.Criteria {
			critSet[cname] = struct{}{}
		}
	}
	critNames := make([]string, 0, len(critSet))
	for cn := range critSet {
		critNames = append(critNames, cn)
	}
	sort.Strings(critNames)

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	header := []string{"panel_name", "entry_name", "judge_name", "judge_email", "source", "status", "total_score", "duration_seconds", "submitted_at", "notes"}
	header = append(header, critNames...)
	_ = cw.Write(utils.SanitizeCSVRow(header))

	for _, c := range cards {
		subAt := ""
		if c.SubmittedAt != nil {
			subAt = c.SubmittedAt.UTC().Format(time.RFC3339)
		}
		row := []string{
			c.PanelName,
			c.EntryName,
			c.JudgeName,
			c.JudgeEmail,
			c.Source,
			c.Status,
			strconv.FormatFloat(c.TotalScore, 'f', 4, 64),
			strconv.Itoa(c.DurationSeconds),
			subAt,
			c.Notes,
		}
		for _, cn := range critNames {
			if val, ok := c.Criteria[cn]; ok {
				row = append(row, strconv.FormatFloat(val, 'f', 4, 64))
			} else {
				row = append(row, "")
			}
		}
		_ = cw.Write(utils.SanitizeCSVRow(row))
	}
	cw.Flush()
	return buf.Bytes()
}

// --- Export Handlers ---

func (h *Handler) HandleExportRoundAnalyticsCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetRoundAnalytics(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	if strings.EqualFold(r.URL.Query().Get("format"), "json") {
		utils.JSON(w, http.StatusOK, res)
		return
	}
	lb := &LeaderboardResponse{RoundID: res.RoundID, RoundName: res.RoundName, Entries: res.Entries}
	writeCSVDownload(w, fmt.Sprintf("round-%s-analytics.csv", sanitizeFilePart(res.RoundName)), FormatLeaderboardCSV(lb))
}

func (h *Handler) HandleExportJudgeAnalyticsCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	res, err := h.service.GetRoundAnalytics(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeCSVDownload(w, fmt.Sprintf("round-%s-judges.csv", sanitizeFilePart(res.RoundName)), FormatJudgeAnalyticsCSV(res.Judges))
}

func (h *Handler) HandleExportRawScorecardsCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	_, ev, err := h.service.authorizeEventCoordinator(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	round, err := h.service.repo.GetRoundByID(r.Context(), ev.ID, chi.URLParam(r, "roundId"))
	if err != nil {
		writeError(w, err)
		return
	}
	cards, err := h.service.repo.ListRawScorecardsForExport(r.Context(), round.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeCSVDownload(w, fmt.Sprintf("round-%s-scorecards.csv", sanitizeFilePart(round.Name)), FormatRawScorecardsCSV(cards))
}

func (h *Handler) HandleExportTrackLeaderboardCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	lb, err := h.service.GetTrackLeaderboard(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "trackId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	if strings.EqualFold(r.URL.Query().Get("format"), "json") {
		utils.JSON(w, http.StatusOK, lb)
		return
	}
	writeCSVDownload(w, fmt.Sprintf("track-%s-leaderboard.csv", sanitizeFilePart(lb.TrackName)), FormatLeaderboardCSV(lb))
}

func writeCSVDownload(w http.ResponseWriter, filename string, data []byte) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func sanitizeFilePart(raw string) string {
	return utils.SanitizeFilePart(raw)
}
