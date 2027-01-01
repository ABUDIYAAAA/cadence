package canvasflow

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

type FormViewer struct {
	ID        string    `json:"id"`
	FormID    string    `json:"form_id"`
	UserID    string    `json:"user_id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	AddedBy   *string   `json:"added_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type AddFormViewersRequest struct {
	UserID  string   `json:"user_id,omitempty"`
	UserIDs []string `json:"user_ids,omitempty"`
}

// --- Repository ---

func (r *Repository) IsFormViewer(ctx context.Context, formID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM canvasflow_form_viewers
			WHERE form_id = $1::uuid AND user_id = $2::uuid
		)
	`, formID, userID).Scan(&ok)
	return ok, err
}

func (r *Repository) ListFormViewers(ctx context.Context, formID string) ([]FormViewer, error) {
	rows, err := r.db.Query(ctx, `
		SELECT v.id::text, v.form_id::text, v.user_id::text,
		       COALESCE(u.name, ''), COALESCE(u.email, ''),
		       v.added_by::text, v.created_at
		FROM canvasflow_form_viewers v
		JOIN users u ON u.id = v.user_id
		WHERE v.form_id = $1::uuid
		ORDER BY v.created_at ASC
	`, formID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]FormViewer, 0)
	for rows.Next() {
		var fv FormViewer
		if err := rows.Scan(&fv.ID, &fv.FormID, &fv.UserID, &fv.Name, &fv.Email, &fv.AddedBy, &fv.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, fv)
	}
	return out, rows.Err()
}

func (r *Repository) AddFormViewers(ctx context.Context, festID, formID string, userIDs []string, actorID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, uid := range userIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO canvasflow_form_viewers (fest_id, form_id, user_id, added_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
			ON CONFLICT (form_id, user_id) DO NOTHING
		`, festID, formID, uid, actorID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) RemoveFormViewer(ctx context.Context, formID, userID string) error {
	_, err := r.db.Exec(ctx, `
		DELETE FROM canvasflow_form_viewers
		WHERE form_id = $1::uuid AND user_id = $2::uuid
	`, formID, userID)
	return err
}

func (r *Repository) ListFormsByViewer(ctx context.Context, festID, userID string, eventID *string) ([]Form, error) {
	q := `
		SELECT f.id::text, f.fest_id::text, f.event_id::text, f.connection_id::text, f.remote_form_id,
		       f.title, f.builder_url, f.purpose, f.access_mode, f.is_active, f.deadline,
		       f.schema_json, f.schema_synced_at, f.auto_sync_action, f.field_mappings_json,
		       f.created_by::text, f.created_at, f.updated_at
		FROM canvasflow_forms f
		JOIN canvasflow_form_viewers v ON v.form_id = f.id
		WHERE f.fest_id = $1::uuid AND v.user_id = $2::uuid
	`
	args := []any{festID, userID}
	if eventID != nil && strings.TrimSpace(*eventID) != "" {
		q += ` AND f.event_id = $3::uuid`
		args = append(args, strings.TrimSpace(*eventID))
	}
	q += ` ORDER BY f.created_at DESC`

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Form, 0)
	for rows.Next() {
		var f Form
		var fmRaw []byte
		if err := rows.Scan(
			&f.ID, &f.FestID, &f.EventID, &f.ConnectionID, &f.RemoteFormID,
			&f.Title, &f.BuilderURL, &f.Purpose, &f.AccessMode, &f.IsActive, &f.Deadline,
			&f.SchemaJSON, &f.SchemaSyncedAt, &f.AutoSyncAction, &fmRaw,
			&f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if len(fmRaw) > 0 {
			_ = json.Unmarshal(fmRaw, &f.FieldMappings)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// --- Service ---

func (s *Service) ListFormViewers(ctx context.Context, festSlug, formID, userID string) ([]FormViewer, error) {
	_, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, userID, fests.PermFestFormsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListFormViewers(ctx, form.ID)
}

func (s *Service) AddFormViewers(ctx context.Context, festSlug, formID, actorID string, req AddFormViewersRequest) ([]FormViewer, error) {
	fest, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, actorID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var ids []string
	if u := strings.TrimSpace(req.UserID); u != "" {
		seen[u] = true
		ids = append(ids, u)
	}
	for _, raw := range req.UserIDs {
		u := strings.TrimSpace(raw)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		ids = append(ids, u)
	}
	if len(ids) == 0 {
		return nil, ErrForbidden
	}
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return nil, ErrForbidden
		}
	}
	// Verify every viewer user_id is an active member of this fest (or the fest owner).
	var validCount int
	if err := s.repo.db.QueryRow(ctx, `
		SELECT COUNT(DISTINCT u_id) FROM (
			SELECT user_id::text AS u_id
			FROM fest_members
			WHERE fest_id = $1::uuid AND user_id = ANY($2::uuid[])
			UNION
			SELECT owner_id::text AS u_id
			FROM fests
			WHERE id = $1::uuid AND owner_id = ANY($2::uuid[])
		) v
	`, fest.ID, ids).Scan(&validCount); err != nil {
		return nil, err
	}
	if validCount != len(ids) {
		return nil, ErrForbidden
	}
	if err := s.repo.AddFormViewers(ctx, fest.ID, form.ID, ids, actorID); err != nil {
		return nil, err
	}
	return s.repo.ListFormViewers(ctx, form.ID)
}

func (s *Service) RemoveFormViewer(ctx context.Context, festSlug, formID, targetUserID, actorID string) error {
	_, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, actorID, fests.PermFestFormsManage)
	if err != nil {
		return err
	}
	trimmedTarget := strings.TrimSpace(targetUserID)
	if _, err := uuid.Parse(trimmedTarget); err != nil {
		return ErrForbidden
	}
	return s.repo.RemoveFormViewer(ctx, form.ID, trimmedTarget)
}

// --- Handlers ---

func (h *Handler) HandleListFormViewers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	viewers, err := h.service.ListFormViewers(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "formId"), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"viewers": viewers})
}

func (h *Handler) HandleAddFormViewers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AddFormViewersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid request body")
		return
	}
	viewers, err := h.service.AddFormViewers(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "formId"), userID, req)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"viewers": viewers})
}

func (h *Handler) HandleRemoveFormViewer(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := h.service.RemoveFormViewer(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "formId"), chi.URLParam(r, "userId"), userID); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
