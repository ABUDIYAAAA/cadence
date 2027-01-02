package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ScheduledAnnouncementResult summarizes one tick of the scheduled announcements publisher.
type ScheduledAnnouncementResult struct {
	FestPublished   int
	FestToApproval  int
	EventPublished  int
	EventToApproval int
}

// PublishedAnnouncement holds minimal fields for optional post-publish notification hooks.
type PublishedAnnouncement struct {
	ID            string
	FestID        string
	FestSlug      string
	FestName      string
	EventID       string
	EventSlug     string
	EventName     string
	Title         string
	Category      string
	TargetRoleIDs []string
}

// ScheduledAnnouncementsWorker polls fest_announcements and event_announcements whose
// publish_at <= now() and status = 'draft' (migration 000053, V2-HIGH-06).
// If created by an organiser/owner (or already approved), it publishes immediately;
// if created by someone below organiser, it routes to 'pending_approval' instead.
type ScheduledAnnouncementsWorker struct {
	db              *pgxpool.Pool
	interval        time.Duration
	logger          *slog.Logger
	onFestPublished func(ctx context.Context, a PublishedAnnouncement)
	onEventPublish  func(ctx context.Context, a PublishedAnnouncement)
}

func NewScheduledAnnouncementsWorker(db *pgxpool.Pool, interval time.Duration, logger *slog.Logger) *ScheduledAnnouncementsWorker {
	if interval <= 0 {
		interval = time.Minute
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ScheduledAnnouncementsWorker{
		db:       db,
		interval: interval,
		logger:   logger.With(slog.String("worker", "scheduled_announcements")),
	}
}

func (w *ScheduledAnnouncementsWorker) WithOnFestPublished(fn func(ctx context.Context, a PublishedAnnouncement)) *ScheduledAnnouncementsWorker {
	w.onFestPublished = fn
	return w
}

func (w *ScheduledAnnouncementsWorker) WithOnEventPublished(fn func(ctx context.Context, a PublishedAnnouncement)) *ScheduledAnnouncementsWorker {
	w.onEventPublish = fn
	return w
}

func (w *ScheduledAnnouncementsWorker) Name() string {
	return "scheduled_announcements"
}

func (w *ScheduledAnnouncementsWorker) Run(ctx context.Context) error {
	w.logger.Info("scheduled announcements worker started", slog.Duration("interval", w.interval))
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			w.logger.Info("scheduled announcements worker stopping")
			return nil
		case <-ticker.C:
			res, err := w.RunOnce(ctx)
			if err != nil && ctx.Err() == nil {
				w.logger.Warn("scheduled announcements tick failed", slog.Any("error", err))
				continue
			}
			if res.FestPublished+res.FestToApproval+res.EventPublished+res.EventToApproval > 0 {
				w.logger.Info("processed scheduled announcements",
					slog.Int("fest_published", res.FestPublished),
					slog.Int("fest_to_approval", res.FestToApproval),
					slog.Int("event_published", res.EventPublished),
					slog.Int("event_to_approval", res.EventToApproval),
				)
			}
		}
	}
}

// RunOnce processes all currently due fest and event announcements atomically.
func (w *ScheduledAnnouncementsWorker) RunOnce(ctx context.Context) (ScheduledAnnouncementResult, error) {
	var res ScheduledAnnouncementResult
	festPubs, festApprovals, err := w.processFestDue(ctx)
	if err != nil {
		return res, err
	}
	res.FestPublished = len(festPubs)
	res.FestToApproval = festApprovals

	evPubs, evApprovals, err := w.processEventDue(ctx)
	if err != nil {
		return res, err
	}
	res.EventPublished = len(evPubs)
	res.EventToApproval = evApprovals

	if w.onFestPublished != nil {
		for _, a := range festPubs {
			w.onFestPublished(ctx, a)
		}
	}
	if w.onEventPublish != nil {
		for _, a := range evPubs {
			w.onEventPublish(ctx, a)
		}
	}
	return res, nil
}

func (w *ScheduledAnnouncementsWorker) processFestDue(ctx context.Context) ([]PublishedAnnouncement, int, error) {
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("begin scheduled fest announcements tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type dueRow struct {
		PublishedAnnouncement
		CanAutoPublish bool
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id::text, a.fest_id::text, f.slug, f.name,
		       a.title, a.category, a.target_role_ids::text[],
		       (
		           a.approved_by IS NOT NULL
		           OR a.created_by = f.owner_id
		           OR EXISTS (
		               SELECT 1
		               FROM fest_members fm
		               JOIN fest_member_groups mg ON mg.member_id = fm.id
		               JOIN fest_permission_groups g ON g.id = mg.group_id
		               WHERE fm.fest_id = a.fest_id
		                 AND fm.user_id = a.created_by
		                 AND g.is_organiser = TRUE
		           )
		       ) AS can_auto_publish
		FROM fest_announcements a
		JOIN fests f ON f.id = a.fest_id
		WHERE a.status = 'draft'
		  AND a.publish_at IS NOT NULL
		  AND a.publish_at <= CURRENT_TIMESTAMP
		FOR UPDATE OF a SKIP LOCKED
	`)
	if err != nil {
		return nil, 0, fmt.Errorf("query due fest announcements: %w", err)
	}
	var due []dueRow
	for rows.Next() {
		var d dueRow
		if err := rows.Scan(&d.ID, &d.FestID, &d.FestSlug, &d.FestName, &d.Title, &d.Category, &d.TargetRoleIDs, &d.CanAutoPublish); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("scan due fest announcement: %w", err)
		}
		due = append(due, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()

	var published []PublishedAnnouncement
	var routedToApproval int
	for _, d := range due {
		if d.CanAutoPublish {
			if _, err := tx.Exec(ctx, `
				UPDATE fest_announcements
				SET status = 'published', published_at = CURRENT_TIMESTAMP, notified_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
				WHERE id = $1::uuid
			`, d.ID); err != nil {
				return nil, 0, fmt.Errorf("publish scheduled fest announcement: %w", err)
			}
			published = append(published, d.PublishedAnnouncement)
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE fest_announcements
				SET status = 'pending_approval', requested_at = COALESCE(requested_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP
				WHERE id = $1::uuid
			`, d.ID); err != nil {
				return nil, 0, fmt.Errorf("route scheduled fest announcement to approval: %w", err)
			}
			routedToApproval++
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, 0, fmt.Errorf("commit scheduled fest announcements tx: %w", err)
	}
	return published, routedToApproval, nil
}

func (w *ScheduledAnnouncementsWorker) processEventDue(ctx context.Context) ([]PublishedAnnouncement, int, error) {
	tx, err := w.db.Begin(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("begin scheduled event announcements tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	type dueRow struct {
		PublishedAnnouncement
		CanAutoPublish bool
	}
	rows, err := tx.Query(ctx, `
		SELECT a.id::text, a.fest_id::text, f.slug, f.name,
		       a.event_id::text, e.slug, e.name,
		       a.title, a.category,
		       (
		           a.approved_by IS NOT NULL
		           OR a.created_by = f.owner_id
		           OR EXISTS (
		               SELECT 1
		               FROM fest_members fm
		               JOIN fest_member_groups mg ON mg.member_id = fm.id
		               JOIN fest_permission_groups g ON g.id = mg.group_id
		               WHERE fm.fest_id = a.fest_id
		                 AND fm.user_id = a.created_by
		                 AND g.is_organiser = TRUE
		           )
		       ) AS can_auto_publish
		FROM event_announcements a
		JOIN events e ON e.id = a.event_id
		JOIN fests f ON f.id = a.fest_id
		WHERE a.status = 'draft'
		  AND a.publish_at IS NOT NULL
		  AND a.publish_at <= CURRENT_TIMESTAMP
		FOR UPDATE OF a SKIP LOCKED
	`)
	if err != nil {
		return nil, 0, fmt.Errorf("query due event announcements: %w", err)
	}
	var due []dueRow
	for rows.Next() {
		var d dueRow
		if err := rows.Scan(&d.ID, &d.FestID, &d.FestSlug, &d.FestName, &d.EventID, &d.EventSlug, &d.EventName, &d.Title, &d.Category, &d.CanAutoPublish); err != nil {
			rows.Close()
			return nil, 0, fmt.Errorf("scan due event announcement: %w", err)
		}
		due = append(due, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, err
	}
	rows.Close()

	var published []PublishedAnnouncement
	var routedToApproval int
	for _, d := range due {
		if d.CanAutoPublish {
			if _, err := tx.Exec(ctx, `
				UPDATE event_announcements
				SET status = 'published', published_at = CURRENT_TIMESTAMP, notified_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
				WHERE id = $1::uuid
			`, d.ID); err != nil {
				return nil, 0, fmt.Errorf("publish scheduled event announcement: %w", err)
			}
			published = append(published, d.PublishedAnnouncement)
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE event_announcements
				SET status = 'pending_approval', requested_at = COALESCE(requested_at, CURRENT_TIMESTAMP), updated_at = CURRENT_TIMESTAMP
				WHERE id = $1::uuid
			`, d.ID); err != nil {
				return nil, 0, fmt.Errorf("route scheduled event announcement to approval: %w", err)
			}
			routedToApproval++
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, 0, fmt.Errorf("commit scheduled event announcements tx: %w", err)
	}
	return published, routedToApproval, nil
}
