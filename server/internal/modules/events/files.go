package events

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	MaxEventFileBytes    = 25 << 20 // 25 MiB
	immutableCacheHeader = "public, max-age=31536000, immutable"
)

var (
	ErrEventFileNotFound = errors.New("event file not found")
	ErrInvalidFileName   = errors.New("file name must be between 1 and 200 characters")
	ErrFileTooLarge      = errors.New("file exceeds maximum size of 25 MB")
	ErrInvalidFileType   = errors.New("unsupported file type; allowed: pdf, png, jpg, jpeg, webp, gif, doc, docx, xls, xlsx, ppt, pptx, csv, txt, md")
)

// --- DTOs ---

type EventFileResponse struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	FileURL     string    `json:"file_url"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	UploadedBy  *string   `json:"uploaded_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type EventFilesResponse struct {
	Files []EventFileResponse `json:"files"`
}

// --- Repository ---

func (r *Repository) GetEventFileByID(ctx context.Context, eventID, fileID string) (*EventFile, error) {
	var f EventFile
	err := r.db.QueryRow(ctx, `
		SELECT id, event_id, name, file_url, file_key, content_type, size_bytes, uploaded_by, created_at
		FROM event_files
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, eventID, fileID).Scan(
		&f.ID, &f.EventID, &f.Name, &f.FileURL, &f.FileKey, &f.ContentType, &f.SizeBytes, &f.UploadedBy, &f.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventFileNotFound
		}
		return nil, fmt.Errorf("get event file: %w", err)
	}
	return &f, nil
}

func (r *Repository) ListEventFiles(ctx context.Context, eventID string) ([]EventFile, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, event_id, name, file_url, file_key, content_type, size_bytes, uploaded_by, created_at
		FROM event_files
		WHERE event_id = $1
		ORDER BY created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event files: %w", err)
	}
	defer rows.Close()

	out := make([]EventFile, 0)
	for rows.Next() {
		var f EventFile
		if err := rows.Scan(&f.ID, &f.EventID, &f.Name, &f.FileURL, &f.FileKey, &f.ContentType, &f.SizeBytes, &f.UploadedBy, &f.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event file: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) CreateEventFile(ctx context.Context, fest *fests.Fest, ev *Event, f EventFile) (*EventFile, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create event file tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out EventFile
	err = tx.QueryRow(ctx, `
		INSERT INTO event_files (id, event_id, name, file_url, file_key, content_type, size_bytes, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, event_id, name, file_url, file_key, content_type, size_bytes, uploaded_by, created_at
	`, f.ID, ev.ID, f.Name, f.FileURL, f.FileKey, f.ContentType, f.SizeBytes, f.UploadedBy).Scan(
		&out.ID, &out.EventID, &out.Name, &out.FileURL, &out.FileKey, &out.ContentType, &out.SizeBytes, &out.UploadedBy, &out.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert event file: %w", err)
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventFileUploaded,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Uploaded file %s to event %s", out.Name, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      out.Name,
				FileID:    out.ID,
			},
		)
		if err != nil {
			return nil, err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return nil, fmt.Errorf("record event file upload audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create event file tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) DeleteEventFile(ctx context.Context, fest *fests.Fest, ev *Event, fileID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete event file tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var name, fileKey string
	err = tx.QueryRow(ctx, `
		DELETE FROM event_files
		WHERE id = $1 AND event_id = $2
		RETURNING name, file_key
	`, fileID, ev.ID).Scan(&name, &fileKey)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEventFileNotFound
		}
		return fmt.Errorf("delete event file: %w", err)
	}

	if r.outboxWriter != nil && fileKey != "" {
		jobID := uuid.NewString()
		if err := r.outboxWriter.EnqueueTx(ctx, tx, jobID, media.QueueName, "media.delete_objects", media.FestLogoJob{
			JobID:      jobID,
			Kind:       media.KindDeleteObjects,
			FestID:     fest.ID,
			DeleteKeys: []string{fileKey},
		}); err != nil {
			return fmt.Errorf("enqueue event file cleanup: %w", err)
		}
	}

	if r.auditor != nil {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestEventFileDeleted,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Deleted file %s from event %s", name, ev.Name),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      name,
				FileID:    fileID,
			},
		)
		if err != nil {
			return err
		}
		if err := r.auditor.RecordTx(ctx, tx, aev); err != nil {
			return fmt.Errorf("record event file delete audit: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete event file tx: %w", err)
	}
	return nil
}

// --- Service ---

func eventFileDownloadURL(festSlug, eventSlug, fileID string) string {
	return fmt.Sprintf("/api/v3/fests/%s/events/%s/files/%s/download", festSlug, eventSlug, fileID)
}

func (s *Service) ListEventFiles(ctx context.Context, festSlug, eventSlug, userID, userEmail string) ([]EventFile, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	files, err := s.repo.ListEventFiles(ctx, ev.ID)
	if err != nil {
		return nil, err
	}
	for i := range files {
		files[i].FileURL = eventFileDownloadURL(fest.Slug, ev.Slug, files[i].ID)
	}
	return files, nil
}

// DownloadEventFile authorizes the caller via resolveEventForViewer and opens the file stream from storage.
func (s *Service) DownloadEventFile(ctx context.Context, festSlug, eventSlug, fileID, userID, userEmail string) (*EventFile, io.ReadCloser, error) {
	if s.store == nil {
		return nil, nil, ErrMediaNotConfigured
	}
	_, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, nil, err
	}
	rec, err := s.repo.GetEventFileByID(ctx, ev.ID, fileID)
	if err != nil {
		return nil, nil, err
	}
	obj, err := s.store.Get(ctx, rec.FileKey)
	if err != nil {
		return nil, nil, ErrEventFileNotFound
	}
	return rec, obj, nil
}

// AuthorizeUploadEventFile verifies storage availability and event-manager permission
// before the HTTP handler buffers up to 25 MiB of multipart file upload data.
func (s *Service) AuthorizeUploadEventFile(ctx context.Context, festSlug, eventSlug, userID string) error {
	if s.store == nil {
		return ErrMediaNotConfigured
	}
	_, _, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	return err
}

func (s *Service) UploadEventFile(ctx context.Context, festSlug, eventSlug, userID, displayName, origFilename string, rawBytes []byte) (*EventFile, error) {
	if s.store == nil {
		return nil, ErrMediaNotConfigured
	}
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	safeBase, ext, contentType, valErr := media.ValidateAttachment(origFilename, int64(len(rawBytes)), MaxEventFileBytes)
	if valErr != nil {
		if errors.Is(valErr, media.ErrAttachmentTooLarge) {
			return nil, ErrFileTooLarge
		}
		return nil, ErrInvalidFileType
	}
	if !media.IsSniffedContentCompatible(ext, rawBytes) {
		return nil, ErrInvalidFileType
	}

	name := strings.TrimSpace(displayName)
	if name == "" {
		name = strings.TrimSpace(path.Base(origFilename))
	}
	if len(name) < 1 || len(name) > 200 {
		return nil, ErrInvalidFileName
	}

	fileID := uuid.NewString()
	key := fmt.Sprintf("fests/%s/events/%s/files/%s-%s%s", fest.ID, ev.ID, fileID, safeBase, ext)

	if err := s.store.Put(ctx, key, bytes.NewReader(rawBytes), int64(len(rawBytes)), contentType, "private, no-store"); err != nil {
		return nil, fmt.Errorf("upload event file to storage: %w", err)
	}

	uid := userID
	rec := EventFile{
		ID:          fileID,
		EventID:     ev.ID,
		Name:        name,
		FileURL:     eventFileDownloadURL(fest.Slug, ev.Slug, fileID),
		FileKey:     key,
		ContentType: contentType,
		SizeBytes:   int64(len(rawBytes)),
		UploadedBy:  &uid,
	}
	created, err := s.repo.CreateEventFile(ctx, fest, ev, rec)
	if err != nil {
		_ = s.store.Delete(ctx, key)
		return nil, err
	}
	return created, nil
}

func (s *Service) DeleteEventFile(ctx context.Context, festSlug, eventSlug, fileID, userID string) error {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	return s.repo.DeleteEventFile(ctx, fest, ev, fileID)
}

// --- Handlers ---

func sanitizeDownloadFilename(name string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '\r' || r == '\n' {
			return '_'
		}
		return r
	}, strings.TrimSpace(path.Base(name)))
	if clean == "" || clean == "." || clean == "/" {
		return "download"
	}
	return clean
}

// HandleDownloadEventFile streams an event document after verifying viewer authorization via resolveEventForViewer.
func (h *Handler) HandleDownloadEventFile(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fileID := chi.URLParam(r, "fileId")
	if _, err := uuid.Parse(fileID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid file id")
		return
	}
	rec, obj, err := h.service.DownloadEventFile(
		r.Context(),
		chi.URLParam(r, "slug"),
		chi.URLParam(r, "eventSlug"),
		fileID,
		claims.UserID,
		claims.Email,
	)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	defer func() { _ = obj.Close() }()

	ct := strings.TrimSpace(rec.ContentType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, sanitizeDownloadFilename(rec.Name)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, obj)
}

func (h *Handler) HandleListEventFiles(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	files, err := h.service.ListEventFiles(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EventFilesResponse{Files: toEventFileResponses(files)})
}

func (h *Handler) HandleUploadEventFile(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	// Authorize before buffering up to 25 MiB of multipart upload data.
	if err := h.service.AuthorizeUploadEventFile(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID); err != nil {
		writeServiceError(w, err)
		return
	}

	// Allow slow links and R2 uploads (up to 25 MB) to complete beyond the global 15s server timeout.
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(2 * time.Minute)
	_ = rc.SetReadDeadline(deadline)
	_ = rc.SetWriteDeadline(deadline)

	r.Body = http.MaxBytesReader(w, r.Body, MaxEventFileBytes+1<<20)
	if err := r.ParseMultipartForm(MaxEventFileBytes); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrFileTooLarge.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid multipart upload")
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, header, err := r.FormFile("file")
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "file field is required")
		return
	}
	defer func() { _ = file.Close() }()

	rawBytes, err := io.ReadAll(io.LimitReader(file, MaxEventFileBytes+1))
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "failed to read uploaded file")
		return
	}
	if len(rawBytes) > MaxEventFileBytes {
		utils.ErrorJSON(w, http.StatusRequestEntityTooLarge, ErrFileTooLarge.Error())
		return
	}

	displayName := r.FormValue("name")
	created, err := h.service.UploadEventFile(
		r.Context(),
		chi.URLParam(r, "slug"),
		chi.URLParam(r, "eventSlug"),
		userID,
		displayName,
		header.Filename,
		rawBytes,
	)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toEventFileResponse(*created))
}

func (h *Handler) HandleDeleteEventFile(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	fileID := chi.URLParam(r, "fileId")
	if _, err := uuid.Parse(fileID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid file id")
		return
	}
	if err := h.service.DeleteEventFile(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), fileID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event file deleted"})
}

// --- Helpers ---

func toEventFileResponse(f EventFile) EventFileResponse {
	return EventFileResponse{
		ID:          f.ID,
		Name:        f.Name,
		FileURL:     f.FileURL,
		ContentType: f.ContentType,
		SizeBytes:   f.SizeBytes,
		UploadedBy:  f.UploadedBy,
		CreatedAt:   f.CreatedAt,
	}
}

func toEventFileResponses(files []EventFile) []EventFileResponse {
	out := make([]EventFileResponse, 0, len(files))
	for _, f := range files {
		out = append(out, toEventFileResponse(f))
	}
	return out
}
