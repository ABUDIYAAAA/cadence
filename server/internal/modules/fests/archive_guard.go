package fests

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/worker"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ArchivedFestInfo carries identity and affected member IDs for an auto-archived fest.
type ArchivedFestInfo struct {
	ID            string
	Slug          string
	Name          string
	OwnerID       string
	MemberUserIDs []string
}

// ArchiveExpiredFestsDetailed atomically archives active fests 48 hours after their end_date,
// emits a transactional audit record per fest, and returns the archived fests with affected user IDs.
func (r *Repository) ArchiveExpiredFestsDetailed(ctx context.Context) ([]ArchivedFestInfo, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		UPDATE fests
		SET status = 'archived', updated_at = CURRENT_TIMESTAMP
		WHERE status = 'active'
		  AND end_date IS NOT NULL
		  AND end_date <= CURRENT_TIMESTAMP - INTERVAL '48 hours'
		RETURNING id::text, slug, name, owner_id::text
	`)
	if err != nil {
		return nil, err
	}
	archived := make([]ArchivedFestInfo, 0)
	for rows.Next() {
		var f ArchivedFestInfo
		if err := rows.Scan(&f.ID, &f.Slug, &f.Name, &f.OwnerID); err != nil {
			rows.Close()
			return nil, err
		}
		archived = append(archived, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for i := range archived {
		f := &archived[i]
		mRows, err := tx.Query(ctx, `
			SELECT DISTINCT user_id::text
			FROM fest_members
			WHERE fest_id = $1::uuid AND user_id IS NOT NULL
		`, f.ID)
		if err != nil {
			return nil, err
		}
		seen := map[string]struct{}{f.OwnerID: {}}
		f.MemberUserIDs = append(f.MemberUserIDs, f.OwnerID)
		for mRows.Next() {
			var uid string
			if err := mRows.Scan(&uid); err == nil && uid != "" {
				if _, ok := seen[uid]; !ok {
					seen[uid] = struct{}{}
					f.MemberUserIDs = append(f.MemberUserIDs, uid)
				}
			}
		}
		mRows.Close()

		// Archive all active chat channels in the fest atomically with fest archival.
		if _, err := tx.Exec(ctx, `
			UPDATE chat_channels
			SET is_archived = TRUE, updated_at = CURRENT_TIMESTAMP
			WHERE fest_id = $1::uuid AND is_archived = FALSE
		`, f.ID); err != nil {
			return nil, err
		}

		if r.auditor != nil {
			ev, aErr := pkgAudit.NewEvent(
				pkgAudit.ActionFestAutoArchived,
				pkgAudit.TargetFest,
				f.ID,
				"Auto-archived expired fest "+f.Name,
				pkgAudit.FestMetadata{FestID: f.ID, Slug: f.Slug, Name: f.Name},
			)
			if aErr != nil {
				return nil, aErr
			}
			if err := r.auditor.RecordTx(ctx, tx, ev); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return archived, nil
}

// ArchiveExpiredFests transitions active fests to 'archived' 48 hours after their end_date.
func (r *Repository) ArchiveExpiredFests(ctx context.Context) (int64, error) {
	archived, err := r.ArchiveExpiredFestsDetailed(ctx)
	if err != nil {
		return 0, err
	}
	return int64(len(archived)), nil
}

// AutoArchiveWorker periodically checks for active fests that ended more than 48 hours ago
// and archives them automatically.
type AutoArchiveWorker struct {
	repo       *Repository
	interval   time.Duration
	logger     *slog.Logger
	onArchived func(ctx context.Context, archived []ArchivedFestInfo)
}

func NewAutoArchiveWorker(repo *Repository, interval time.Duration, logger *slog.Logger) worker.Worker {
	if interval <= 0 {
		interval = 1 * time.Hour
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AutoArchiveWorker{
		repo:     repo,
		interval: interval,
		logger:   logger.With(slog.String("worker", "fest_auto_archive")),
	}
}

// WithOnArchived attaches a post-commit hook invoked with every auto-archived fest
// (used to invalidate caches and broadcast/revoke WebSocket topics).
func (w *AutoArchiveWorker) WithOnArchived(fn func(ctx context.Context, archived []ArchivedFestInfo)) *AutoArchiveWorker {
	w.onArchived = fn
	return w
}

func (w *AutoArchiveWorker) Name() string { return "fest_auto_archive" }

func (w *AutoArchiveWorker) runOnce(ctx context.Context) {
	archived, err := w.repo.ArchiveExpiredFestsDetailed(ctx)
	if err != nil {
		if ctx.Err() == nil {
			w.logger.Warn("fest auto-archive sweep failed", slog.Any("error", err))
		}
		return
	}
	if len(archived) > 0 {
		w.logger.Info("auto-archived expired fests", slog.Int("count", len(archived)))
		if w.onArchived != nil {
			w.onArchived(ctx, archived)
		}
	}
}

func (w *AutoArchiveWorker) Run(ctx context.Context) error {
	w.logger.Info("fest auto-archive worker started", slog.Duration("interval", w.interval))
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	w.runOnce(ctx)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

// ArchivedAllowedRoute declares an exact method + path-segment pattern (where "*" matches
// a single non-empty path segment) relative to /fests/{slug} that remains allowed while archived.
type ArchivedAllowedRoute struct {
	Method  string // e.g. http.MethodPost
	Pattern string // e.g. "/forms/*/responses/confirm"
}

// ArchivedFreezeConfig declares the fest route mount prefix and the narrow set of
// sub-routes owned by other modules that remain writable while a fest is archived.
type ArchivedFreezeConfig struct {
	FestPathPrefix string                 // e.g. "/api/v3/fests/"
	AllowedRoutes  []ArchivedAllowedRoute // strict method + segment-pattern allowlist
}

func (c ArchivedFreezeConfig) normalizedPrefix() string {
	p := strings.TrimSpace(c.FestPathPrefix)
	if p == "" {
		return "/fests/"
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

func matchSubRoutePattern(pattern, sub string) bool {
	patSegs := strings.Split(strings.Trim(strings.TrimSpace(pattern), "/"), "/")
	subSegs := strings.Split(strings.Trim(strings.TrimSpace(sub), "/"), "/")
	if len(patSegs) != len(subSegs) {
		return false
	}
	for i := range patSegs {
		if patSegs[i] == "*" {
			if subSegs[i] == "" {
				return false
			}
			continue
		}
		if patSegs[i] != subSegs[i] {
			return false
		}
	}
	return true
}

// isAllowedWhenArchived returns true for read-only requests, deleting an archived fest,
// and exact method+pattern routes explicitly exempted by ArchivedFreezeConfig.
// PATCH /fests/{slug} is intentionally NOT exempted so metadata/preferences stay frozen.
func isAllowedWhenArchived(method, path string, cfg ArchivedFreezeConfig) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}

	prefix := cfg.normalizedPrefix()
	if !strings.HasPrefix(path, prefix) {
		return true
	}
	rest := strings.TrimPrefix(path, prefix)
	// Skip non-fest-scoped endpoints.
	if rest == "" || rest == "mine" || rest == "check-slug" {
		return true
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 1 || parts[1] == "" {
		// Allow only DELETE /fests/{slug} on archived fests; PATCH stays frozen.
		return method == http.MethodDelete
	}
	sub := "/" + strings.TrimSuffix(parts[1], "/")
	for _, rule := range cfg.AllowedRoutes {
		if rule.Method != "" && !strings.EqualFold(rule.Method, method) {
			continue
		}
		if matchSubRoutePattern(rule.Pattern, sub) {
			return true
		}
	}
	return false
}

// ArchivedFreezeMiddleware blocks mutating requests (423 Locked) on archived fests except
// deleting the fest and exact method+pattern routes declared in cfg.
// Unauthenticated requests are passed through without querying Postgres so they hit
// route-level authMiddleware (401) instead of leaking archived-fest existence (423 vs 401 oracle).
// Database errors fail closed with 503 Service Unavailable.
func ArchivedFreezeMiddleware(db *pgxpool.Pool, cfg ArchivedFreezeConfig) func(http.Handler) http.Handler {
	prefix := cfg.normalizedPrefix()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if db == nil || isAllowedWhenArchived(r.Method, r.URL.Path, cfg) {
				next.ServeHTTP(w, r)
				return
			}
			// Must run after auth/optionalAuth middleware: never query Postgres or return 423 pre-auth.
			userID, ok := auth.GetUserID(r.Context())
			if !ok || userID == "" {
				next.ServeHTTP(w, r)
				return
			}
			slug := strings.TrimPrefix(r.URL.Path, prefix)
			if idx := strings.IndexByte(slug, '/'); idx >= 0 {
				slug = slug[:idx]
			}
			slug = NormalizeSlug(slug)
			if slug == "" || slug == "mine" || slug == "check-slug" {
				next.ServeHTTP(w, r)
				return
			}
			// Chi param fallback if already matched.
			if p := chi.URLParam(r, "slug"); p != "" {
				slug = NormalizeSlug(p)
			}

			var (
				festID   string
				ownerID  string
				status   string
				isMember bool
			)
			err := db.QueryRow(r.Context(), `
				SELECT f.id::text, f.owner_id::text, f.status::text,
				       (f.owner_id = $2::uuid OR EXISTS (
				           SELECT 1 FROM fest_members fm
				           WHERE fm.fest_id = f.id AND fm.user_id = $2::uuid
				       ))
				FROM fests f
				WHERE f.slug = $1
			`, slug, userID).Scan(&festID, &ownerID, &status, &isMember)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					next.ServeHTTP(w, r)
					return
				}
				utils.ErrorJSON(w, http.StatusServiceUnavailable, "unable to verify fest archive status")
				return
			}
			// Only return 423 Locked to verified fest members/owner so non-members cannot probe
			// archived fest slugs via a 423-vs-403/404 oracle (SYS-HIGH-16).
			if status == StatusArchived && isMember {
				utils.ErrorJSON(w, http.StatusLocked, "fest is archived and frozen; post-event feedback submissions remain open")
				return
			}
			_, _ = festID, ownerID
			next.ServeHTTP(w, r)
		})
	}
}
