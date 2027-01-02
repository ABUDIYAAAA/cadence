package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrEventOrganiserNotFound = errors.New("event organiser not found")
	ErrInvalidEventOrganiser  = errors.New("event organiser must be a member of this fest")
)

type EventOrganiser struct {
	MemberID  string
	UserID    *string
	Email     string
	Name      *string
	AddedBy   *string
	CreatedAt time.Time
}

type AddEventOrganiserRequest struct {
	MemberID string `json:"member_id"`
}

type EventOrganiserResponse struct {
	MemberID  string    `json:"member_id"`
	UserID    *string   `json:"user_id,omitempty"`
	Email     string    `json:"email"`
	Name      *string   `json:"name,omitempty"`
	AddedBy   *string   `json:"added_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type EventOrganisersResponse struct {
	Organisers []EventOrganiserResponse `json:"organisers"`
}

// --- Repository ---

func (r *Repository) IsEventOrganiser(ctx context.Context, festID, eventID, userID string) (bool, error) {
	if festID == "" || eventID == "" || userID == "" {
		return false, nil
	}
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM event_organisers eo
			JOIN events e ON e.id = eo.event_id
			JOIN fest_members fm ON fm.id = eo.member_id
			WHERE eo.event_id = $1::uuid
			  AND e.fest_id = $2::uuid
			  AND fm.fest_id = $2::uuid
			  AND fm.user_id = $3::uuid
		) OR EXISTS (
			SELECT 1
			FROM events e
			JOIN fest_department_members dm ON dm.department_id = e.department_id AND dm.is_head = TRUE
			JOIN fest_members fm ON fm.id = dm.member_id
			WHERE e.id = $1::uuid
			  AND e.fest_id = $2::uuid
			  AND e.department_id IS NOT NULL
			  AND fm.fest_id = $2::uuid
			  AND fm.user_id = $3::uuid
		)
	`, eventID, festID, userID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check event organiser: %w", err)
	}
	return ok, nil
}

func (r *Repository) ListEventOrganisers(ctx context.Context, eventID string) ([]EventOrganiser, error) {
	rows, err := r.db.Query(ctx, `
		SELECT eo.member_id, fm.user_id, fm.email, COALESCE(u.name, fm.invited_name), eo.added_by, eo.created_at
		FROM event_organisers eo
		JOIN fest_members fm ON fm.id = eo.member_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE eo.event_id = $1
		ORDER BY eo.created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event organisers: %w", err)
	}
	defer rows.Close()

	out := make([]EventOrganiser, 0)
	for rows.Next() {
		var o EventOrganiser
		if err := rows.Scan(&o.MemberID, &o.UserID, &o.Email, &o.Name, &o.AddedBy, &o.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event organiser: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (r *Repository) AddEventOrganiser(ctx context.Context, fest *fests.Fest, ev *Event, memberID, addedBy string) (*EventOrganiser, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin add event organiser tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		userID *string
		email  string
		name   *string
	)
	err = tx.QueryRow(ctx, `
		SELECT fm.user_id, fm.email, COALESCE(u.name, fm.invited_name)
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.id = $1 AND fm.fest_id = $2
	`, memberID, fest.ID).Scan(&userID, &email, &name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidEventOrganiser
		}
		return nil, fmt.Errorf("lookup fest member for event organiser: %w", err)
	}

	var (
		createdAt time.Time
		storedBy  *string
	)
	err = tx.QueryRow(ctx, `
		INSERT INTO event_organisers (event_id, member_id, added_by)
		VALUES ($1, $2, $3)
		ON CONFLICT (event_id, member_id) DO UPDATE
		SET event_id = EXCLUDED.event_id
		RETURNING added_by, created_at
	`, ev.ID, memberID, addedBy).Scan(&storedBy, &createdAt)
	if err != nil {
		return nil, fmt.Errorf("insert event organiser: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventOrganiserAdded,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Added %s as event organiser for %s", email, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      ev.Name,
				MemberID:  memberID,
				Email:     email,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record event organiser add audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit add event organiser tx: %w", err)
	}
	return &EventOrganiser{
		MemberID:  memberID,
		UserID:    userID,
		Email:     email,
		Name:      name,
		AddedBy:   storedBy,
		CreatedAt: createdAt,
	}, nil
}

func (r *Repository) RemoveEventOrganiser(ctx context.Context, fest *fests.Fest, ev *Event, memberID string) (*string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin remove event organiser tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var email string
	var userID *string
	err = tx.QueryRow(ctx, `
		DELETE FROM event_organisers eo
		USING fest_members fm
		WHERE eo.event_id = $1 AND eo.member_id = $2 AND fm.id = eo.member_id
		RETURNING fm.email, fm.user_id::text
	`, ev.ID, memberID).Scan(&email, &userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventOrganiserNotFound
		}
		return nil, fmt.Errorf("delete event organiser: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventOrganiserRemoved,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Removed %s as event organiser for %s", email, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      ev.Name,
				MemberID:  memberID,
				Email:     email,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record event organiser remove audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit remove event organiser tx: %w", err)
	}
	return userID, nil
}

// --- Service ---

// IsEventOrganiser is the narrow cross-module seam used by tasks (and future linked modules)
// to grant full event-scoped access to event organisers.
func (s *Service) IsEventOrganiser(ctx context.Context, festID, eventID, userID string) (bool, error) {
	return s.repo.IsEventOrganiser(ctx, festID, eventID, userID)
}

// authorizeEventManager resolves the fest and event and grants access if userID either holds
// the fest-level permission festPerm OR is explicitly an Event Organiser for this event.
func (s *Service) authorizeEventManager(ctx context.Context, festSlug, eventSlug, userID, festPerm string) (*fests.Fest, *Event, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, mapFestErr(err)
	}
	if access == nil || !fests.CanViewFest(fest, access) {
		return nil, nil, ErrForbidden
	}

	hasFestPerm := access.HasPermission(festPerm)
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), true)
	if err != nil {
		return nil, nil, err
	}
	if hasFestPerm {
		return fest, ev, nil
	}

	isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID)
	if err != nil {
		return nil, nil, err
	}
	if !isEvOrg {
		return nil, nil, ErrForbidden
	}
	return fest, ev, nil
}

func (s *Service) ListEventOrganisers(ctx context.Context, festSlug, eventSlug, userID string) ([]EventOrganiser, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListEventOrganisers(ctx, ev.ID)
}

// AddEventOrganiser is strictly gated by fest-level fest.events.update (event organisers cannot self-delegate).
func (s *Service) AddEventOrganiser(ctx context.Context, festSlug, eventSlug, callerID, memberID string) (*EventOrganiser, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, callerID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), false)
	if err != nil {
		return nil, err
	}
	org, err := s.repo.AddEventOrganiser(ctx, fest, ev, memberID, callerID)
	if err != nil {
		return nil, err
	}
	if s.onAccessChanged != nil && org != nil && org.UserID != nil && *org.UserID != "" {
		s.onAccessChanged(ctx, ev.ID, *org.UserID)
	}
	return org, nil
}

// RemoveEventOrganiser is strictly gated by fest-level fest.events.update (event organisers cannot remove others).
func (s *Service) RemoveEventOrganiser(ctx context.Context, festSlug, eventSlug, callerID, memberID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, callerID, fests.PermFestEventsUpdate)
	if err != nil {
		return mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), false)
	if err != nil {
		return err
	}
	removedUserID, err := s.repo.RemoveEventOrganiser(ctx, fest, ev, memberID)
	if err != nil {
		return err
	}
	if s.onAccessChanged != nil && removedUserID != nil && *removedUserID != "" {
		s.onAccessChanged(ctx, ev.ID, *removedUserID)
	}
	return nil
}

// --- Handlers ---

func (h *Handler) HandleListEventOrganisers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	orgs, err := h.service.ListEventOrganisers(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]EventOrganiserResponse, 0, len(orgs))
	for _, o := range orgs {
		out = append(out, toEventOrganiserResponse(o))
	}
	utils.JSON(w, http.StatusOK, EventOrganisersResponse{Organisers: out})
}

func (h *Handler) HandleAddEventOrganiser(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AddEventOrganiserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if _, err := uuid.Parse(req.MemberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member_id")
		return
	}
	org, err := h.service.AddEventOrganiser(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req.MemberID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toEventOrganiserResponse(*org))
}

func (h *Handler) HandleRemoveEventOrganiser(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	memberID := chi.URLParam(r, "memberId")
	if _, err := uuid.Parse(memberID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid member id")
		return
	}
	if err := h.service.RemoveEventOrganiser(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, memberID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event organiser removed"})
}

func toEventOrganiserResponse(o EventOrganiser) EventOrganiserResponse {
	return EventOrganiserResponse{
		MemberID:  o.MemberID,
		UserID:    o.UserID,
		Email:     o.Email,
		Name:      o.Name,
		AddedBy:   o.AddedBy,
		CreatedAt: o.CreatedAt,
	}
}
