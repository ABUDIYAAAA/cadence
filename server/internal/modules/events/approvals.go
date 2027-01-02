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

const StatusPendingApproval = "pending_approval"

var (
	ErrNotPendingApproval = errors.New("event is not pending publish approval")
)

type RejectPublishRequest struct {
	Reason string `json:"reason,omitempty"`
}

type PendingApprovalEvent struct {
	ID                 string         `json:"id"`
	FestID             string         `json:"fest_id"`
	Slug               string         `json:"slug"`
	Name               string         `json:"name"`
	Description        string         `json:"description"`
	EligibilityRules   string         `json:"eligibility_rules"`
	Venue              string         `json:"venue"`
	StartTime          time.Time      `json:"start_time"`
	EndTime            time.Time      `json:"end_time"`
	RegStart           *time.Time     `json:"reg_start,omitempty"`
	RegEnd             *time.Time     `json:"reg_end,omitempty"`
	MaxCapacity        *int           `json:"max_capacity,omitempty"`
	FirstPrize         *string        `json:"first_prize,omitempty"`
	SecondPrize        *string        `json:"second_prize,omitempty"`
	ThirdPrize         *string        `json:"third_prize,omitempty"`
	BannerURL          *string        `json:"banner_url,omitempty"`
	Status             string         `json:"status"`
	Visibility         string         `json:"visibility"`
	ParticipationMode  string         `json:"participation_mode"`
	PublishRequestedBy *string        `json:"publish_requested_by,omitempty"`
	PublishRequestedAt *time.Time     `json:"publish_requested_at,omitempty"`
	POCs               []POCResponse  `json:"pocs"`
	Files              []EventFile    `json:"files"`
	Links              []EventLink    `json:"links"`
	Timeline           []TimelineItem `json:"timeline"`
}

// --- Repository helpers ---

func (r *Repository) SyncEventRegEnd(ctx context.Context, festID, eventID string, regEnd *time.Time) error {
	_, err := r.db.Exec(ctx, `
		UPDATE events
		SET reg_end = $3, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, eventID, regEnd)
	return err
}

func (r *Repository) RequestEventPublish(ctx context.Context, festID, eventID, requesterID string, directPublish bool) (string, error) {
	if directPublish {
		var status string
		err := r.db.QueryRow(ctx, `
			UPDATE events
			SET status = 'published',
			    publish_approved_by = $3::uuid,
			    publish_approved_at = CURRENT_TIMESTAMP,
			    publish_rejection_reason = NULL,
			    updated_at = CURRENT_TIMESTAMP
			WHERE fest_id = $1::uuid AND id = $2::uuid
			  AND status IN ('draft', 'pending_approval')
			RETURNING status
		`, festID, eventID, requesterID).Scan(&status)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				var exists bool
				if qErr := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE fest_id = $1::uuid AND id = $2::uuid)`, festID, eventID).Scan(&exists); qErr == nil && exists {
					return "", ErrInvalidEventTransition
				}
				return "", ErrEventNotFound
			}
			return "", err
		}
		return status, nil
	}

	var status string
	err := r.db.QueryRow(ctx, `
		UPDATE events
		SET status = 'pending_approval',
		    publish_requested_by = $3::uuid,
		    publish_requested_at = CURRENT_TIMESTAMP,
		    publish_rejection_reason = NULL,
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid AND status = 'draft'
		RETURNING status
	`, festID, eventID, requesterID).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			var exists bool
			if qErr := r.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM events WHERE fest_id = $1::uuid AND id = $2::uuid)`, festID, eventID).Scan(&exists); qErr == nil && exists {
				return "", ErrForbidden
			}
			return "", ErrEventNotFound
		}
		return "", err
	}
	return status, nil
}

func (r *Repository) ApproveEventPublish(ctx context.Context, festID, eventID, approverID string) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE events
		SET status = 'published',
		    publish_approved_by = $3::uuid,
		    publish_approved_at = CURRENT_TIMESTAMP,
		    publish_rejection_reason = NULL,
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid AND status = 'pending_approval'
	`, festID, eventID, approverID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotPendingApproval
	}
	return nil
}

func (r *Repository) RejectEventPublish(ctx context.Context, festID, eventID, reason string) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE events
		SET status = 'draft',
		    publish_rejection_reason = NULLIF($3, ''),
		    updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid AND status = 'pending_approval'
	`, festID, eventID, strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotPendingApproval
	}
	return nil
}

func (r *Repository) ListPendingApprovalEvents(ctx context.Context, festID string) ([]PendingApprovalEvent, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, fest_id::text, slug, name, description, eligibility_rules, venue,
		       start_time, end_time, reg_start, reg_end, max_capacity,
		       first_prize, second_prize, third_prize, banner_url,
		       status, visibility, participation_mode,
		       publish_requested_by::text, publish_requested_at
		FROM events
		WHERE fest_id = $1::uuid AND status = 'pending_approval'
		ORDER BY publish_requested_at ASC NULLS LAST, created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending approval events: %w", err)
	}
	defer rows.Close()

	out := make([]PendingApprovalEvent, 0)
	for rows.Next() {
		var ev PendingApprovalEvent
		if err := rows.Scan(
			&ev.ID, &ev.FestID, &ev.Slug, &ev.Name, &ev.Description, &ev.EligibilityRules, &ev.Venue,
			&ev.StartTime, &ev.EndTime, &ev.RegStart, &ev.RegEnd, &ev.MaxCapacity,
			&ev.FirstPrize, &ev.SecondPrize, &ev.ThirdPrize, &ev.BannerURL,
			&ev.Status, &ev.Visibility, &ev.ParticipationMode,
			&ev.PublishRequestedBy, &ev.PublishRequestedAt,
		); err != nil {
			return nil, fmt.Errorf("scan pending approval event: %w", err)
		}
		ev.POCs = []POCResponse{}
		ev.Files = []EventFile{}
		ev.Links = []EventLink{}
		ev.Timeline = []TimelineItem{}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Hydrate full preview data for each pending event.
	for i := range out {
		if files, err := r.ListEventFiles(ctx, out[i].ID); err == nil {
			out[i].Files = files
		}
		if links, err := r.ListEventLinks(ctx, out[i].ID); err == nil {
			out[i].Links = links
		}
		if tl, err := r.ListTimelineItems(ctx, out[i].ID); err == nil {
			out[i].Timeline = tl
		}
		pocRows, err := r.db.Query(ctx, `
			SELECT fm.id::text, fm.user_id::text, fm.email, COALESCE(NULLIF(fm.invited_name, ''), u.name, '')
			FROM event_pocs ep
			JOIN fest_members fm ON fm.id = ep.member_id
			LEFT JOIN users u ON u.id = fm.user_id
			WHERE ep.event_id = $1::uuid
		`, out[i].ID)
		if err == nil {
			for pocRows.Next() {
				var p POCResponse
				if pocRows.Scan(&p.MemberID, &p.UserID, &p.Email, &p.Name) == nil {
					out[i].POCs = append(out[i].POCs, p)
				}
			}
			pocRows.Close()
		}
	}
	return out, nil
}

// --- Service ---

func (s *Service) ListPendingApprovals(ctx context.Context, festSlug, userID string) ([]PendingApprovalEvent, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return s.repo.ListPendingApprovalEvents(ctx, fest.ID)
}

func (s *Service) RequestPublish(ctx context.Context, festSlug, eventSlug, userID string) (string, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return "", err
	}
	// Check whether caller holds full fest-level publish/update permission.
	_, _, festPermErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	directPublish := festPermErr == nil
	status, err := s.repo.RequestEventPublish(ctx, fest.ID, ev.ID, userID, directPublish)
	if err != nil {
		return "", err
	}
	if s.repo.auditor != nil {
		action := pkgAudit.ActionFestEventPublishRequested
		desc := fmt.Sprintf("Requested publish approval for event %s in fest %s", ev.Name, fest.Name)
		if directPublish && status == StatusPublished {
			action = pkgAudit.ActionFestEventPublishApproved
			desc = fmt.Sprintf("Published event %s in fest %s", ev.Name, fest.Name)
		}
		if aev, aErr := pkgAudit.NewEvent(action, pkgAudit.TargetFestEvent, ev.ID, desc, pkgAudit.FestEventMetadata{
			FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, Name: ev.Name, Status: status,
		}); aErr == nil {
			_ = s.repo.auditor.Record(ctx, aev)
		}
	}
	if status == StatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, ev, "event_publish", ev.ID, ev.Name, userID)
	}
	return status, nil
}

func (s *Service) ApprovePublish(ctx context.Context, festSlug, eventSlug, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), true)
	if err != nil {
		return err
	}
	if err := s.repo.ApproveEventPublish(ctx, fest.ID, ev.ID, userID); err != nil {
		return err
	}
	if s.repo.auditor != nil {
		if aev, aErr := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventPublishApproved,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Approved publish for event %s in fest %s", ev.Name, fest.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, Name: ev.Name, Status: StatusPublished},
		); aErr == nil {
			_ = s.repo.auditor.Record(ctx, aev)
		}
	}
	return nil
}

func (s *Service) RejectPublish(ctx context.Context, festSlug, eventSlug, userID, reason string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), true)
	if err != nil {
		return err
	}
	if err := s.repo.RejectEventPublish(ctx, fest.ID, ev.ID, reason); err != nil {
		return err
	}
	if s.repo.auditor != nil {
		if aev, aErr := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventPublishRejected,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Rejected publish for event %s in fest %s", ev.Name, fest.Name),
			pkgAudit.FestEventMetadata{FestID: fest.ID, Slug: fest.Slug, EventID: ev.ID, EventSlug: ev.Slug, Name: ev.Name, Status: StatusDraft},
		); aErr == nil {
			_ = s.repo.auditor.Record(ctx, aev)
		}
	}
	return nil
}

// --- Handlers ---

func (h *Handler) HandleListPendingApprovals(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	events, err := h.service.ListPendingApprovals(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *Handler) HandleRequestPublish(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	status, err := h.service.RequestPublish(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": status})
}

func (h *Handler) HandleApprovePublish(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.ApprovePublish(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID); err != nil {
		if errors.Is(err, ErrNotPendingApproval) {
			utils.ErrorJSON(w, http.StatusConflict, err.Error())
			return
		}
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "published"})
}

func (h *Handler) HandleRejectPublish(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req RejectPublishRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := h.service.RejectPublish(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req.Reason); err != nil {
		if errors.Is(err, ErrNotPendingApproval) {
			utils.ErrorJSON(w, http.StatusConflict, err.Error())
			return
		}
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "draft"})
}
