package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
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
	ErrEventLinkNotFound         = errors.New("event link not found")
	ErrEventFileNotFound         = errors.New("event file not found")
	ErrTimelineItemNotFound      = errors.New("timeline item not found")
	ErrInvalidLinkName           = errors.New("link name must be between 1 and 160 characters")
	ErrInvalidLinkURL            = errors.New("link url must be a valid http or https URL")
	ErrInvalidFileName           = errors.New("file name must be between 1 and 200 characters")
	ErrFileTooLarge              = errors.New("file exceeds maximum size of 25 MB")
	ErrInvalidFileType           = errors.New("unsupported file type; allowed: pdf, png, jpg, jpeg, webp, doc, docx, xls, xlsx, ppt, pptx, csv, txt, md")
	ErrInvalidTimelineTitle      = errors.New("timeline item title must be between 2 and 200 characters")
	ErrInvalidTimelineTimes      = errors.New("timeline item start_time is required and end_time must be on or after start_time")
	ErrTimelineOutsideEventTimes = errors.New("timeline items must fall within the parent event's start_time and end_time")
)

var allowedEventFileTypes = map[string]string{
	".pdf":  "application/pdf",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".csv":  "text/csv",
	".txt":  "text/plain",
	".md":   "text/markdown",
}

var unsafeFilenameChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// --- DTOs ---

type CreateEventLinkRequest struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SortOrder int    `json:"sort_order,omitempty"`
}

type UpdateEventLinkRequest struct {
	Name      *string `json:"name,omitempty"`
	URL       *string `json:"url,omitempty"`
	SortOrder *int    `json:"sort_order,omitempty"`
}

type EventLinkResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type EventLinksResponse struct {
	Links []EventLinkResponse `json:"links"`
}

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

// --- Repository: Links ---

func (r *Repository) ListEventLinks(ctx context.Context, eventID string) ([]EventLink, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, event_id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event links: %w", err)
	}
	defer rows.Close()

	out := make([]EventLink, 0)
	for rows.Next() {
		var l EventLink
		if err := rows.Scan(&l.ID, &l.EventID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan event link: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *Repository) CreateEventLink(ctx context.Context, eventID, name, rawURL string, sortOrder int) (*EventLink, error) {
	var l EventLink
	err := r.db.QueryRow(ctx, `
		INSERT INTO event_links (event_id, name, url, sort_order)
		VALUES ($1, $2, $3, $4)
		RETURNING id, event_id, name, url, sort_order, created_at, updated_at
	`, eventID, name, rawURL, sortOrder).Scan(
		&l.ID, &l.EventID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create event link: %w", err)
	}
	return &l, nil
}

func (r *Repository) UpdateEventLink(ctx context.Context, eventID, linkID string, name, rawURL *string, sortOrder *int) (*EventLink, error) {
	var existing EventLink
	err := r.db.QueryRow(ctx, `
		SELECT id, event_id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE id = $1 AND event_id = $2
	`, linkID, eventID).Scan(
		&existing.ID, &existing.EventID, &existing.Name, &existing.URL, &existing.SortOrder, &existing.CreatedAt, &existing.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventLinkNotFound
		}
		return nil, fmt.Errorf("get event link: %w", err)
	}
	if name != nil {
		existing.Name = *name
	}
	if rawURL != nil {
		existing.URL = *rawURL
	}
	if sortOrder != nil {
		existing.SortOrder = *sortOrder
	}

	var out EventLink
	err = r.db.QueryRow(ctx, `
		UPDATE event_links
		SET name = $3, url = $4, sort_order = $5, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, name, url, sort_order, created_at, updated_at
	`, linkID, eventID, existing.Name, existing.URL, existing.SortOrder).Scan(
		&out.ID, &out.EventID, &out.Name, &out.URL, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventLinkNotFound
		}
		return nil, fmt.Errorf("update event link: %w", err)
	}
	return &out, nil
}

func (r *Repository) DeleteEventLink(ctx context.Context, eventID, linkID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM event_links WHERE id = $1 AND event_id = $2`, linkID, eventID)
	if err != nil {
		return fmt.Errorf("delete event link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEventLinkNotFound
	}
	return nil
}

// --- Repository: Files ---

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

// --- Repository: Timeline ---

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

func (s *Service) ListEventLinks(ctx context.Context, festSlug, eventSlug, userID, userEmail string) ([]EventLink, error) {
	_, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	return s.repo.ListEventLinks(ctx, ev.ID)
}

func (s *Service) CreateEventLink(ctx context.Context, festSlug, eventSlug, userID string, req CreateEventLinkRequest) (*EventLink, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 1 || len(name) > 160 {
		return nil, ErrInvalidLinkName
	}
	cleanURL, err := validateHTTPURL(req.URL)
	if err != nil {
		return nil, err
	}
	return s.repo.CreateEventLink(ctx, ev.ID, name, cleanURL, req.SortOrder)
}

func (s *Service) UpdateEventLink(ctx context.Context, festSlug, eventSlug, linkID, userID string, req UpdateEventLinkRequest) (*EventLink, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	var namePtr, urlPtr *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 1 || len(trimmed) > 160 {
			return nil, ErrInvalidLinkName
		}
		namePtr = &trimmed
	}
	if req.URL != nil {
		cleanURL, err := validateHTTPURL(*req.URL)
		if err != nil {
			return nil, err
		}
		urlPtr = &cleanURL
	}
	return s.repo.UpdateEventLink(ctx, ev.ID, linkID, namePtr, urlPtr, req.SortOrder)
}

func (s *Service) DeleteEventLink(ctx context.Context, festSlug, eventSlug, linkID, userID string) error {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	return s.repo.DeleteEventLink(ctx, ev.ID, linkID)
}

func (s *Service) ListEventFiles(ctx context.Context, festSlug, eventSlug, userID, userEmail string) ([]EventFile, error) {
	_, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	return s.repo.ListEventFiles(ctx, ev.ID)
}

func (s *Service) UploadEventFile(ctx context.Context, festSlug, eventSlug, userID, displayName, origFilename string, rawBytes []byte) (*EventFile, error) {
	if s.store == nil {
		return nil, ErrMediaNotConfigured
	}
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	if len(rawBytes) == 0 {
		return nil, ErrInvalidFileType
	}
	if len(rawBytes) > MaxEventFileBytes {
		return nil, ErrFileTooLarge
	}

	ext := strings.ToLower(path.Ext(strings.TrimSpace(origFilename)))
	contentType, ok := allowedEventFileTypes[ext]
	if !ok {
		return nil, ErrInvalidFileType
	}
	if !isSniffedContentCompatible(ext, rawBytes) {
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
	safeBase := sanitizeFilename(strings.TrimSuffix(path.Base(origFilename), path.Ext(origFilename)))
	key := fmt.Sprintf("fests/%s/events/%s/files/%s-%s%s", fest.ID, ev.ID, fileID, safeBase, ext)

	if err := s.store.Put(ctx, key, bytes.NewReader(rawBytes), int64(len(rawBytes)), contentType, immutableCacheHeader); err != nil {
		return nil, fmt.Errorf("upload event file to storage: %w", err)
	}

	uid := userID
	rec := EventFile{
		ID:          fileID,
		EventID:     ev.ID,
		Name:        name,
		FileURL:     s.store.PublicURL(key),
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

func (h *Handler) HandleListEventLinks(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	links, err := h.service.ListEventLinks(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EventLinksResponse{Links: toEventLinkResponses(links)})
}

func (h *Handler) HandleCreateEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateEventLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	link, err := h.service.CreateEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toEventLinkResponse(*link))
}

func (h *Handler) HandleUpdateEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	linkID := chi.URLParam(r, "linkId")
	if _, err := uuid.Parse(linkID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid link id")
		return
	}
	var req UpdateEventLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	link, err := h.service.UpdateEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), linkID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventLinkResponse(*link))
}

func (h *Handler) HandleDeleteEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	linkID := chi.URLParam(r, "linkId")
	if _, err := uuid.Parse(linkID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid link id")
		return
	}
	if err := h.service.DeleteEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), linkID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event link deleted"})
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

// --- Validation & mapping helpers ---

func validateHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return "", ErrInvalidLinkURL
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ErrInvalidLinkURL
	}
	return trimmed, nil
}

func sanitizeFilename(base string) string {
	cleaned := unsafeFilenameChars.ReplaceAllString(strings.TrimSpace(base), "-")
	cleaned = strings.Trim(cleaned, "-._")
	if cleaned == "" {
		cleaned = "file"
	}
	if len(cleaned) > 64 {
		cleaned = cleaned[:64]
	}
	return cleaned
}

func isSniffedContentCompatible(ext string, raw []byte) bool {
	detected := http.DetectContentType(raw)
	switch ext {
	case ".pdf":
		return strings.HasPrefix(detected, "application/pdf")
	case ".png":
		return strings.HasPrefix(detected, "image/png")
	case ".jpg", ".jpeg":
		return strings.HasPrefix(detected, "image/jpeg")
	case ".webp":
		return strings.HasPrefix(detected, "image/webp")
	case ".docx", ".xlsx", ".pptx":
		return strings.HasPrefix(detected, "application/zip") || strings.HasPrefix(detected, "application/octet-stream")
	case ".doc", ".xls", ".ppt":
		return strings.HasPrefix(detected, "application/octet-stream") || strings.HasPrefix(detected, "application/msword") || strings.HasPrefix(detected, "application/zip")
	case ".csv", ".txt", ".md":
		return strings.HasPrefix(detected, "text/") || strings.HasPrefix(detected, "application/octet-stream")
	default:
		return false
	}
}

func normalizeOptionalPrize(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*p)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 500 {
		trimmed = trimmed[:500]
	}
	return &trimmed
}

func toEventLinkResponse(l EventLink) EventLinkResponse {
	return EventLinkResponse{
		ID:        l.ID,
		Name:      l.Name,
		URL:       l.URL,
		SortOrder: l.SortOrder,
		CreatedAt: l.CreatedAt,
		UpdatedAt: l.UpdatedAt,
	}
}

func toEventLinkResponses(links []EventLink) []EventLinkResponse {
	out := make([]EventLinkResponse, 0, len(links))
	for _, l := range links {
		out = append(out, toEventLinkResponse(l))
	}
	return out
}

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
