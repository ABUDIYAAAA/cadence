package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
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
	ErrTimelineItemNotFound      = errors.New("timeline item not found")
	ErrInvalidTimelineTitle      = errors.New("timeline item title must be between 2 and 200 characters")
	ErrInvalidTimelineTimes      = errors.New("timeline item start_time is required and end_time must be on or after start_time")
	ErrTimelineOutsideEventTimes = errors.New("timeline items must fall within the parent event's start_time and end_time")
)

// --- DTOs ---

type CreateTimelineItemRequest struct {
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Venue       string     `json:"venue,omitempty"`
	StartTime   time.Time  `json:"start_time"`
	EndTime     *time.Time `json:"end_time,omitempty"`
	SortOrder   int        `json:"sort_order,omitempty"`
}

type UpdateTimelineItemRequest struct {
	Title       *string    `json:"title,omitempty"`
	Description *string    `json:"description,omitempty"`
	Venue       *string    `json:"venue,omitempty"`
	StartTime   *time.Time `json:"start_time,omitempty"`
	EndTime     *time.Time `json:"end_time,omitempty"`
	SortOrder   *int       `json:"sort_order,omitempty"`
	HasEndTime  bool       `json:"-"`
}

type UpdateTimelineVisibilityRequest struct {
	TimelinePublic bool `json:"timeline_public"`
}

type TimelineItemResponse struct {
	ID          string     `json:"id"`
	EventID     string     `json:"event_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Venue       string     `json:"venue"`
	StartTime   time.Time  `json:"start_time"`
	EndTime     *time.Time `json:"end_time"`
	SortOrder   int        `json:"sort_order"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type EventTimelineResponse struct {
	TimelinePublic bool                   `json:"timeline_public"`
	Items          []TimelineItemResponse `json:"items"`
}

// --- Repository ---

func (r *Repository) ListTimelineItems(ctx context.Context, eventID string) ([]TimelineItem, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, event_id, title, description, venue, start_time, end_time, sort_order, created_at, updated_at
		FROM event_timeline_items
		WHERE event_id = $1
		ORDER BY start_time ASC, sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list timeline items: %w", err)
	}
	defer rows.Close()

	out := make([]TimelineItem, 0)
	for rows.Next() {
		var item TimelineItem
		if err := rows.Scan(&item.ID, &item.EventID, &item.Title, &item.Description, &item.Venue, &item.StartTime, &item.EndTime, &item.SortOrder, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan timeline item: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) CreateTimelineItem(ctx context.Context, fest *fests.Fest, ev *Event, item TimelineItem) (*TimelineItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create timeline item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := validateLiveEventBoundsForTimelineTx(ctx, tx, ev.ID, item.StartTime, item.EndTime); err != nil {
		return nil, err
	}

	var out TimelineItem
	err = tx.QueryRow(ctx, `
		INSERT INTO event_timeline_items (event_id, title, description, venue, start_time, end_time, sort_order)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, event_id, title, description, venue, start_time, end_time, sort_order, created_at, updated_at
	`, ev.ID, item.Title, item.Description, item.Venue, item.StartTime, item.EndTime, item.SortOrder).Scan(
		&out.ID, &out.EventID, &out.Title, &out.Description, &out.Venue, &out.StartTime, &out.EndTime, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert timeline item: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventTimelineChanged,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Added timeline item %s to event %s", out.Title, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      out.Title,
				ItemID:    out.ID,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record timeline create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create timeline item tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) UpdateTimelineItem(ctx context.Context, fest *fests.Fest, ev *Event, itemID string, req UpdateTimelineItemRequest) (*TimelineItem, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update timeline item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent event FOR SHARE first (canonical hierarchy: fests -> events -> event_timeline_items).
	var evStart, evEnd time.Time
	if err := tx.QueryRow(ctx, `SELECT start_time, end_time FROM events WHERE id = $1 FOR SHARE`, ev.ID).Scan(&evStart, &evEnd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventNotFound
		}
		return nil, fmt.Errorf("lock event for timeline update: %w", err)
	}

	var cur TimelineItem
	err = tx.QueryRow(ctx, `
		SELECT id, event_id, title, description, venue, start_time, end_time, sort_order, created_at, updated_at
		FROM event_timeline_items
		WHERE id = $1 AND event_id = $2
		FOR UPDATE
	`, itemID, ev.ID).Scan(
		&cur.ID, &cur.EventID, &cur.Title, &cur.Description, &cur.Venue, &cur.StartTime, &cur.EndTime, &cur.SortOrder, &cur.CreatedAt, &cur.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTimelineItemNotFound
		}
		return nil, fmt.Errorf("lock timeline item: %w", err)
	}

	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if len(trimmed) < 2 || len(trimmed) > 200 {
			return nil, ErrInvalidTimelineTitle
		}
		cur.Title = trimmed
	}
	if req.Description != nil {
		cur.Description = *req.Description
	}
	if req.Venue != nil {
		cur.Venue = strings.TrimSpace(*req.Venue)
	}
	if req.StartTime != nil {
		cur.StartTime = *req.StartTime
	}
	if req.HasEndTime {
		cur.EndTime = req.EndTime
	}
	if req.SortOrder != nil {
		cur.SortOrder = *req.SortOrder
	}

	if err := validateTimelineTimes(cur.StartTime, cur.EndTime, evStart, evEnd); err != nil {
		return nil, err
	}

	var out TimelineItem
	err = tx.QueryRow(ctx, `
		UPDATE event_timeline_items
		SET title = $3, description = $4, venue = $5, start_time = $6, end_time = $7, sort_order = $8, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, title, description, venue, start_time, end_time, sort_order, created_at, updated_at
	`, itemID, ev.ID, cur.Title, cur.Description, cur.Venue, cur.StartTime, cur.EndTime, cur.SortOrder).Scan(
		&out.ID, &out.EventID, &out.Title, &out.Description, &out.Venue, &out.StartTime, &out.EndTime, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("update timeline item: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventTimelineChanged,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Updated timeline item %s in event %s", out.Title, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      out.Title,
				ItemID:    out.ID,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record timeline update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update timeline item tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) DeleteTimelineItem(ctx context.Context, fest *fests.Fest, ev *Event, itemID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete timeline item tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var title string
	err = tx.QueryRow(ctx, `
		DELETE FROM event_timeline_items
		WHERE id = $1 AND event_id = $2
		RETURNING title
	`, itemID, ev.ID).Scan(&title)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTimelineItemNotFound
		}
		return fmt.Errorf("delete timeline item: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventTimelineChanged,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Deleted timeline item %s from event %s", title, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      title,
				ItemID:    itemID,
			},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return fmt.Errorf("record timeline delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete timeline item tx: %w", err)
	}
	return nil
}

func (r *Repository) UpdateTimelineVisibility(ctx context.Context, fest *fests.Fest, ev *Event, public bool) (bool, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin update timeline visibility tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out bool
	err = tx.QueryRow(ctx, `
		UPDATE events
		SET timeline_public = $3, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING timeline_public
	`, ev.ID, fest.ID, public).Scan(&out)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrEventNotFound
		}
		return false, fmt.Errorf("update timeline visibility: %w", err)
	}

	if r.auditor != nil {
		state := "private"
		if out {
			state = "public"
		}
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventTimelineChanged,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Set timeline visibility to %s for event %s", state, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      ev.Name,
				Status:    state,
			},
		)
		if err != nil {
			return false, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return false, fmt.Errorf("record timeline visibility audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit update timeline visibility tx: %w", err)
	}
	return out, nil
}

// IsEventOrganiserForLink reports whether userID is an Event Organiser for a task linked to
// either an "event" (linkedID = eventID) or a "timeline_item" (linkedID = timelineItemID).
func (r *Repository) IsEventOrganiserForLink(ctx context.Context, festID, linkedType, linkedID, userID string) (bool, error) {
	if festID == "" || linkedID == "" || userID == "" {
		return false, nil
	}
	switch strings.ToLower(strings.TrimSpace(linkedType)) {
	case "event":
		return r.IsEventOrganiser(ctx, festID, linkedID, userID)
	case "timeline_item":
		var ok bool
		err := r.db.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1
				FROM event_timeline_items ti
				JOIN events e ON e.id = ti.event_id
				JOIN event_organisers eo ON eo.event_id = e.id
				JOIN fest_members fm ON fm.id = eo.member_id
				WHERE ti.id = $1::uuid
				  AND e.fest_id = $2::uuid
				  AND fm.fest_id = $2::uuid
				  AND fm.user_id = $3::uuid
			)
		`, linkedID, festID, userID).Scan(&ok)
		if err != nil {
			return false, fmt.Errorf("check event organiser for timeline item: %w", err)
		}
		return ok, nil
	default:
		return false, nil
	}
}

func validateLiveEventBoundsForTimelineTx(ctx context.Context, tx pgx.Tx, eventID string, start time.Time, end *time.Time) error {
	var evStart, evEnd time.Time
	if err := tx.QueryRow(ctx, `SELECT start_time, end_time FROM events WHERE id = $1 FOR SHARE`, eventID).Scan(&evStart, &evEnd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEventNotFound
		}
		return fmt.Errorf("lock event for timeline bounds: %w", err)
	}
	return validateTimelineTimes(start, end, evStart, evEnd)
}

func validateTimelineTimes(start time.Time, end *time.Time, evStart, evEnd time.Time) error {
	if start.IsZero() {
		return ErrInvalidTimelineTimes
	}
	if end != nil && end.Before(start) {
		return ErrInvalidTimelineTimes
	}
	if start.Before(evStart) || start.After(evEnd) {
		return ErrTimelineOutsideEventTimes
	}
	if end != nil && end.After(evEnd) {
		return ErrTimelineOutsideEventTimes
	}
	return nil
}

// --- Service ---

// IsEventOrganiserForLink is the cross-module seam wired into tasks.Service so Event Organisers
// can manage tasks attached directly to their event OR to any timeline step inside their event.
func (s *Service) IsEventOrganiserForLink(ctx context.Context, festID, linkedType, linkedID, userID string) (bool, error) {
	return s.repo.IsEventOrganiserForLink(ctx, festID, linkedType, linkedID, userID)
}

func (s *Service) GetEventTimeline(ctx context.Context, festSlug, eventSlug, userID, userEmail string) (bool, []TimelineItem, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return false, nil, err
	}

	canAlwaysRead := access != nil && access.HasPermission(fests.PermFestEventsRead) && fests.CanViewFest(fest, access)
	if !canAlwaysRead && !ev.TimelinePublic {
		isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID)
		if err != nil {
			return false, nil, err
		}
		if !isEvOrg {
			return false, nil, ErrForbidden
		}
	}

	items, err := s.repo.ListTimelineItems(ctx, ev.ID)
	if err != nil {
		return false, nil, err
	}
	return ev.TimelinePublic, items, nil
}

func (s *Service) CreateTimelineItem(ctx context.Context, festSlug, eventSlug, userID string, req CreateTimelineItemRequest) (*TimelineItem, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidTimelineTitle
	}
	if err := validateTimelineTimes(req.StartTime, req.EndTime, ev.StartTime, ev.EndTime); err != nil {
		return nil, err
	}
	return s.repo.CreateTimelineItem(ctx, fest, ev, TimelineItem{
		EventID:     ev.ID,
		Title:       title,
		Description: req.Description,
		Venue:       strings.TrimSpace(req.Venue),
		StartTime:   req.StartTime,
		EndTime:     req.EndTime,
		SortOrder:   req.SortOrder,
	})
}

func (s *Service) UpdateTimelineItem(ctx context.Context, festSlug, eventSlug, itemID, userID string, req UpdateTimelineItemRequest) (*TimelineItem, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	return s.repo.UpdateTimelineItem(ctx, fest, ev, itemID, req)
}

func (s *Service) DeleteTimelineItem(ctx context.Context, festSlug, eventSlug, itemID, userID string) error {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	return s.repo.DeleteTimelineItem(ctx, fest, ev, itemID)
}

func (s *Service) UpdateTimelineVisibility(ctx context.Context, festSlug, eventSlug, userID string, public bool) (bool, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return false, err
	}
	return s.repo.UpdateTimelineVisibility(ctx, fest, ev, public)
}

// --- Handlers ---

func (h *Handler) HandleGetEventTimeline(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	public, items, err := h.service.GetEventTimeline(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]TimelineItemResponse, 0, len(items))
	for _, item := range items {
		out = append(out, toTimelineItemResponse(item))
	}
	utils.JSON(w, http.StatusOK, EventTimelineResponse{
		TimelinePublic: public,
		Items:          out,
	})
}

func (h *Handler) HandleCreateTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateTimelineItemRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	item, err := h.service.CreateTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toTimelineItemResponse(*item))
}

func (h *Handler) HandleUpdateTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid timeline item id")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateTimelineItemRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasEndTime = raw["end_time"]
	}
	item, err := h.service.UpdateTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), itemID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toTimelineItemResponse(*item))
}

func (h *Handler) HandleDeleteTimelineItem(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	itemID := chi.URLParam(r, "itemId")
	if _, err := uuid.Parse(itemID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid timeline item id")
		return
	}
	if err := h.service.DeleteTimelineItem(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), itemID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "timeline item deleted"})
}

func (h *Handler) HandleUpdateTimelineVisibility(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req UpdateTimelineVisibilityRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	public, err := h.service.UpdateTimelineVisibility(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req.TimelinePublic)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]bool{"timeline_public": public})
}

func toTimelineItemResponse(item TimelineItem) TimelineItemResponse {
	return TimelineItemResponse{
		ID:          item.ID,
		EventID:     item.EventID,
		Title:       item.Title,
		Description: item.Description,
		Venue:       item.Venue,
		StartTime:   item.StartTime,
		EndTime:     item.EndTime,
		SortOrder:   item.SortOrder,
		CreatedAt:   item.CreatedAt,
		UpdatedAt:   item.UpdatedAt,
	}
}
