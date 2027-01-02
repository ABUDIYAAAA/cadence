package worker

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	retentionBatchSize  = 5000
	retentionMaxBatches = 10
)

// RetentionGCWorker periodically prunes expired refresh_tokens (>7d), old
// canvasflow_webhook_events (>30d), and terminal failed outbox_events (>30d)
// in bounded batches to avoid long table locks and WAL spikes.
// audit_logs is intentionally preserved for compliance (SYS-LOW-11).
type RetentionGCWorker struct {
	db       *pgxpool.Pool
	interval time.Duration
	logger   *slog.Logger
}

func NewRetentionGCWorker(db *pgxpool.Pool, interval time.Duration, logger *slog.Logger) Worker {
	if interval <= 0 {
		interval = 6 * time.Hour
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RetentionGCWorker{
		db:       db,
		interval: interval,
		logger:   logger.With(slog.String("worker", "retention_gc")),
	}
}

func (w *RetentionGCWorker) Name() string { return "retention_gc" }

func (w *RetentionGCWorker) runOnce(ctx context.Context) {
	if w.db == nil {
		return
	}
	jobs := []struct {
		name  string
		query string
	}{
		{
			name: "refresh_tokens",
			query: `
				DELETE FROM refresh_tokens
				WHERE ctid IN (
					SELECT ctid FROM refresh_tokens
					WHERE expires_at < CURRENT_TIMESTAMP - INTERVAL '7 days'
					LIMIT $1
				)`,
		},
		{
			name: "canvasflow_webhook_events",
			query: `
				DELETE FROM canvasflow_webhook_events
				WHERE ctid IN (
					SELECT ctid FROM canvasflow_webhook_events
					WHERE received_at < CURRENT_TIMESTAMP - INTERVAL '30 days'
					LIMIT $1
				)`,
		},
		{
			name: "outbox_events_failed",
			query: `
				DELETE FROM outbox_events
				WHERE ctid IN (
					SELECT ctid FROM outbox_events
					WHERE failed_at IS NOT NULL AND failed_at < CURRENT_TIMESTAMP - INTERVAL '30 days'
					LIMIT $1
				)`,
		},
	}

	for _, j := range jobs {
		var total int64
		for batch := 0; batch < retentionMaxBatches; batch++ {
			if ctx.Err() != nil {
				return
			}
			tag, err := w.db.Exec(ctx, j.query, retentionBatchSize)
			if err != nil {
				if ctx.Err() == nil {
					w.logger.Warn("retention gc failed", slog.String("table", j.name), slog.Any("error", err))
				}
				break
			}
			n := tag.RowsAffected()
			total += n
			if n < retentionBatchSize {
				break
			}
		}
		if total > 0 {
			w.logger.Info("retention gc pruned rows", slog.String("table", j.name), slog.Int64("count", total))
		}
	}
}

func (w *RetentionGCWorker) Run(ctx context.Context) error {
	w.logger.Info("retention gc worker started", slog.Duration("interval", w.interval))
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
