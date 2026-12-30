package outbox

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"devclubxnst.com/cadence/pkg/amqpqueue"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	DefaultPollInterval  = 500 * time.Millisecond
	DefaultBatchSize     = 100
	DefaultRetention     = 7 * 24 * time.Hour
	DefaultPruneInterval = 1 * time.Hour
)

// RelayConfig controls polling, batching, and retention pruning for the outbox relay.
type RelayConfig struct {
	PollInterval  time.Duration
	BatchSize     int
	Retention     time.Duration
	PruneInterval time.Duration
	Logger        *slog.Logger
}

func (c RelayConfig) withDefaults() RelayConfig {
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.BatchSize <= 0 {
		c.BatchSize = DefaultBatchSize
	}
	if c.Retention <= 0 {
		c.Retention = DefaultRetention
	}
	if c.PruneInterval <= 0 {
		c.PruneInterval = DefaultPruneInterval
	}
	if c.Logger == nil {
		c.Logger = slog.Default().With(slog.String("component", "outbox_relay"))
	}
	return c
}

// Relay polls pending outbox_events using SELECT ... FOR UPDATE SKIP LOCKED, publishes
// them to RabbitMQ with publisher confirms, marks them published, and prunes old rows.
type Relay struct {
	db      *pgxpool.Pool
	brokers map[string]amqpqueue.Broker
	cfg     RelayConfig
}

func NewRelay(db *pgxpool.Pool, brokers map[string]amqpqueue.Broker, cfg RelayConfig) *Relay {
	copied := make(map[string]amqpqueue.Broker, len(brokers))
	for k, v := range brokers {
		copied[k] = v
	}
	return &Relay{
		db:      db,
		brokers: copied,
		cfg:     cfg.withDefaults(),
	}
}

// Name implements worker.Worker.
func (r *Relay) Name() string {
	return "outbox"
}

// Run polls and relays pending outbox rows until ctx is cancelled.
func (r *Relay) Run(ctx context.Context) error {
	pollTicker := time.NewTicker(r.cfg.PollInterval)
	defer pollTicker.Stop()

	pruneTicker := time.NewTicker(r.cfg.PruneInterval)
	defer pruneTicker.Stop()

	r.cfg.Logger.Info("outbox relay started",
		slog.Duration("poll_interval", r.cfg.PollInterval),
		slog.Int("batch_size", r.cfg.BatchSize),
		slog.Duration("retention", r.cfg.Retention),
	)

	// Drain any backlog immediately on startup.
	if _, err := r.ProcessBatch(ctx); err != nil && ctx.Err() == nil {
		r.cfg.Logger.Warn("initial outbox relay batch failed", slog.Any("error", err))
	}

	for {
		select {
		case <-ctx.Done():
			r.cfg.Logger.Info("outbox relay stopping")
			return nil
		case <-pollTicker.C:
			if _, err := r.ProcessBatch(ctx); err != nil && ctx.Err() == nil {
				r.cfg.Logger.Warn("outbox relay batch failed", slog.Any("error", err))
			}
		case <-pruneTicker.C:
			deleted, err := r.PrunePublished(ctx, r.cfg.Retention)
			if err != nil && ctx.Err() == nil {
				r.cfg.Logger.Warn("outbox prune failed", slog.Any("error", err))
			} else if deleted > 0 {
				r.cfg.Logger.Info("pruned published outbox events", slog.Int64("deleted", deleted))
			}
		}
	}
}

type pendingRow struct {
	id        string
	queueName string
	eventType string
	payload   []byte
}

// ProcessBatch claims up to BatchSize pending events using SKIP LOCKED, publishes each
// to its target broker, and records either published_at or an incremented retry attempt.
func (r *Relay) ProcessBatch(ctx context.Context) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin outbox relay tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const selectQ = `
		SELECT id, queue_name, event_type, payload
		FROM outbox_events
		WHERE published_at IS NULL
		ORDER BY created_at ASC
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`
	rows, err := tx.Query(ctx, selectQ, r.cfg.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("select pending outbox events: %w", err)
	}

	batch := make([]pendingRow, 0)
	for rows.Next() {
		var row pendingRow
		if err := rows.Scan(&row.id, &row.queueName, &row.eventType, &row.payload); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan outbox event: %w", err)
		}
		batch = append(batch, row)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("iterate outbox events: %w", err)
	}
	if len(batch) == 0 {
		return 0, nil
	}

	published := 0
	for _, row := range batch {
		broker, ok := r.brokers[row.queueName]
		var pubErr error
		if !ok || broker == nil {
			pubErr = fmt.Errorf("no broker registered for queue %q", row.queueName)
		} else {
			pubErr = broker.Publish(ctx, row.payload, amqpqueue.WithHeaders(map[string]any{
				"x-event-id":   row.id,
				"x-event-type": row.eventType,
			}))
		}

		if pubErr != nil {
			const failQ = `
				UPDATE outbox_events
				SET attempts = attempts + 1, last_error = $2
				WHERE id = $1
			`
			if _, err := tx.Exec(ctx, failQ, row.id, pubErr.Error()); err != nil {
				return published, fmt.Errorf("mark outbox failure: %w", err)
			}
			r.cfg.Logger.Warn("outbox publish failed",
				slog.String("event_id", row.id),
				slog.String("queue", row.queueName),
				slog.Any("error", pubErr),
			)
			continue
		}

		const markQ = `
			UPDATE outbox_events
			SET published_at = CURRENT_TIMESTAMP, last_error = NULL
			WHERE id = $1
		`
		if _, err := tx.Exec(ctx, markQ, row.id); err != nil {
			return published, fmt.Errorf("mark outbox published: %w", err)
		}
		published++
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit outbox relay tx: %w", err)
	}
	return published, nil
}

// PrunePublished deletes outbox rows published earlier than now - retention.
func (r *Relay) PrunePublished(ctx context.Context, retention time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-retention)
	const q = `
		DELETE FROM outbox_events
		WHERE published_at IS NOT NULL
		  AND published_at < $1
	`
	tag, err := r.db.Exec(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune published outbox events: %w", err)
	}
	return tag.RowsAffected(), nil
}
