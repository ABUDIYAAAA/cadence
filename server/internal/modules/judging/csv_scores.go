package judging

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

type parsedCSVScoreRow struct {
	RowNumber int
	EntryKey  string
	JudgeKey  string
	Values    map[string]*float64 // criterion_id -> parsed float (nil if cell empty)
}

// ParseCSVScoreRows parses a score CSV using column-to-criterion mapping (supporting all criteria
// or a single criterion).
func ParseCSVScoreRows(raw []byte, opts CSVScoreImportOptions) ([]parsedCSVScoreRow, []UnmatchedImportRow, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(opts.ColumnToCriterion) == 0 {
		return nil, nil, ErrInvalidImportData
	}

	reader := csv.NewReader(bytes.NewReader(trimmed))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	records, err := reader.ReadAll()
	if err != nil && err != io.EOF {
		return nil, nil, fmt.Errorf("%w: %v", ErrInvalidImportData, err)
	}
	const maxCSVScoreRows = 2000
	if len(records) < 2 || len(records)-1 > maxCSVScoreRows {
		return nil, nil, ErrInvalidImportData
	}

	headerIdx := make(map[string]int, len(records[0]))
	for i, h := range records[0] {
		headerIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}

	entryCol := strings.ToLower(strings.TrimSpace(opts.EntryColumn))
	entryIdx := -1
	if entryCol != "" {
		if idx, ok := headerIdx[entryCol]; ok {
			entryIdx = idx
		}
	} else {
		for i, h := range records[0] {
			if isKnownEntryHeader(h) {
				entryIdx = i
				break
			}
		}
	}
	if entryIdx == -1 {
		return nil, nil, fmt.Errorf("%w: entry column not found", ErrInvalidImportData)
	}

	judgeIdx := -1
	if jc := strings.ToLower(strings.TrimSpace(opts.JudgeColumn)); jc != "" {
		if idx, ok := headerIdx[jc]; ok {
			judgeIdx = idx
		}
	}

	colToCritIdx := make(map[int]string, len(opts.ColumnToCriterion))
	for csvCol, critID := range opts.ColumnToCriterion {
		idx, ok := headerIdx[strings.ToLower(strings.TrimSpace(csvCol))]
		if !ok {
			return nil, nil, fmt.Errorf("%w: mapped column %q not found in CSV header", ErrInvalidImportData, csvCol)
		}
		colToCritIdx[idx] = strings.TrimSpace(critID)
	}

	var parsed []parsedCSVScoreRow
	var rowErrs []UnmatchedImportRow

	for rIdx := 1; rIdx < len(records); rIdx++ {
		rec := records[rIdx]
		if entryIdx >= len(rec) {
			continue
		}
		ek := strings.TrimSpace(rec[entryIdx])
		if ek == "" {
			continue
		}
		jk := ""
		if judgeIdx >= 0 && judgeIdx < len(rec) {
			jk = strings.TrimSpace(rec[judgeIdx])
		}

		vals := make(map[string]*float64, len(colToCritIdx))
		rowValid := true
		for cIdx, critID := range colToCritIdx {
			cell := ""
			if cIdx < len(rec) {
				cell = strings.TrimSpace(rec[cIdx])
			}
			if cell == "" {
				vals[critID] = nil
				continue
			}
			f, err := strconv.ParseFloat(cell, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				rowErrs = append(rowErrs, UnmatchedImportRow{
					Row:    rIdx + 1,
					Value:  cell,
					Reason: fmt.Sprintf("invalid numeric score for %s", ek),
				})
				rowValid = false
				break
			}
			fCopy := f
			vals[critID] = &fCopy
		}
		if !rowValid {
			continue
		}
		parsed = append(parsed, parsedCSVScoreRow{
			RowNumber: rIdx + 1,
			EntryKey:  ek,
			JudgeKey:  jk,
			Values:    vals,
		})
	}
	return parsed, rowErrs, nil
}

// MergeAndComputeCSVScore merges newly uploaded criterion values onto any existing criterion values
// for a scorecard. If all required criteria are satisfied (or allow_empty applies), it returns
// status="submitted" and the computed total; otherwise it saves partial progress as status="draft".
func MergeAndComputeCSVScore(
	rubric *Rubric,
	existing map[string]*float64,
	incoming map[string]*float64,
) (status string, total float64, computed []ComputedCriterionScore, err error) {
	merged := make(map[string]*float64, len(rubric.Criteria))
	for k, v := range existing {
		merged[k] = v
	}
	for k, v := range incoming {
		if v != nil {
			merged[k] = v
		} else if _, had := merged[k]; !had {
			merged[k] = nil
		}
	}

	inputs := make([]CriterionScoreInput, 0, len(rubric.Criteria))
	for _, c := range rubric.Criteria {
		inputs = append(inputs, CriterionScoreInput{
			CriterionID: c.ID,
			Value:       merged[c.ID],
		})
	}

	total, computed, err = ComputeScorecardTotal(rubric, inputs)
	if err == nil {
		return ScorecardStatusSubmitted, total, computed, nil
	}
	if !errors.Is(err, ErrMissingRequiredScore) {
		return "", 0, nil, err
	}

	// Partial upload (e.g. single criterion uploaded before others): validate provided values and save as draft.
	var draftComputed []ComputedCriterionScore
	for _, c := range rubric.Criteria {
		val := merged[c.ID]
		if val == nil {
			continue
		}
		minAllowed := c.MinScore
		if !rubric.NegativeMarking && minAllowed < 0 {
			minAllowed = 0
		}
		if (!rubric.NegativeMarking && *val < 0) || *val < minAllowed || *val > c.MaxScore {
			return "", 0, nil, ErrInvalidScoreValue
		}
		draftComputed = append(draftComputed, ComputedCriterionScore{
			CriterionID:    c.ID,
			RawValue:       val,
			EffectiveValue: *val,
			WasEmpty:       false,
		})
	}
	return ScorecardStatusDraft, 0, draftComputed, nil
}

// --- Repository helpers for CSV score upload ---

func (r *Repository) ListAllRoundPanelEntries(ctx context.Context, roundID string) ([]PanelEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT pe.id::text, pe.round_id::text, pe.panel_id::text, p.name,
		       pe.team_id::text, COALESCE(t.name, ''),
		       pe.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       pe.queue_position, pe.queue_status, pe.started_at, pe.completed_at,
		       pe.scores_locked, pe.scores_locked_reason, pe.scores_locked_by::text, pe.scores_locked_at,
		       pe.assigned_via, pe.assigned_by::text, pe.created_at, pe.updated_at
		FROM judging_panel_entries pe
		JOIN judging_panels p ON p.id = pe.panel_id
		LEFT JOIN event_teams t ON t.id = pe.team_id
		LEFT JOIN users u ON u.id = pe.user_id
		WHERE pe.round_id = $1::uuid
		ORDER BY p.sort_order ASC, pe.queue_position ASC
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("list all round panel entries: %w", err)
	}
	defer rows.Close()

	out := make([]PanelEntry, 0)
	for rows.Next() {
		var item PanelEntry
		if err := rows.Scan(
			&item.ID, &item.RoundID, &item.PanelID, &item.PanelName,
			&item.TeamID, &item.TeamName,
			&item.UserID, &item.UserName, &item.UserEmail,
			&item.QueuePosition, &item.QueueStatus, &item.StartedAt, &item.CompletedAt,
			&item.ScoresLocked, &item.ScoresLockedReason, &item.ScoresLockedBy, &item.ScoresLockedAt,
			&item.AssignedVia, &item.AssignedBy, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) GetExistingCriterionScores(ctx context.Context, panelEntryID, judgeUserID string) (map[string]*float64, error) {
	rows, err := r.db.Query(ctx, `
		SELECT cs.criterion_id::text, cs.raw_value::float8
		FROM judging_criterion_scores cs
		JOIN judging_scorecards sc ON sc.id = cs.scorecard_id
		WHERE sc.panel_entry_id = $1::uuid AND sc.judge_user_id = $2::uuid
	`, panelEntryID, judgeUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]*float64)
	for rows.Next() {
		var cid string
		var val *float64
		if err := rows.Scan(&cid, &val); err != nil {
			return nil, err
		}
		out[cid] = val
	}
	return out, rows.Err()
}

func (r *Repository) UpsertScorecardWithSource(
	ctx context.Context,
	festID, eventID, roundID, panelID, panelEntryID, judgeUserID string,
	source, status, notes string,
	totalScore float64,
	explicitDuration *int,
	scores []ComputedCriterionScore,
	overrideLocked bool,
) (*Scorecard, error) {
	sc, err := r.upsertScorecardTx(ctx, festID, eventID, roundID, panelID, panelEntryID, judgeUserID, status, notes, totalScore, explicitDuration, scores, overrideLocked)
	if err != nil {
		return nil, err
	}
	if source != "" && source != ScorecardSourceJudgeUI {
		_, _ = r.db.Exec(ctx, `UPDATE judging_scorecards SET source = $2 WHERE id = $1::uuid`, sc.ID, source)
		sc.Source = source
	}
	return sc, nil
}

// --- Service & Handler ---

func (s *Service) ImportScoresCSV(ctx context.Context, festSlug, eventSlug, roundID, actorID string, raw []byte, opts CSVScoreImportOptions) (*CSVScoreImportResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.Status != RoundStatusActive {
		return nil, ErrRoundNotActive
	}
	if opts.OverrideLocked {
		if _, _, permErr := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestJudgingManage); permErr != nil {
			return nil, ErrForbidden
		}
	}
	if round.ScoresLocked && !opts.OverrideLocked {
		return nil, ErrScoresLocked
	}
	rubric, err := s.repo.GetRubricByRound(ctx, roundID)
	if err != nil {
		return nil, err
	}

	parsedRows, parseErrs, err := ParseCSVScoreRows(raw, opts)
	if err != nil {
		return nil, err
	}

	panelEntries, err := s.repo.ListAllRoundPanelEntries(ctx, roundID)
	if err != nil {
		return nil, err
	}
	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}
	lookup := buildEntryLookup(eligible)

	entryBySubjectKey := make(map[string]PanelEntry, len(panelEntries))
	for _, pe := range panelEntries {
		k := EntrySubject{TeamID: pe.TeamID, UserID: pe.UserID}.Key()
		if k != "" {
			entryBySubjectKey[k] = pe
		}
	}

	// Optional judge email/id lookup across fest judges
	judges, _ := s.repo.ListFestJudges(ctx, fest.ID)
	judgeByEmail := make(map[string]string, len(judges))
	judgeByID := make(map[string]bool, len(judges))
	for _, j := range judges {
		judgeByEmail[strings.ToLower(strings.TrimSpace(j.Email))] = j.UserID
		judgeByID[j.UserID] = true
	}

	res := &CSVScoreImportResult{Errors: append([]UnmatchedImportRow{}, parseErrs...)}

	for _, row := range parsedRows {
		matched, ok := lookup.match(row.EntryKey)
		if !ok {
			res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "no confirmed team/participant matched"})
			continue
		}
		pe, inRound := entryBySubjectKey[matched.Key()]
		if !inRound {
			res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "entry is not assigned to any panel in this round"})
			continue
		}
		if pe.QueueStatus == QueueStatusDisqualified {
			res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "entry is disqualified"})
			continue
		}
		if pe.ScoresLocked && !opts.OverrideLocked {
			res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "entry scores are locked"})
			continue
		}

		targetJudgeID := actorID
		if row.JudgeKey != "" {
			if judgeByID[row.JudgeKey] {
				targetJudgeID = row.JudgeKey
			} else if uid, ok := judgeByEmail[strings.ToLower(row.JudgeKey)]; ok {
				targetJudgeID = uid
			} else {
				res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.JudgeKey, Reason: "unknown judge email or user_id"})
				continue
			}
			onPanel, jpErr := s.repo.IsJudgeOnPanel(ctx, pe.PanelID, targetJudgeID)
			if jpErr != nil {
				return nil, jpErr
			}
			if !onPanel {
				res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.JudgeKey, Reason: "judge is not assigned to this entry's panel"})
				continue
			}
		}

		existing, err := s.repo.GetExistingCriterionScores(ctx, pe.ID, targetJudgeID)
		if err != nil {
			return nil, err
		}
		status, total, computed, err := MergeAndComputeCSVScore(rubric, existing, row.Values)
		if err != nil {
			res.Errors = append(res.Errors, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: err.Error()})
			continue
		}

		if _, err := s.repo.UpsertScorecardWithSource(
			ctx, fest.ID, ev.ID, roundID, pe.PanelID, pe.ID, targetJudgeID,
			ScorecardSourceCSVUpload, status, "", total, nil, computed, opts.OverrideLocked,
		); err != nil {
			return nil, err
		}
		res.ImportedCount++
		if status == ScorecardStatusSubmitted {
			res.SubmittedCount++
			if autoLocked, lockErr := s.repo.CheckAndAutoLockPanelEntry(ctx, pe.PanelID, pe.ID); lockErr == nil && autoLocked {
				s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingScoresLocked, pkgAudit.TargetJudgingLock, pe.ID,
					fmt.Sprintf("Auto-locked entry %s after all panel judges submitted scores", pe.ID),
					pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: pe.PanelID, EntityID: pe.ID, Scope: "entry", Details: map[string]any{"reason": LockReasonAllJudgesSubmitted}},
				)
			}
		} else {
			res.DraftCount++
		}
	}

	if res.SubmittedCount > 0 && round.LeaderboardLive && round.LeaderboardVisibility == LeaderboardVisibilityPublic {
		s.publishEventUpdate(ctx, ev.ID, "judging.leaderboard_updated", map[string]any{
			"round_id": round.ID,
			"track_id": round.TrackID,
			"source":   ScorecardSourceCSVUpload,
		})
	}

	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingScoresCSVUploaded, pkgAudit.TargetJudgingScorecard, roundID,
		fmt.Sprintf("Imported %d CSV score rows (%d submitted, %d draft) into round %s", res.ImportedCount, res.SubmittedCount, res.DraftCount, round.Name),
		pkgAudit.JudgingMetadata{
			EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID,
			Details: map[string]any{
				"imported_count":  res.ImportedCount,
				"submitted_count": res.SubmittedCount,
				"draft_count":     res.DraftCount,
				"error_count":     len(res.Errors),
				"mapped_columns":  len(opts.ColumnToCriterion),
			},
		},
	)
	return res, nil
}

func (h *Handler) HandleImportScoresCSV(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var raw []byte
	var opts CSVScoreImportOptions

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxImportBytes+(1<<20))
		if err := r.ParseMultipartForm(maxImportBytes); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, ErrInvalidImportData.Error())
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "missing 'file' field in multipart upload")
			return
		}
		defer file.Close()
		raw, err = io.ReadAll(io.LimitReader(file, maxImportBytes))
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "failed to read uploaded file")
			return
		}
		if mappingStr := strings.TrimSpace(r.FormValue("mapping")); mappingStr != "" {
			if err := json.Unmarshal([]byte(mappingStr), &opts); err != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "invalid mapping JSON")
				return
			}
		}
	} else {
		var err error
		raw, err = io.ReadAll(io.LimitReader(r.Body, maxImportBytes))
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
			return
		}
	}

	q := r.URL.Query()
	if opts.EntryColumn == "" {
		opts.EntryColumn = strings.TrimSpace(q.Get("entry_column"))
	}
	if opts.JudgeColumn == "" {
		opts.JudgeColumn = strings.TrimSpace(q.Get("judge_column"))
	}
	if len(opts.ColumnToCriterion) == 0 {
		if cm := strings.TrimSpace(q.Get("column_map")); cm != "" {
			if err := json.Unmarshal([]byte(cm), &opts.ColumnToCriterion); err != nil {
				utils.ErrorJSON(w, http.StatusBadRequest, "invalid column_map JSON")
				return
			}
		}
	}
	if q.Get("override_locked") == "true" {
		opts.OverrideLocked = true
	}

	res, err := h.service.ImportScoresCSV(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), chi.URLParam(r, "roundId"), userID, raw, opts)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, res)
}
