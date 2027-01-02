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
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	AnnouncementStatusDraft           = "draft"
	AnnouncementStatusPendingApproval = "pending_approval"
	AnnouncementStatusPublished       = "published"
	AnnouncementStatusRejected        = "rejected"
)

var (
	ErrAnnouncementNotFound      = errors.New("event announcement not found")
	ErrAnnouncementNotPending    = errors.New("announcement is not pending approval")
	ErrInvalidAnnouncementTitle  = errors.New("announcement title must be between 2 and 200 characters")
	ErrInvalidAnnouncementCat    = errors.New("invalid announcement category")
	ErrInvalidTimelineItemRef    = errors.New("timeline_item_id does not belong to this event")
	allowedAnnouncementCategories = map[string]struct{}{
		"general":           {},
		"problem_statement": {},
		"schedule_change":   {},
		"rules_update":      {},
		"results":           {},
		"deadline":          {},
	}
)

// AnnouncementNotifier is wired in bootstrap to fan out published event announcements
// to all confirmed participants (solo + team members) without events importing notifications.
type AnnouncementNotifier func(ctx context.Context, fest *fests.Fest, ev *Event, a *Announcement, participantUserIDs []string)

type AnnouncementAttachment struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Announcement struct {
	ID              string                   `json:"id"`
	FestID          string                   `json:"fest_id"`
	EventID         string                   `json:"event_id"`
	EventSlug       string                   `json:"event_slug,omitempty"`
	EventName       string                   `json:"event_name,omitempty"`
	TimelineItemID  *string                  `json:"timeline_item_id,omitempty"`
	Title           string                   `json:"title"`
	Body            string                   `json:"body"`
	Category        string                   `json:"category"`
	Attachments     []AnnouncementAttachment `json:"attachments"`
	Status          string                   `json:"status"`
	CreatedBy       *string                  `json:"created_by,omitempty"`
	RequestedAt     *time.Time               `json:"requested_at,omitempty"`
	ApprovedBy      *string                  `json:"approved_by,omitempty"`
	ApprovedAt      *time.Time               `json:"approved_at,omitempty"`
	PublishAt       *time.Time               `json:"publish_at,omitempty"`
	PublishedAt     *time.Time               `json:"published_at,omitempty"`
	RejectionReason *string                  `json:"rejection_reason,omitempty"`
	NotifiedAt      *time.Time               `json:"notified_at,omitempty"`
	CreatedAt       time.Time                `json:"created_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

type CreateAnnouncementRequest struct {
	Title          string                   `json:"title"`
	Body           string                   `json:"body"`
	Category       string                   `json:"category,omitempty"`
	TimelineItemID *string                  `json:"timeline_item_id,omitempty"`
	Attachments    []AnnouncementAttachment `json:"attachments,omitempty"`
	Publish        bool                     `json:"publish,omitempty"`
	PublishAt      *time.Time               `json:"publish_at,omitempty"`
}

type UpdateAnnouncementRequest struct {
	Title          *string                   `json:"title,omitempty"`
	Body           *string                   `json:"body,omitempty"`
	Category       *string                   `json:"category,omitempty"`
	TimelineItemID *string                   `json:"timeline_item_id,omitempty"`
	Attachments    *[]AnnouncementAttachment `json:"attachments,omitempty"`
	Publish        bool                      `json:"publish,omitempty"`
	PublishAt      *time.Time                `json:"publish_at,omitempty"`
}

type RejectAnnouncementRequest struct {
	Reason string `json:"reason,omitempty"`
}

// --- Repository ---

func (r *Repository) ListEventAnnouncements(ctx context.Context, eventID string, publishedOnly bool) ([]Announcement, error) {
	q := `
		SELECT a.id::text, a.fest_id::text, a.event_id::text, e.slug, e.name, a.timeline_item_id::text,
		       a.title, a.body, a.category, a.attachments_json, a.status,
		       a.created_by::text, a.requested_at, a.approved_by::text, a.approved_at,
		       a.published_at, a.publish_at, a.rejection_reason, a.notified_at, a.created_at, a.updated_at
		FROM event_announcements a
		JOIN events e ON e.id = a.event_id
		WHERE a.event_id = $1::uuid
	`
	if publishedOnly {
		q += ` AND a.status = 'published'`
	}
	q += ` ORDER BY COALESCE(a.published_at, a.created_at) DESC`

	rows, err := r.db.Query(ctx, q, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event announcements: %w", err)
	}
	defer rows.Close()
	return scanAnnouncements(rows)
}

func (r *Repository) ListPendingAnnouncements(ctx context.Context, festID string) ([]Announcement, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.id::text, a.fest_id::text, a.event_id::text, e.slug, e.name, a.timeline_item_id::text,
		       a.title, a.body, a.category, a.attachments_json, a.status,
		       a.created_by::text, a.requested_at, a.approved_by::text, a.approved_at,
		       a.published_at, a.publish_at, a.rejection_reason, a.notified_at, a.created_at, a.updated_at
		FROM event_announcements a
		JOIN events e ON e.id = a.event_id
		WHERE a.fest_id = $1::uuid AND a.status = 'pending_approval'
		ORDER BY a.requested_at ASC NULLS LAST, a.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending announcements: %w", err)
	}
	defer rows.Close()
	return scanAnnouncements(rows)
}

func (r *Repository) GetAnnouncementByID(ctx context.Context, eventID, announcementID string) (*Announcement, error) {
	var a Announcement
	var rawAtt []byte
	err := r.db.QueryRow(ctx, `
		SELECT a.id::text, a.fest_id::text, a.event_id::text, e.slug, e.name, a.timeline_item_id::text,
		       a.title, a.body, a.category, a.attachments_json, a.status,
		       a.created_by::text, a.requested_at, a.approved_by::text, a.approved_at,
		       a.published_at, a.publish_at, a.rejection_reason, a.notified_at, a.created_at, a.updated_at
		FROM event_announcements a
		JOIN events e ON e.id = a.event_id
		WHERE a.event_id = $1::uuid AND a.id = $2::uuid
	`, eventID, announcementID).Scan(
		&a.ID, &a.FestID, &a.EventID, &a.EventSlug, &a.EventName, &a.TimelineItemID,
		&a.Title, &a.Body, &a.Category, &rawAtt, &a.Status,
		&a.CreatedBy, &a.RequestedAt, &a.ApprovedBy, &a.ApprovedAt,
		&a.PublishedAt, &a.PublishAt, &a.RejectionReason, &a.NotifiedAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAnnouncementNotFound
		}
		return nil, fmt.Errorf("get announcement: %w", err)
	}
	_ = json.Unmarshal(rawAtt, &a.Attachments)
	if a.Attachments == nil {
		a.Attachments = []AnnouncementAttachment{}
	}
	return &a, nil
}

func (r *Repository) CreateAnnouncement(ctx context.Context, a Announcement) (*Announcement, error) {
	attRaw, err := json.Marshal(a.Attachments)
	if err != nil {
		return nil, err
	}
	var id string
	err = r.db.QueryRow(ctx, `
		INSERT INTO event_announcements (
			fest_id, event_id, timeline_item_id, title, body, category, attachments_json,
			status, created_by, requested_at, approved_by, approved_at, published_at, publish_at
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING id::text
	`, a.FestID, a.EventID, a.TimelineItemID, a.Title, a.Body, a.Category, attRaw,
		a.Status, a.CreatedBy, a.RequestedAt, a.ApprovedBy, a.ApprovedAt, a.PublishedAt, a.PublishAt,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create announcement: %w", err)
	}
	return r.GetAnnouncementByID(ctx, a.EventID, id)
}

func (r *Repository) UpdateAnnouncement(ctx context.Context, a Announcement) (*Announcement, error) {
	attRaw, err := json.Marshal(a.Attachments)
	if err != nil {
		return nil, err
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE event_announcements
		SET title = $3, body = $4, category = $5, timeline_item_id = $6, attachments_json = $7,
		    status = $8, requested_at = $9, approved_by = $10, approved_at = $11,
		    published_at = $12, publish_at = $13, rejection_reason = $14, updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, a.EventID, a.ID, a.Title, a.Body, a.Category, a.TimelineItemID, attRaw,
		a.Status, a.RequestedAt, a.ApprovedBy, a.ApprovedAt, a.PublishedAt, a.PublishAt, a.RejectionReason,
	)
	if err != nil {
		return nil, fmt.Errorf("update announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrAnnouncementNotFound
	}
	return r.GetAnnouncementByID(ctx, a.EventID, a.ID)
}

func (r *Repository) DeleteAnnouncement(ctx context.Context, eventID, announcementID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM event_announcements WHERE event_id = $1::uuid AND id = $2::uuid`, eventID, announcementID)
	if err != nil {
		return fmt.Errorf("delete announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAnnouncementNotFound
	}
	return nil
}

func (r *Repository) MarkAnnouncementNotified(ctx context.Context, id string) {
	_, _ = r.db.Exec(ctx, `UPDATE event_announcements SET notified_at = CURRENT_TIMESTAMP WHERE id = $1::uuid`, id)
}

func scanAnnouncements(rows pgx.Rows) ([]Announcement, error) {
	out := make([]Announcement, 0)
	for rows.Next() {
		var a Announcement
		var rawAtt []byte
		if err := rows.Scan(
			&a.ID, &a.FestID, &a.EventID, &a.EventSlug, &a.EventName, &a.TimelineItemID,
			&a.Title, &a.Body, &a.Category, &rawAtt, &a.Status,
			&a.CreatedBy, &a.RequestedAt, &a.ApprovedBy, &a.ApprovedAt,
			&a.PublishedAt, &a.PublishAt, &a.RejectionReason, &a.NotifiedAt, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan announcement: %w", err)
		}
		_ = json.Unmarshal(rawAtt, &a.Attachments)
		if a.Attachments == nil {
			a.Attachments = []AnnouncementAttachment{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Service ---

func validateAnnouncementCategory(raw string) (string, error) {
	cat := strings.ToLower(strings.TrimSpace(raw))
	if cat == "" {
		return "general", nil
	}
	if _, ok := allowedAnnouncementCategories[cat]; !ok {
		return "", ErrInvalidAnnouncementCat
	}
	return cat, nil
}

func normalizeAnnouncementAttachments(in []AnnouncementAttachment) ([]AnnouncementAttachment, error) {
	out := make([]AnnouncementAttachment, 0, len(in))
	for _, a := range in {
		u, err := utils.ValidateSafeURL(a.URL)
		if err != nil {
			return nil, err
		}
		if u == "" {
			continue
		}
		label := strings.TrimSpace(a.Label)
		if label == "" {
			label = u
		}
		out = append(out, AnnouncementAttachment{Label: label, URL: u})
	}
	return out, nil
}

func (r *Repository) TimelineItemBelongsToEvent(ctx context.Context, eventID, timelineItemID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_timeline_items
			WHERE id = $1::uuid AND event_id = $2::uuid
		)
	`, timelineItemID, eventID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("verify timeline item belongs to event: %w", err)
	}
	return ok, nil
}

func (s *Service) ListEventAnnouncements(ctx context.Context, festSlug, eventSlug, userID, userEmail string) ([]Announcement, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	canManage := access != nil && access.HasPermission(fests.PermFestEventsUpdate)
	if !canManage {
		if ok, _ := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID); ok {
			canManage = true
		}
	}
	return s.repo.ListEventAnnouncements(ctx, ev.ID, !canManage)
}

func (s *Service) ListPendingAnnouncements(ctx context.Context, festSlug, userID string) ([]Announcement, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return s.repo.ListPendingAnnouncements(ctx, fest.ID)
}

func (s *Service) CreateAnnouncement(ctx context.Context, festSlug, eventSlug, userID string, req CreateAnnouncementRequest) (*Announcement, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidAnnouncementTitle
	}
	cat, err := validateAnnouncementCategory(req.Category)
	if err != nil {
		return nil, err
	}

	_, _, festPermErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	isFullFestOrg := festPermErr == nil

	var timelineItemID *string
	if req.TimelineItemID != nil && strings.TrimSpace(*req.TimelineItemID) != "" {
		tid := strings.TrimSpace(*req.TimelineItemID)
		ok, err := s.repo.TimelineItemBelongsToEvent(ctx, ev.ID, tid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrInvalidTimelineItemRef
		}
		timelineItemID = &tid
	}

	attachments, err := normalizeAnnouncementAttachments(req.Attachments)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	a := Announcement{
		FestID:         fest.ID,
		EventID:        ev.ID,
		TimelineItemID: timelineItemID,
		Title:          title,
		Body:           strings.TrimSpace(req.Body),
		Category:       cat,
		Attachments:    attachments,
		Status:         AnnouncementStatusDraft,
		PublishAt:      req.PublishAt,
		CreatedBy:      &userID,
	}
	if req.PublishAt != nil && req.PublishAt.After(now) {
		if !isFullFestOrg {
			// Below full fest organiser: require approval before scheduled publishing.
			a.Status = AnnouncementStatusPendingApproval
			a.RequestedAt = &now
		}
	} else if req.Publish {
		if isFullFestOrg {
			a.Status = AnnouncementStatusPublished
			a.ApprovedBy = &userID
			a.ApprovedAt = &now
			a.PublishedAt = &now
		} else {
			// Below full fest organiser: automatically route to the approval queue.
			a.Status = AnnouncementStatusPendingApproval
			a.RequestedAt = &now
		}
	}

	created, err := s.repo.CreateAnnouncement(ctx, a)
	if err != nil {
		return nil, err
	}
	if created.Status == AnnouncementStatusPublished {
		s.notifyAnnouncementPublished(ctx, fest, ev, created)
	} else if created.Status == AnnouncementStatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, ev, "event_announcement", created.ID, created.Title, userID)
	}
	return created, nil
}

func (s *Service) UpdateAnnouncement(ctx context.Context, festSlug, eventSlug, announcementID, userID string, req UpdateAnnouncementRequest) (*Announcement, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetAnnouncementByID(ctx, ev.ID, announcementID)
	if err != nil {
		return nil, err
	}
	wasPublished := existing.Status == AnnouncementStatusPublished

	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if len(t) < 2 || len(t) > 200 {
			return nil, ErrInvalidAnnouncementTitle
		}
		existing.Title = t
	}
	if req.Body != nil {
		existing.Body = strings.TrimSpace(*req.Body)
	}
	if req.Category != nil {
		cat, err := validateAnnouncementCategory(*req.Category)
		if err != nil {
			return nil, err
		}
		existing.Category = cat
	}
	if req.TimelineItemID != nil {
		tid := strings.TrimSpace(*req.TimelineItemID)
		if tid == "" {
			existing.TimelineItemID = nil
		} else {
			ok, err := s.repo.TimelineItemBelongsToEvent(ctx, ev.ID, tid)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, ErrInvalidTimelineItemRef
			}
			existing.TimelineItemID = &tid
		}
	}
	if req.Attachments != nil {
		attachments, err := normalizeAnnouncementAttachments(*req.Attachments)
		if err != nil {
			return nil, err
		}
		existing.Attachments = attachments
	}

	if wasPublished {
		if _, _, festPermErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate); festPermErr != nil {
			// Event-only organisers editing a published announcement must re-enter the approval queue.
			now := time.Now().UTC()
			existing.Status = AnnouncementStatusPendingApproval
			existing.ApprovedBy = nil
			existing.ApprovedAt = nil
			existing.PublishedAt = nil
			existing.RequestedAt = &now
		}
	} else if req.Publish {
		_, _, festPermErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
		now := time.Now().UTC()
		if festPermErr == nil {
			existing.Status = AnnouncementStatusPublished
			existing.ApprovedBy = &userID
			existing.ApprovedAt = &now
			existing.PublishedAt = &now
			existing.RejectionReason = nil
		} else {
			existing.Status = AnnouncementStatusPendingApproval
			existing.RequestedAt = &now
			existing.RejectionReason = nil
		}
	}

	updated, err := s.repo.UpdateAnnouncement(ctx, *existing)
	if err != nil {
		return nil, err
	}
	if !wasPublished && updated.Status == AnnouncementStatusPublished {
		s.notifyAnnouncementPublished(ctx, fest, ev, updated)
	} else if updated.Status == AnnouncementStatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, ev, "event_announcement", updated.ID, updated.Title, userID)
	}
	return updated, nil
}

func (s *Service) DeleteAnnouncement(ctx context.Context, festSlug, eventSlug, announcementID, userID string) error {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	return s.repo.DeleteAnnouncement(ctx, ev.ID, announcementID)
}

func (s *Service) ApproveAnnouncement(ctx context.Context, festSlug, eventSlug, announcementID, userID string) (*Announcement, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), true)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetAnnouncementByID(ctx, ev.ID, announcementID)
	if err != nil {
		return nil, err
	}
	if existing.Status != AnnouncementStatusPendingApproval {
		return nil, ErrAnnouncementNotPending
	}
	now := time.Now().UTC()
	existing.Status = AnnouncementStatusPublished
	existing.ApprovedBy = &userID
	existing.ApprovedAt = &now
	existing.PublishedAt = &now
	existing.RejectionReason = nil

	updated, err := s.repo.UpdateAnnouncement(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.notifyAnnouncementPublished(ctx, fest, ev, updated)
	return updated, nil
}

func (s *Service) RejectAnnouncement(ctx context.Context, festSlug, eventSlug, announcementID, userID, reason string) (*Announcement, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), true)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetAnnouncementByID(ctx, ev.ID, announcementID)
	if err != nil {
		return nil, err
	}
	if existing.Status != AnnouncementStatusPendingApproval {
		return nil, ErrAnnouncementNotPending
	}
	existing.Status = AnnouncementStatusRejected
	trimmed := strings.TrimSpace(reason)
	if trimmed != "" {
		existing.RejectionReason = &trimmed
	}
	return s.repo.UpdateAnnouncement(ctx, *existing)
}

func (s *Service) notifyAnnouncementPublished(ctx context.Context, fest *fests.Fest, ev *Event, a *Announcement) {
	if s.announcementNotifier == nil {
		return
	}
	uids, err := s.repo.ListConfirmedParticipantUserIDs(ctx, ev.ID)
	if err != nil || len(uids) == 0 {
		return
	}
	s.announcementNotifier(ctx, fest, ev, a, uids)
	s.repo.MarkAnnouncementNotified(ctx, a.ID)
}

// --- Handlers ---

func (h *Handler) HandleListPendingAnnouncements(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListPendingAnnouncements(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"announcements": items})
}

func (h *Handler) HandleListEventAnnouncements(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListEventAnnouncements(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"announcements": items})
}

func (h *Handler) HandleCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateAnnouncementRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if req.TimelineItemID != nil && *req.TimelineItemID != "" {
		if _, err := uuid.Parse(*req.TimelineItemID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid timeline_item_id")
			return
		}
	}
	created, err := h.service.CreateAnnouncement(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, created)
}

func (h *Handler) HandleUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := chi.URLParam(r, "announcementId")
	if _, err := uuid.Parse(id); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid announcement id")
		return
	}
	var req UpdateAnnouncementRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	updated, err := h.service.UpdateAnnouncement(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), id, userID, req)
	if err != nil {
		writeAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := chi.URLParam(r, "announcementId")
	if _, err := uuid.Parse(id); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid announcement id")
		return
	}
	if err := h.service.DeleteAnnouncement(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), id, userID); err != nil {
		writeAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) HandleApproveAnnouncement(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := chi.URLParam(r, "announcementId")
	if _, err := uuid.Parse(id); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid announcement id")
		return
	}
	updated, err := h.service.ApproveAnnouncement(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), id, userID)
	if err != nil {
		writeAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleRejectAnnouncement(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := chi.URLParam(r, "announcementId")
	if _, err := uuid.Parse(id); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid announcement id")
		return
	}
	var req RejectAnnouncementRequest
	_ = json.NewDecoder(r.Body).Decode(&req)
	updated, err := h.service.RejectAnnouncement(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), id, userID, req.Reason)
	if err != nil {
		writeAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func writeAnnouncementErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrAnnouncementNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrAnnouncementNotPending):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidAnnouncementTitle), errors.Is(err, ErrInvalidAnnouncementCat), errors.Is(err, ErrInvalidTimelineItemRef), errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		writeServiceError(w, err)
	}
}
