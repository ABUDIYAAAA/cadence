package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

type ApproveTeamIdentifier struct {
	TeamName    string `json:"team_name,omitempty"`
	LeaderEmail string `json:"leader_email,omitempty"`
	Email       string `json:"email,omitempty"`
}

type BulkApproveTeamsRequest struct {
	Identifiers []ApproveTeamIdentifier `json:"identifiers"`
}

type BulkApproveTeamResult struct {
	Identifier     string `json:"identifier"`
	TeamID         string `json:"team_id,omitempty"`
	TeamName       string `json:"team_name,omitempty"`
	RegistrationID string `json:"registration_id,omitempty"`
	Status         string `json:"status"` // "approved", "waitlisted", "skipped", "not_found", "error"
	Error          string `json:"error,omitempty"`
}

type BulkApproveTeamsResponse struct {
	ApprovedCount   int                     `json:"approved_count"`
	WaitlistedCount int                     `json:"waitlisted_count"`
	SkippedCount    int                     `json:"skipped_count"`
	NotFoundCount   int                     `json:"not_found_count"`
	ErrorCount      int                     `json:"error_count"`
	Results         []BulkApproveTeamResult `json:"results"`
}

func (r *Repository) BulkApproveTeams(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	reviewerID string,
	identifiers []ApproveTeamIdentifier,
) (*BulkApproveTeamsResponse, error) {
	resp := &BulkApproveTeamsResponse{
		Results: make([]BulkApproveTeamResult, 0, len(identifiers)),
	}
	seenRegIDs := make(map[string]struct{}, len(identifiers))

	for _, id := range identifiers {
		teamName := strings.TrimSpace(id.TeamName)
		leaderEmail := strings.ToLower(strings.TrimSpace(id.LeaderEmail))
		memberEmail := strings.ToLower(strings.TrimSpace(id.Email))

		label := teamName
		if label == "" {
			label = leaderEmail
		}
		if label == "" {
			label = memberEmail
		}
		if label == "" {
			resp.SkippedCount++
			continue
		}

		res := r.approveSingleTeamByIdentifier(ctx, fest, ev, reviewerID, label, teamName, leaderEmail, memberEmail, seenRegIDs)
		switch res.Status {
		case "approved":
			resp.ApprovedCount++
		case "waitlisted":
			resp.WaitlistedCount++
		case "skipped":
			resp.SkippedCount++
		case "not_found":
			resp.NotFoundCount++
		default:
			resp.ErrorCount++
		}
		resp.Results = append(resp.Results, res)
	}

	return resp, nil
}

func (r *Repository) approveSingleTeamByIdentifier(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	reviewerID, label, teamName, leaderEmail, memberEmail string,
	seenRegIDs map[string]struct{},
) BulkApproveTeamResult {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return BulkApproveTeamResult{Identifier: label, Status: "error", Error: "failed to start transaction"}
	}
	defer func() { _ = tx.Rollback(ctx) }()

	liveEv, err := lockEventForWriteTx(ctx, tx, ev)
	if err != nil {
		return BulkApproveTeamResult{Identifier: label, Status: "error", Error: err.Error()}
	}
	if liveEv.Status != StatusPublished {
		return BulkApproveTeamResult{Identifier: label, Status: "skipped", Error: "event must be published to approve teams"}
	}

	var (
		regID     string
		teamID    string
		foundName string
		regStatus string
	)

	// Match team registration by team_name, leader_email, or any member email.
	err = tx.QueryRow(ctx, `
		SELECT er.id, t.id, t.name, er.status
		FROM event_registrations er
		JOIN event_teams t ON t.id = er.team_id
		WHERE er.event_id = $1
		  AND (
		      ($2 <> '' AND LOWER(t.name) = LOWER($2))
		      OR ($3 <> '' AND LOWER(COALESCE(t.leader_email, '')) = $3)
		      OR ($4 <> '' AND (
		          LOWER(COALESCE(t.leader_email, '')) = $4
		          OR EXISTS (
		              SELECT 1 FROM event_team_members tm
		              LEFT JOIN users u ON u.id = tm.user_id
		              WHERE tm.team_id = t.id
		                AND LOWER(COALESCE(u.email, tm.email)) = $4
		          )
		      ))
		  )
		ORDER BY
		  CASE er.status
		    WHEN 'pending_approval' THEN 0
		    WHEN 'waitlisted' THEN 1
		    WHEN 'confirmed' THEN 2
		    ELSE 3
		  END,
		  er.created_at ASC
		LIMIT 1
		FOR UPDATE OF er
	`, liveEv.ID, teamName, leaderEmail, memberEmail).Scan(&regID, &teamID, &foundName, &regStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BulkApproveTeamResult{Identifier: label, Status: "not_found", Error: "no matching team registration found"}
		}
		return BulkApproveTeamResult{Identifier: label, Status: "error", Error: "failed to look up team registration"}
	}

	if _, dup := seenRegIDs[regID]; dup {
		return BulkApproveTeamResult{
			Identifier:     label,
			TeamID:         teamID,
			TeamName:       foundName,
			RegistrationID: regID,
			Status:         "skipped",
			Error:          "already processed in this batch",
		}
	}
	seenRegIDs[regID] = struct{}{}

	if regStatus == RegStatusConfirmed {
		return BulkApproveTeamResult{
			Identifier:     label,
			TeamID:         teamID,
			TeamName:       foundName,
			RegistrationID: regID,
			Status:         "skipped",
			Error:          "already confirmed",
		}
	}
	if regStatus != RegStatusPendingApproval {
		return BulkApproveTeamResult{
			Identifier:     label,
			TeamID:         teamID,
			TeamName:       foundName,
			RegistrationID: regID,
			Status:         "skipped",
			Error:          fmt.Sprintf("status is %s (not pending_approval)", regStatus),
		}
	}

	var memberCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM event_team_members WHERE team_id = $1`, teamID).Scan(&memberCount); err != nil {
		return BulkApproveTeamResult{Identifier: label, TeamID: teamID, TeamName: foundName, Status: "error", Error: "failed to count team members"}
	}
	if memberCount < liveEv.MinTeamSize || memberCount > liveEv.MaxTeamSize {
		return BulkApproveTeamResult{Identifier: label, TeamID: teamID, TeamName: foundName, Status: "error", Error: ErrTeamSizeOutOfBounds.Error()}
	}

	newStatus, err := claimCapacitySlotTx(ctx, tx, liveEv)
	if err != nil {
		return BulkApproveTeamResult{Identifier: label, TeamID: teamID, TeamName: foundName, Status: "error", Error: err.Error()}
	}

	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE event_registrations
		SET status = $2, rejection_reason = NULL, reviewed_by = $3, reviewed_at = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1
	`, regID, newStatus, reviewerID, now); err != nil {
		return BulkApproveTeamResult{Identifier: label, TeamID: teamID, TeamName: foundName, Status: "error", Error: "failed to approve registration"}
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegReviewed,
			pkgAudit.TargetFestRegistration,
			regID,
			fmt.Sprintf("Bulk-approved team %s for event %s (%s)", foundName, liveEv.Name, newStatus),
			pkgAudit.FestRegistrationMetadata{
				FestID:         fest.ID,
				Slug:           fest.Slug,
				EventID:        liveEv.ID,
				EventSlug:      liveEv.Slug,
				RegistrationID: regID,
				TeamID:         teamID,
				Status:         newStatus,
			},
		)
		if err == nil {
			_ = r.auditor.RecordTx(ctx, tx, aev)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return BulkApproveTeamResult{Identifier: label, TeamID: teamID, TeamName: foundName, Status: "error", Error: "failed to commit approval"}
	}

	resultStatus := "approved"
	if newStatus == RegStatusWaitlisted {
		resultStatus = "waitlisted"
	}
	return BulkApproveTeamResult{
		Identifier:     label,
		TeamID:         teamID,
		TeamName:       foundName,
		RegistrationID: regID,
		Status:         resultStatus,
	}
}

func (s *Service) BulkApproveTeams(ctx context.Context, festSlug, eventSlug, callerID string, req BulkApproveTeamsRequest) (*BulkApproveTeamsResponse, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, callerID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.ParticipationMode != ParticipationTeam {
		return nil, ErrTeamEventOnly
	}
	if len(req.Identifiers) == 0 {
		return nil, ErrInvalidImportPayload
	}
	resp, err := s.repo.BulkApproveTeams(ctx, fest, ev, callerID, req.Identifiers)
	if err != nil {
		return nil, err
	}
	if s.onAccessChanged != nil && resp != nil {
		for _, res := range resp.Results {
			if res.Status == "approved" && res.TeamID != "" {
				tid := res.TeamID
				s.notifyAccessChangedForReg(ctx, ev.ID, &Registration{TeamID: &tid})
			}
		}
	}
	return resp, nil
}

func (h *Handler) HandleBulkApproveTeams(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req BulkApproveTeamsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	resp, err := h.service.BulkApproveTeams(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}
