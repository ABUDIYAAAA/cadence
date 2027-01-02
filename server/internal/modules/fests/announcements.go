package fests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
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
	ErrAnnouncementNotFound     = errors.New("fest announcement not found")
	ErrAnnouncementNotPending   = errors.New("announcement is not pending approval")
	ErrInvalidAnnouncementTitle = errors.New("announcement title must be between 2 and 200 characters")
	ErrInvalidAnnouncementCat   = errors.New("invalid announcement category")
	allowedAnnouncementCats     = map[string]struct{}{
		"general":         {},
		"schedule_change": {},
		"rules_update":    {},
		"results":         {},
		"deadline":        {},
		"emergency":       {},
	}
)

// AnnouncementNotifier fans out published fest announcements to matching member user IDs.
type AnnouncementNotifier func(ctx context.Context, fest *Fest, a *Announcement, memberUserIDs []string)

type AnnouncementAttachment struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Announcement struct {
	ID              string                   `json:"id"`
	FestID          string                   `json:"fest_id"`
	Title           string                   `json:"title"`
	Body            string                   `json:"body"`
	Category        string                   `json:"category"`
	Attachments     []AnnouncementAttachment `json:"attachments"`
	TargetRoleIDs   []string                 `json:"target_role_ids"`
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
	Title         string                   `json:"title"`
	Body          string                   `json:"body"`
	Category      string                   `json:"category,omitempty"`
	Attachments   []AnnouncementAttachment `json:"attachments,omitempty"`
	TargetRoleIDs []string                 `json:"target_role_ids,omitempty"` // empty = entire fest
	Publish       bool                     `json:"publish,omitempty"`
	PublishAt     *time.Time               `json:"publish_at,omitempty"`
}

type UpdateAnnouncementRequest struct {
	Title         *string                   `json:"title,omitempty"`
	Body          *string                   `json:"body,omitempty"`
	Category      *string                   `json:"category,omitempty"`
	Attachments   *[]AnnouncementAttachment `json:"attachments,omitempty"`
	TargetRoleIDs *[]string                 `json:"target_role_ids,omitempty"`
	Publish       bool                      `json:"publish,omitempty"`
	PublishAt     *time.Time                `json:"publish_at,omitempty"`
}

type RejectAnnouncementRequest struct {
	Reason string `json:"reason,omitempty"`
}

// --- Repository ---

func (r *Repository) ListFestAnnouncements(ctx context.Context, festID string, publishedOnly bool) ([]Announcement, error) {
	q := `
		SELECT id::text, fest_id::text, title, body, category, attachments_json, target_role_ids::text[],
		       status, created_by::text, requested_at, approved_by::text, approved_at,
		       published_at, publish_at, rejection_reason, notified_at, created_at, updated_at
		FROM fest_announcements
		WHERE fest_id = $1::uuid
	`
	if publishedOnly {
		q += ` AND status = 'published'`
	}
	q += ` ORDER BY COALESCE(published_at, created_at) DESC`

	rows, err := r.db.Query(ctx, q, festID)
	if err != nil {
		return nil, fmt.Errorf("list fest announcements: %w", err)
	}
	defer rows.Close()
	return scanFestAnnouncements(rows)
}

func (r *Repository) ListPendingFestAnnouncements(ctx context.Context, festID string) ([]Announcement, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, fest_id::text, title, body, category, attachments_json, target_role_ids::text[],
		       status, created_by::text, requested_at, approved_by::text, approved_at,
		       published_at, publish_at, rejection_reason, notified_at, created_at, updated_at
		FROM fest_announcements
		WHERE fest_id = $1::uuid AND status = 'pending_approval'
		ORDER BY requested_at ASC NULLS LAST, created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending fest announcements: %w", err)
	}
	defer rows.Close()
	return scanFestAnnouncements(rows)
}

func (r *Repository) GetFestAnnouncementByID(ctx context.Context, festID, id string) (*Announcement, error) {
	var a Announcement
	var rawAtt []byte
	err := r.db.QueryRow(ctx, `
		SELECT id::text, fest_id::text, title, body, category, attachments_json, target_role_ids::text[],
		       status, created_by::text, requested_at, approved_by::text, approved_at,
		       published_at, publish_at, rejection_reason, notified_at, created_at, updated_at
		FROM fest_announcements
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, id).Scan(
		&a.ID, &a.FestID, &a.Title, &a.Body, &a.Category, &rawAtt, &a.TargetRoleIDs,
		&a.Status, &a.CreatedBy, &a.RequestedAt, &a.ApprovedBy, &a.ApprovedAt,
		&a.PublishedAt, &a.PublishAt, &a.RejectionReason, &a.NotifiedAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAnnouncementNotFound
		}
		return nil, fmt.Errorf("get fest announcement: %w", err)
	}
	_ = json.Unmarshal(rawAtt, &a.Attachments)
	if a.Attachments == nil {
		a.Attachments = []AnnouncementAttachment{}
	}
	if a.TargetRoleIDs == nil {
		a.TargetRoleIDs = []string{}
	}
	return &a, nil
}

func (r *Repository) CreateFestAnnouncement(ctx context.Context, a Announcement) (*Announcement, error) {
	attRaw, err := json.Marshal(a.Attachments)
	if err != nil {
		return nil, err
	}
	roles := a.TargetRoleIDs
	if roles == nil {
		roles = []string{}
	}
	var id string
	err = r.db.QueryRow(ctx, `
		INSERT INTO fest_announcements (
			fest_id, title, body, category, attachments_json, target_role_ids,
			status, created_by, requested_at, approved_by, approved_at, published_at, publish_at
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::uuid[], $7, $8, $9, $10, $11, $12, $13)
		RETURNING id::text
	`, a.FestID, a.Title, a.Body, a.Category, attRaw, roles,
		a.Status, a.CreatedBy, a.RequestedAt, a.ApprovedBy, a.ApprovedAt, a.PublishedAt, a.PublishAt,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create fest announcement: %w", err)
	}
	return r.GetFestAnnouncementByID(ctx, a.FestID, id)
}

func (r *Repository) UpdateFestAnnouncement(ctx context.Context, a Announcement) (*Announcement, error) {
	attRaw, err := json.Marshal(a.Attachments)
	if err != nil {
		return nil, err
	}
	roles := a.TargetRoleIDs
	if roles == nil {
		roles = []string{}
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE fest_announcements
		SET title = $3, body = $4, category = $5, attachments_json = $6, target_role_ids = $7::uuid[],
		    status = $8, requested_at = $9, approved_by = $10, approved_at = $11,
		    published_at = $12, publish_at = $13, rejection_reason = $14, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, a.FestID, a.ID, a.Title, a.Body, a.Category, attRaw, roles,
		a.Status, a.RequestedAt, a.ApprovedBy, a.ApprovedAt, a.PublishedAt, a.PublishAt, a.RejectionReason,
	)
	if err != nil {
		return nil, fmt.Errorf("update fest announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrAnnouncementNotFound
	}
	return r.GetFestAnnouncementByID(ctx, a.FestID, a.ID)
}

func (r *Repository) DeleteFestAnnouncement(ctx context.Context, festID, id string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM fest_announcements WHERE fest_id = $1::uuid AND id = $2::uuid`, festID, id)
	if err != nil {
		return fmt.Errorf("delete fest announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAnnouncementNotFound
	}
	return nil
}

func (r *Repository) MarkFestAnnouncementNotified(ctx context.Context, id string) {
	_, _ = r.db.Exec(ctx, `UPDATE fest_announcements SET notified_at = CURRENT_TIMESTAMP WHERE id = $1::uuid`, id)
}

func scanFestAnnouncements(rows pgx.Rows) ([]Announcement, error) {
	out := make([]Announcement, 0)
	for rows.Next() {
		var a Announcement
		var rawAtt []byte
		if err := rows.Scan(
			&a.ID, &a.FestID, &a.Title, &a.Body, &a.Category, &rawAtt, &a.TargetRoleIDs,
			&a.Status, &a.CreatedBy, &a.RequestedAt, &a.ApprovedBy, &a.ApprovedAt,
			&a.PublishedAt, &a.PublishAt, &a.RejectionReason, &a.NotifiedAt, &a.CreatedAt, &a.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan fest announcement: %w", err)
		}
		_ = json.Unmarshal(rawAtt, &a.Attachments)
		if a.Attachments == nil {
			a.Attachments = []AnnouncementAttachment{}
		}
		if a.TargetRoleIDs == nil {
			a.TargetRoleIDs = []string{}
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// --- Service ---

func validateFestAnnouncementCategory(raw string) (string, error) {
	cat := strings.ToLower(strings.TrimSpace(raw))
	if cat == "" {
		return "general", nil
	}
	if _, ok := allowedAnnouncementCats[cat]; !ok {
		return "", ErrInvalidAnnouncementCat
	}
	return cat, nil
}

func normalizeFestAttachments(in []AnnouncementAttachment) ([]AnnouncementAttachment, error) {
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

func (s *Service) canPublishFestAnnouncements(access *MemberAccess) bool {
	if access == nil {
		return false
	}
	return access.HasPermission(PermFestUpdate) || access.HasPermission(PermFestEventsUpdate)
}

func (r *Repository) listMemberGroupIDs(ctx context.Context, memberID string) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	if memberID == "" {
		return out, nil
	}
	rows, err := r.db.Query(ctx, `SELECT group_id::text FROM fest_member_groups WHERE member_id = $1::uuid`, memberID)
	if err != nil {
		return nil, fmt.Errorf("list member group ids: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var gid string
		if err := rows.Scan(&gid); err != nil {
			return nil, fmt.Errorf("scan member group id: %w", err)
		}
		out[gid] = struct{}{}
	}
	return out, rows.Err()
}

func filterAnnouncementsByRoleIDs(items []Announcement, callerRoleIDs map[string]struct{}) []Announcement {
	out := make([]Announcement, 0, len(items))
	for _, a := range items {
		if len(a.TargetRoleIDs) == 0 {
			out = append(out, a)
			continue
		}
		for _, rid := range a.TargetRoleIDs {
			if _, ok := callerRoleIDs[rid]; ok {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

func (s *Service) ListFestAnnouncements(ctx context.Context, festSlug, userID string) ([]Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil || !CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	canManage := s.canPublishFestAnnouncements(access)
	items, err := s.repo.ListFestAnnouncements(ctx, fest.ID, !canManage)
	if err != nil {
		return nil, err
	}
	if canManage || access.IsOwner {
		return items, nil
	}
	roleIDs, err := s.repo.listMemberGroupIDs(ctx, access.MemberID)
	if err != nil {
		return nil, err
	}
	return filterAnnouncementsByRoleIDs(items, roleIDs), nil
}

func (s *Service) ListPendingFestAnnouncements(ctx context.Context, festSlug, userID string) ([]Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if !CanViewFest(fest, access) || !s.canPublishFestAnnouncements(access) {
		return nil, ErrForbidden
	}
	return s.repo.ListPendingFestAnnouncements(ctx, fest.ID)
}

func (s *Service) CreateFestAnnouncement(ctx context.Context, festSlug, userID string, req CreateAnnouncementRequest) (*Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil || !CanViewFest(fest, access) || (!access.IsOwner && !access.IsOrganiser && !s.canPublishFestAnnouncements(access)) {
		return nil, ErrForbidden
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidAnnouncementTitle
	}
	cat, err := validateFestAnnouncementCategory(req.Category)
	if err != nil {
		return nil, err
	}

	attachments, err := normalizeFestAttachments(req.Attachments)
	if err != nil {
		return nil, err
	}
	for _, rid := range req.TargetRoleIDs {
		if _, err := uuid.Parse(strings.TrimSpace(rid)); err != nil {
			return nil, ErrInvalidRoleName
		}
	}

	now := time.Now().UTC()
	a := Announcement{
		FestID:        fest.ID,
		Title:         title,
		Body:          strings.TrimSpace(req.Body),
		Category:      cat,
		Attachments:   attachments,
		TargetRoleIDs: req.TargetRoleIDs,
		Status:        AnnouncementStatusDraft,
		PublishAt:     req.PublishAt,
		CreatedBy:     &userID,
	}
	if req.PublishAt != nil && req.PublishAt.After(now) {
		if !s.canPublishFestAnnouncements(access) {
			a.Status = AnnouncementStatusPendingApproval
			a.RequestedAt = &now
		}
	} else if req.Publish {
		if s.canPublishFestAnnouncements(access) {
			a.Status = AnnouncementStatusPublished
			a.ApprovedBy = &userID
			a.ApprovedAt = &now
			a.PublishedAt = &now
		} else {
			a.Status = AnnouncementStatusPendingApproval
			a.RequestedAt = &now
		}
	}

	created, err := s.repo.CreateFestAnnouncement(ctx, a)
	if err != nil {
		return nil, err
	}
	if created.Status == AnnouncementStatusPublished {
		s.notifyFestAnnouncementPublished(ctx, fest, created)
	} else if created.Status == AnnouncementStatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, "fest_announcement", created.ID, created.Title, userID)
	}
	return created, nil
}

func (s *Service) UpdateFestAnnouncement(ctx context.Context, festSlug, id, userID string, req UpdateAnnouncementRequest) (*Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if !CanViewFest(fest, access) || !s.canPublishFestAnnouncements(access) {
		return nil, ErrForbidden
	}
	existing, err := s.repo.GetFestAnnouncementByID(ctx, fest.ID, id)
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
		cat, err := validateFestAnnouncementCategory(*req.Category)
		if err != nil {
			return nil, err
		}
		existing.Category = cat
	}
	if req.Attachments != nil {
		attachments, err := normalizeFestAttachments(*req.Attachments)
		if err != nil {
			return nil, err
		}
		existing.Attachments = attachments
	}
	if req.TargetRoleIDs != nil {
		existing.TargetRoleIDs = *req.TargetRoleIDs
	}
	if req.Publish && !wasPublished {
		now := time.Now().UTC()
		existing.Status = AnnouncementStatusPublished
		existing.ApprovedBy = &userID
		existing.ApprovedAt = &now
		existing.PublishedAt = &now
		existing.RejectionReason = nil
	}

	updated, err := s.repo.UpdateFestAnnouncement(ctx, *existing)
	if err != nil {
		return nil, err
	}
	if !wasPublished && updated.Status == AnnouncementStatusPublished {
		s.notifyFestAnnouncementPublished(ctx, fest, updated)
	}
	return updated, nil
}

func (s *Service) DeleteFestAnnouncement(ctx context.Context, festSlug, id, userID string) error {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return err
	}
	if !CanViewFest(fest, access) {
		return ErrForbidden
	}
	if !s.canPublishFestAnnouncements(access) {
		// Subordinate authors may delete their own draft or rejected announcements (SYS-MED-08).
		existing, gErr := s.repo.GetFestAnnouncementByID(ctx, fest.ID, id)
		if gErr != nil {
			return gErr
		}
		if existing.CreatedBy == nil || *existing.CreatedBy != userID ||
			(existing.Status != AnnouncementStatusDraft && existing.Status != AnnouncementStatusRejected) {
			return ErrForbidden
		}
	}
	return s.repo.DeleteFestAnnouncement(ctx, fest.ID, id)
}

func (s *Service) ApproveFestAnnouncement(ctx context.Context, festSlug, id, userID string) (*Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if !CanViewFest(fest, access) || !s.canPublishFestAnnouncements(access) {
		return nil, ErrForbidden
	}
	now := time.Now().UTC()
	tag, err := s.repo.db.Exec(ctx, `
		UPDATE fest_announcements
		SET status = $3, approved_by = $4::uuid, approved_at = $5, published_at = $5,
		    rejection_reason = NULL, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid AND status = $6
	`, fest.ID, id, AnnouncementStatusPublished, userID, now, AnnouncementStatusPendingApproval)
	if err != nil {
		return nil, fmt.Errorf("approve fest announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if _, gErr := s.repo.GetFestAnnouncementByID(ctx, fest.ID, id); gErr != nil {
			return nil, gErr
		}
		return nil, ErrAnnouncementNotPending
	}
	updated, err := s.repo.GetFestAnnouncementByID(ctx, fest.ID, id)
	if err != nil {
		return nil, err
	}
	s.notifyFestAnnouncementPublished(ctx, fest, updated)
	return updated, nil
}

func (s *Service) RejectFestAnnouncement(ctx context.Context, festSlug, id, userID, reason string) (*Announcement, error) {
	fest, access, err := s.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if !CanViewFest(fest, access) || !s.canPublishFestAnnouncements(access) {
		return nil, ErrForbidden
	}
	var rejReason *string
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		rejReason = &trimmed
	}
	tag, err := s.repo.db.Exec(ctx, `
		UPDATE fest_announcements
		SET status = $3, rejection_reason = $4, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid AND status = $5
	`, fest.ID, id, AnnouncementStatusRejected, rejReason, AnnouncementStatusPendingApproval)
	if err != nil {
		return nil, fmt.Errorf("reject fest announcement: %w", err)
	}
	if tag.RowsAffected() == 0 {
		if _, gErr := s.repo.GetFestAnnouncementByID(ctx, fest.ID, id); gErr != nil {
			return nil, gErr
		}
		return nil, ErrAnnouncementNotPending
	}
	return s.repo.GetFestAnnouncementByID(ctx, fest.ID, id)
}

func (s *Service) notifyFestAnnouncementPublished(ctx context.Context, fest *Fest, a *Announcement) {
	if s.announcementNotifier == nil {
		return
	}
	var (
		uids []string
		err  error
	)
	if len(a.TargetRoleIDs) > 0 {
		uids, err = s.repo.ListRoleMemberUserIDs(ctx, fest.ID, a.TargetRoleIDs)
	} else {
		uids, err = s.repo.ListMemberUserIDs(ctx, fest.ID)
	}
	if err != nil || len(uids) == 0 {
		return
	}
	s.announcementNotifier(ctx, fest, a, uids)
	s.repo.MarkFestAnnouncementNotified(ctx, a.ID)
}

// --- Handlers ---

func (h *Handler) HandleListFestAnnouncements(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListFestAnnouncements(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"announcements": items})
}

func (h *Handler) HandleListPendingFestAnnouncements(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	items, err := h.service.ListPendingFestAnnouncements(r.Context(), chi.URLParam(r, "slug"), userID)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"announcements": items})
}

func (h *Handler) HandleCreateFestAnnouncement(w http.ResponseWriter, r *http.Request) {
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
	created, err := h.service.CreateFestAnnouncement(r.Context(), chi.URLParam(r, "slug"), userID, req)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, created)
}

func (h *Handler) HandleUpdateFestAnnouncement(w http.ResponseWriter, r *http.Request) {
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
	updated, err := h.service.UpdateFestAnnouncement(r.Context(), chi.URLParam(r, "slug"), id, userID, req)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleDeleteFestAnnouncement(w http.ResponseWriter, r *http.Request) {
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
	if err := h.service.DeleteFestAnnouncement(r.Context(), chi.URLParam(r, "slug"), id, userID); err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) HandleApproveFestAnnouncement(w http.ResponseWriter, r *http.Request) {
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
	updated, err := h.service.ApproveFestAnnouncement(r.Context(), chi.URLParam(r, "slug"), id, userID)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func (h *Handler) HandleRejectFestAnnouncement(w http.ResponseWriter, r *http.Request) {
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
	updated, err := h.service.RejectFestAnnouncement(r.Context(), chi.URLParam(r, "slug"), id, userID, req.Reason)
	if err != nil {
		writeFestAnnouncementErr(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, updated)
}

func writeFestAnnouncementErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrFestNotFound), errors.Is(err, ErrAnnouncementNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrAnnouncementNotPending):
		utils.ErrorJSON(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrInvalidAnnouncementTitle), errors.Is(err, ErrInvalidAnnouncementCat), errors.Is(err, utils.ErrInvalidURLScheme):
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
	default:
		utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
	}
}
