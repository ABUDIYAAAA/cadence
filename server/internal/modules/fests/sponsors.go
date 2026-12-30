package fests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/auth"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// --- DTOs ---

type CreateSponsorRequest struct {
	Name       string  `json:"name"`
	Title      string  `json:"title"`
	WebsiteURL *string `json:"website_url,omitempty"`
	SortOrder  int     `json:"sort_order,omitempty"`
}

type UpdateSponsorRequest struct {
	Name       *string `json:"name,omitempty"`
	Title      *string `json:"title,omitempty"`
	WebsiteURL *string `json:"website_url,omitempty"`
	SortOrder  *int    `json:"sort_order,omitempty"`
	HasWebsite bool    `json:"-"`
}

type SponsorResponse struct {
	ID         string    `json:"id"`
	FestID     string    `json:"fest_id"`
	Name       string    `json:"name"`
	Title      string    `json:"title"`
	WebsiteURL *string   `json:"website_url"`
	LogoURL    *string   `json:"logo_url"`
	LogoStatus string    `json:"logo_status"`
	SortOrder  int       `json:"sort_order"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type SponsorsResponse struct {
	Sponsors []SponsorResponse `json:"sponsors"`
	Limit    int               `json:"limit"`
	Offset   int               `json:"offset"`
}

// --- Repository ---

func (r *Repository) ListSponsors(ctx context.Context, festID string, limit, offset int) ([]Sponsor, error) {
	limit, offset = clampPage(limit, offset)
	rows, err := r.db.Query(ctx, `
		SELECT id, fest_id, name, title, website_url, logo_url, logo_key, logo_status, sort_order, created_at, updated_at
		FROM fest_sponsors
		WHERE fest_id = $1
		ORDER BY sort_order ASC, created_at ASC
		LIMIT $2 OFFSET $3
	`, festID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list fest sponsors: %w", err)
	}
	defer rows.Close()

	out := make([]Sponsor, 0)
	for rows.Next() {
		var sp Sponsor
		if err := rows.Scan(
			&sp.ID, &sp.FestID, &sp.Name, &sp.Title, &sp.WebsiteURL,
			&sp.LogoURL, &sp.LogoKey, &sp.LogoStatus, &sp.SortOrder, &sp.CreatedAt, &sp.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan fest sponsor: %w", err)
		}
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate fest sponsors: %w", err)
	}
	return out, nil
}

func (r *Repository) GetSponsorByID(ctx context.Context, festID, sponsorID string) (*Sponsor, error) {
	var sp Sponsor
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, name, title, website_url, logo_url, logo_key, logo_status, sort_order, created_at, updated_at
		FROM fest_sponsors
		WHERE id = $1 AND fest_id = $2
	`, sponsorID, festID).Scan(
		&sp.ID, &sp.FestID, &sp.Name, &sp.Title, &sp.WebsiteURL,
		&sp.LogoURL, &sp.LogoKey, &sp.LogoStatus, &sp.SortOrder, &sp.CreatedAt, &sp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSponsorNotFound
		}
		return nil, fmt.Errorf("get fest sponsor: %w", err)
	}
	return &sp, nil
}

func (r *Repository) CreateSponsor(ctx context.Context, fest *Fest, name, title string, websiteURL *string, sortOrder int) (*Sponsor, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create sponsor tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sp Sponsor
	err = tx.QueryRow(ctx, `
		INSERT INTO fest_sponsors (fest_id, name, title, website_url, sort_order)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, fest_id, name, title, website_url, logo_url, logo_key, logo_status, sort_order, created_at, updated_at
	`, fest.ID, name, title, websiteURL, sortOrder).Scan(
		&sp.ID, &sp.FestID, &sp.Name, &sp.Title, &sp.WebsiteURL,
		&sp.LogoURL, &sp.LogoKey, &sp.LogoStatus, &sp.SortOrder, &sp.CreatedAt, &sp.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert fest sponsor: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestSponsorCreated,
			pkgAudit.TargetFestSponsor,
			sp.ID,
			fmt.Sprintf("Added sponsor %s (%s) to fest %s", sp.Name, sp.Title, fest.Name),
			pkgAudit.FestSponsorMetadata{FestID: fest.ID, Slug: fest.Slug, SponsorID: sp.ID, Name: sp.Name, Title: sp.Title},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record sponsor create audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create sponsor tx: %w", err)
	}
	return &sp, nil
}

func (r *Repository) UpdateSponsor(
	ctx context.Context,
	fest *Fest,
	sponsorID string,
	name, title *string,
	hasWebsite bool, websiteURL *string,
	sortOrder *int,
) (*Sponsor, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update sponsor tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var sp Sponsor
	err = tx.QueryRow(ctx, `
		UPDATE fest_sponsors
		SET name = COALESCE($3, name),
		    title = COALESCE($4, title),
		    website_url = CASE WHEN $5 THEN $6 ELSE website_url END,
		    sort_order = COALESCE($7, sort_order),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND fest_id = $2
		RETURNING id, fest_id, name, title, website_url, logo_url, logo_key, logo_status, sort_order, created_at, updated_at
	`, sponsorID, fest.ID, name, title, hasWebsite, websiteURL, sortOrder).Scan(
		&sp.ID, &sp.FestID, &sp.Name, &sp.Title, &sp.WebsiteURL,
		&sp.LogoURL, &sp.LogoKey, &sp.LogoStatus, &sp.SortOrder, &sp.CreatedAt, &sp.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrSponsorNotFound
		}
		return nil, fmt.Errorf("update fest sponsor: %w", err)
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestSponsorUpdated,
			pkgAudit.TargetFestSponsor,
			sp.ID,
			fmt.Sprintf("Updated sponsor %s in fest %s", sp.Name, fest.Name),
			pkgAudit.FestSponsorMetadata{FestID: fest.ID, Slug: fest.Slug, SponsorID: sp.ID, Name: sp.Name, Title: sp.Title},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return nil, fmt.Errorf("record sponsor update audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update sponsor tx: %w", err)
	}
	return &sp, nil
}

func (r *Repository) DeleteSponsor(ctx context.Context, fest *Fest, sponsorID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete sponsor tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		name    string
		title   string
		logoKey *string
	)
	err = tx.QueryRow(ctx, `
		DELETE FROM fest_sponsors
		WHERE id = $1 AND fest_id = $2
		RETURNING name, title, logo_key
	`, sponsorID, fest.ID).Scan(&name, &title, &logoKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSponsorNotFound
		}
		return fmt.Errorf("delete fest sponsor: %w", err)
	}

	if r.outboxWriter != nil && logoKey != nil && *logoKey != "" {
		jobID := uuid.NewString()
		if err := r.outboxWriter.EnqueueTx(ctx, tx, jobID, media.QueueName, "media.delete_objects", media.FestLogoJob{
			JobID:      jobID,
			Kind:       media.KindDeleteObjects,
			FestID:     fest.ID,
			DeleteKeys: []string{*logoKey},
		}); err != nil {
			return fmt.Errorf("enqueue sponsor logo cleanup: %w", err)
		}
	}

	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestSponsorDeleted,
			pkgAudit.TargetFestSponsor,
			sponsorID,
			fmt.Sprintf("Deleted sponsor %s from fest %s", name, fest.Name),
			pkgAudit.FestSponsorMetadata{FestID: fest.ID, Slug: fest.Slug, SponsorID: sponsorID, Name: name, Title: title},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record sponsor delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete sponsor tx: %w", err)
	}
	return nil
}

func (r *Repository) EnqueueSponsorLogoJob(ctx context.Context, fest *Fest, sp *Sponsor, job media.FestLogoJob) error {
	if r.outboxWriter == nil {
		return errors.New("fests: outbox writer not configured")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin sponsor logo enqueue tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE fest_sponsors SET logo_status = $2, logo_job_id = $3, updated_at = CURRENT_TIMESTAMP WHERE id = $1`, sp.ID, LogoStatusProcessing, job.JobID); err != nil {
		return fmt.Errorf("mark sponsor logo processing: %w", err)
	}
	if err := r.outboxWriter.EnqueueTx(ctx, tx, job.JobID, media.QueueName, "media.sponsor_logo", job); err != nil {
		return fmt.Errorf("enqueue sponsor logo job: %w", err)
	}
	if r.auditor != nil {
		ev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestSponsorLogoQueued,
			pkgAudit.TargetFestSponsor,
			sp.ID,
			fmt.Sprintf("Queued logo upload for sponsor %s", sp.Name),
			pkgAudit.FestSponsorMetadata{FestID: fest.ID, Slug: fest.Slug, SponsorID: sp.ID, Name: sp.Name, JobID: job.JobID},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
			return fmt.Errorf("record sponsor logo audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sponsor logo enqueue tx: %w", err)
	}
	return nil
}

type sponsorLogoUpdater struct {
	repo *Repository
}

// SponsorLogoUpdater returns a media.ImageUpdater for fest_sponsors logos.
func (r *Repository) SponsorLogoUpdater() media.ImageUpdater {
	return sponsorLogoUpdater{repo: r}
}

func (u sponsorLogoUpdater) MarkImageReady(ctx context.Context, sponsorID, jobID, logoURL, logoKey string) (bool, error) {
	tag, err := u.repo.db.Exec(ctx, `
		UPDATE fest_sponsors
		SET logo_url = $2, logo_key = $3, logo_status = $4, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (logo_job_id = $5 OR logo_job_id IS NULL)
	`, sponsorID, logoURL, logoKey, LogoStatusReady, jobID)
	if err != nil {
		return false, fmt.Errorf("mark sponsor logo ready: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (u sponsorLogoUpdater) MarkImageFailed(ctx context.Context, sponsorID, jobID string) error {
	_, err := u.repo.db.Exec(ctx, `
		UPDATE fest_sponsors
		SET logo_status = $2, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND (logo_job_id = $3 OR logo_job_id IS NULL)
	`, sponsorID, LogoStatusFailed, jobID)
	if err != nil {
		return fmt.Errorf("mark sponsor logo failed: %w", err)
	}
	return nil
}

// --- Service ---

func (s *Service) ListSponsors(ctx context.Context, slug, userID string, limit, offset int) ([]Sponsor, int, int, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestSponsorsRead)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	sponsors, err := s.repo.ListSponsors(ctx, fest.ID, limit, offset)
	return sponsors, limit, offset, err
}

func (s *Service) CreateSponsor(ctx context.Context, slug, userID string, req CreateSponsorRequest) (*Sponsor, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestSponsorsCreate)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 160 {
		return nil, ErrInvalidSponsorName
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 120 {
		return nil, ErrInvalidSponsorTitle
	}
	var website *string
	if req.WebsiteURL != nil {
		if trimmed := strings.TrimSpace(*req.WebsiteURL); trimmed != "" {
			website = &trimmed
		}
	}
	return s.repo.CreateSponsor(ctx, fest, name, title, website, req.SortOrder)
}

func (s *Service) UpdateSponsor(ctx context.Context, slug, sponsorID, userID string, req UpdateSponsorRequest) (*Sponsor, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestSponsorsUpdate)
	if err != nil {
		return nil, err
	}
	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 2 || len(trimmed) > 160 {
			return nil, ErrInvalidSponsorName
		}
		name = &trimmed
	}
	var title *string
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if len(trimmed) < 2 || len(trimmed) > 120 {
			return nil, ErrInvalidSponsorTitle
		}
		title = &trimmed
	}
	var website *string
	if req.HasWebsite && req.WebsiteURL != nil {
		if trimmed := strings.TrimSpace(*req.WebsiteURL); trimmed != "" {
			website = &trimmed
		}
	}
	return s.repo.UpdateSponsor(ctx, fest, sponsorID, name, title, req.HasWebsite, website, req.SortOrder)
}

func (s *Service) DeleteSponsor(ctx context.Context, slug, sponsorID, userID string) error {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestSponsorsDelete)
	if err != nil {
		return err
	}
	return s.repo.DeleteSponsor(ctx, fest, sponsorID)
}

func (s *Service) QueueSponsorLogoUpload(ctx context.Context, slug, sponsorID, userID string, rawBytes []byte) (*LogoUploadResponse, error) {
	if s.store == nil {
		return nil, ErrMediaNotConfigured
	}
	fest, _, err := s.authorize(ctx, slug, userID, PermFestSponsorsUpdate)
	if err != nil {
		return nil, err
	}
	sp, err := s.repo.GetSponsorByID(ctx, fest.ID, sponsorID)
	if err != nil {
		return nil, err
	}
	if len(rawBytes) == 0 {
		return nil, ErrInvalidImageType
	}
	if len(rawBytes) > media.MaxUploadBytes {
		return nil, ErrImageTooLarge
	}
	contentType := http.DetectContentType(rawBytes)
	switch contentType {
	case "image/jpeg", "image/png", "image/webp":
	default:
		return nil, ErrInvalidImageType
	}

	jobID := uuid.NewString()
	rawKey := fmt.Sprintf("tmp/fests/%s/sponsors/%s/%s", fest.ID, sp.ID, jobID)
	if err := s.store.Put(ctx, rawKey, bytes.NewReader(rawBytes), int64(len(rawBytes)), contentType, ""); err != nil {
		return nil, fmt.Errorf("stage raw sponsor logo: %w", err)
	}

	prevKey := ""
	if sp.LogoKey != nil {
		prevKey = *sp.LogoKey
	}
	job := media.FestLogoJob{
		JobID:           jobID,
		Kind:            media.KindSponsorLogo,
		FestID:          fest.ID,
		EntityID:        sp.ID,
		RawKey:          rawKey,
		PreviousLogoKey: prevKey,
	}
	if err := s.repo.EnqueueSponsorLogoJob(ctx, fest, sp, job); err != nil {
		_ = s.store.Delete(ctx, rawKey)
		return nil, err
	}
	return &LogoUploadResponse{JobID: jobID, Status: LogoStatusProcessing}, nil
}

// --- Handlers ---

func (h *Handler) HandleListSponsors(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset, err := parsePageParams(r)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	sponsors, limit, offset, err := h.service.ListSponsors(r.Context(), chi.URLParam(r, "slug"), userID, limit, offset)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]SponsorResponse, 0, len(sponsors))
	for _, sp := range sponsors {
		out = append(out, toSponsorResponse(sp))
	}
	utils.JSON(w, http.StatusOK, SponsorsResponse{Sponsors: out, Limit: limit, Offset: offset})
}

func (h *Handler) HandleCreateSponsor(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateSponsorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	sp, err := h.service.CreateSponsor(r.Context(), chi.URLParam(r, "slug"), claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toSponsorResponse(*sp))
}

func (h *Handler) HandleUpdateSponsor(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sponsorID := chi.URLParam(r, "sponsorId")
	if _, err := uuid.Parse(sponsorID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid sponsor id")
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	var req UpdateSponsorRequest
	if err := json.Unmarshal(body, &req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err == nil {
		_, req.HasWebsite = raw["website_url"]
	}
	sp, err := h.service.UpdateSponsor(r.Context(), chi.URLParam(r, "slug"), sponsorID, claims.UserID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toSponsorResponse(*sp))
}

func (h *Handler) HandleDeleteSponsor(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sponsorID := chi.URLParam(r, "sponsorId")
	if _, err := uuid.Parse(sponsorID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid sponsor id")
		return
	}
	if err := h.service.DeleteSponsor(r.Context(), chi.URLParam(r, "slug"), sponsorID, claims.UserID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "sponsor deleted"})
}

func (h *Handler) HandleUploadSponsorLogo(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sponsorID := chi.URLParam(r, "sponsorId")
	if _, err := uuid.Parse(sponsorID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid sponsor id")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, media.MaxUploadBytes+multipartOverheadBytes)
	if err := r.ParseMultipartForm(media.MaxUploadBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrImageTooLarge.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid multipart form; expected 'logo' file field")
		return
	}
	file, _, err := r.FormFile("logo")
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "missing 'logo' file field")
		return
	}
	defer file.Close()

	rawBytes, err := io.ReadAll(io.LimitReader(file, media.MaxUploadBytes+1))
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	if len(rawBytes) > media.MaxUploadBytes {
		utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrImageTooLarge.Error())
		return
	}

	resp, err := h.service.QueueSponsorLogoUpload(r.Context(), chi.URLParam(r, "slug"), sponsorID, claims.UserID, rawBytes)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusAccepted, resp)
}

func toSponsorResponse(sp Sponsor) SponsorResponse {
	return SponsorResponse{
		ID:         sp.ID,
		FestID:     sp.FestID,
		Name:       sp.Name,
		Title:      sp.Title,
		WebsiteURL: sp.WebsiteURL,
		LogoURL:    sp.LogoURL,
		LogoStatus: sp.LogoStatus,
		SortOrder:  sp.SortOrder,
		CreatedAt:  sp.CreatedAt,
		UpdatedAt:  sp.UpdatedAt,
	}
}
