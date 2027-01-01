package fests

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ArchiveExpiredFests transitions active fests to 'archived' 48 hours after their end_date.
func (r *Repository) ArchiveExpiredFests(ctx context.Context) (int64, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE fests
		SET status = 'archived', updated_at = CURRENT_TIMESTAMP
		WHERE status = 'active'
		  AND end_date IS NOT NULL
		  AND end_date <= CURRENT_TIMESTAMP - INTERVAL '48 hours'
	`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// AutoArchiveWorker periodically checks for active fests that ended more than 48 hours ago
// and archives them automatically.
type AutoArchiveWorker struct {
	repo     *Repository
	interval time.Duration
	logger   *slog.Logger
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

func (w *AutoArchiveWorker) Name() string { return "fest_auto_archive" }

func (w *AutoArchiveWorker) Run(ctx context.Context) error {
	w.logger.Info("fest auto-archive worker started", slog.Duration("interval", w.interval))
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	if n, err := w.repo.ArchiveExpiredFests(ctx); err == nil && n > 0 {
		w.logger.Info("auto-archived expired fests", slog.Int64("count", n))
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			n, err := w.repo.ArchiveExpiredFests(ctx)
			if err != nil && ctx.Err() == nil {
				w.logger.Warn("fest auto-archive sweep failed", slog.Any("error", err))
			} else if n > 0 {
				w.logger.Info("auto-archived expired fests", slog.Int64("count", n))
			}
		}
	}
}

// ArchivedFreezeConfig declares the fest route mount prefix and any sub-route prefixes
// owned by other modules that remain writable while a fest is archived.
type ArchivedFreezeConfig struct {
	FestPathPrefix     string   // e.g. "/api/v3/fests/"
	AllowedSubPrefixes []string // e.g. []string{"/forms"}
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

// isAllowedWhenArchived returns true for read-only requests, fest restore/delete,
// and any sub-route prefixes explicitly exempted by ArchivedFreezeConfig.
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
		// Allow PATCH /fests/{slug} (bring back to draft) and DELETE /fests/{slug}.
		return method == http.MethodPatch || method == http.MethodDelete
	}
	sub := "/" + strings.TrimSuffix(parts[1], "/")
	for _, allowed := range cfg.AllowedSubPrefixes {
		clean := "/" + strings.Trim(strings.TrimSpace(allowed), "/")
		if clean == "/" {
			continue
		}
		if sub == clean || strings.HasPrefix(sub, clean+"/") {
			return true
		}
	}
	return false
}

// ArchivedFreezeMiddleware blocks mutating requests (423 Locked) on archived fests except
// bringing the fest back to draft and any sub-route prefixes declared in cfg.
func ArchivedFreezeMiddleware(db *pgxpool.Pool, cfg ArchivedFreezeConfig) func(http.Handler) http.Handler {
	prefix := cfg.normalizedPrefix()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if db == nil || isAllowedWhenArchived(r.Method, r.URL.Path, cfg) {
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

			var status string
			err := db.QueryRow(r.Context(), `SELECT status::text FROM fests WHERE slug = $1`, slug).Scan(&status)
			if err == nil && status == StatusArchived {
				utils.ErrorJSON(w, http.StatusLocked, "fest is archived and frozen; restore it to draft to edit data (post-event feedback forms remain open)")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
