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
	DefaultLeaseDuration = 30 * time.Second
	DefaultMaxAttempts   = 10
	DefaultBaseBackoff   = 1 * time.Second
	DefaultMaxBackoff    = 5 * time.Minute
)

// RelayConfig controls polling, batching, claim leases, retry backoff, and retention pruning.
type RelayConfig struct {
	PollInterval  time.Duration
	BatchSize     int
	Retention     time.Duration
	PruneInterval time.Duration
	LeaseDuration time.Duration
	MaxAttempts   int
	BaseBackoff   time.Duration
	MaxBackoff    time.Duration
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
	if c.LeaseDuration <= 0 {
		c.LeaseDuration = DefaultLeaseDuration
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = DefaultMaxAttempts
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = DefaultBaseBackoff
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = DefaultMaxBackoff
	}
	if c.MaxBackoff < c.BaseBackoff {
		c.MaxBackoff = c.BaseBackoff
	}
	if c.Logger == nil {
		c.Logger = slog.Default().With(slog.String("component", "outbox_relay"))
	}
	return c
}

// Relay claims due outbox_events using a short lease (FOR UPDATE SKIP LOCKED), publishes
// them to RabbitMQ outside any Postgres transaction, and applies exponential backoff +
// terminal dead-lettering (failed_at) so poison rows never head-of-line block healthy events.
type Relay struct {
	db               *pgxpool.Pool
	brokers          map[string]amqpqueue.Broker
	registeredQueues []string
	cfg              RelayConfig
}

func NewRelay(db *pgxpool.Pool, brokers map[string]amqpqueue.Broker, cfg RelayConfig) *Relay {
	copied := make(map[string]amqpqueue.Broker, len(brokers))
	queues := make([]string, 0, len(brokers))
	for k, v := range brokers {
		copied[k] = v
		if v != nil {
			queues = append(queues, k)
		}
	}
	return &Relay{
		db:               db,
		brokers:          copied,
		registeredQueues: queues,
		cfg:              cfg.withDefaults(),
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
		slog.Duration("lease_duration", r.cfg.LeaseDuration),
		slog.Int("max_attempts", r.cfg.MaxAttempts),
		slog.Duration("retention", r.cfg.Retention),
	)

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

type claimedRow struct {
	id        string
	queueName string
	eventType string
	payload   []byte
	attempts  int
}

// ProcessBatch claims up to BatchSize due events with a lease in a fast single-statement CTE,
// publishes each outside any DB transaction, and updates each row's published_at or backoff/failed_at.
func (r *Relay) ProcessBatch(ctx context.Context) (int, error) {
	batch, err := r.claimBatch(ctx)
	if err != nil {
		return 0, err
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
			if err := r.recordFailure(ctx, row, pubErr); err != nil {
				return published, err
			}
			continue
		}

		if err := r.markPublished(ctx, row.id); err != nil {
			return published, err
		}
		published++
	}

	return published, nil
}

func (r *Relay) claimBatch(ctx context.Context) ([]claimedRow, error) {
	if len(r.registeredQueues) == 0 {
		return nil, nil
	}
	const claimQ = `
		WITH claimed AS (
			SELECT id
			FROM outbox_events
			WHERE published_at IS NULL
			  AND failed_at IS NULL
			  AND queue_name = ANY($3::text[])
			  AND next_attempt_at <= CURRENT_TIMESTAMP
			  AND (locked_until IS NULL OR locked_until < CURRENT_TIMESTAMP)
			ORDER BY next_attempt_at ASC, created_at ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE outbox_events o
		SET locked_until = CURRENT_TIMESTAMP + ($2 * INTERVAL '1 millisecond'),
		    attempts = o.attempts + 1
		FROM claimed
		WHERE o.id = claimed.id
		RETURNING o.id, o.queue_name, o.event_type, o.payload, o.attempts
	`
	rows, err := r.db.Query(ctx, claimQ, r.cfg.BatchSize, r.cfg.LeaseDuration.Milliseconds(), r.registeredQueues)
	if err != nil {
		return nil, fmt.Errorf("claim outbox events: %w", err)
	}
	defer rows.Close()

	batch := make([]claimedRow, 0)
	for rows.Next() {
		var row claimedRow
		if err := rows.Scan(&row.id, &row.queueName, &row.eventType, &row.payload, &row.attempts); err != nil {
			return nil, fmt.Errorf("scan claimed outbox event: %w", err)
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed outbox events: %w", err)
	}
	return batch, nil
}

func (r *Relay) markPublished(ctx context.Context, id string) error {
	const q = `
		UPDATE outbox_events
		SET published_at = CURRENT_TIMESTAMP,
		    locked_until = NULL,
		    last_error = NULL
		WHERE id = $1
	`
	if _, err := r.db.Exec(ctx, q, id); err != nil {
		return fmt.Errorf("mark outbox published: %w", err)
	}
	return nil
}

func (r *Relay) recordFailure(ctx context.Context, row claimedRow, pubErr error) error {
	// claimBatch already incremented attempts atomically when acquiring the lease.
	nextAttempts := row.attempts
	if nextAttempts >= r.cfg.MaxAttempts {
		const deadLetterQ = `
			UPDATE outbox_events
			SET attempts = $2,
			    last_error = $3,
			    locked_until = NULL,
			    failed_at = CURRENT_TIMESTAMP
			WHERE id = $1
		`
		if _, err := r.db.Exec(ctx, deadLetterQ, row.id, nextAttempts, pubErr.Error()); err != nil {
			return fmt.Errorf("dead-letter outbox event: %w", err)
		}
		r.cfg.Logger.Error("outbox event permanently failed after max attempts",
			slog.String("event_id", row.id),
			slog.String("queue", row.queueName),
			slog.Int("attempts", nextAttempts),
			slog.Any("error", pubErr),
		)
		return nil
	}

	nextAt := time.Now().UTC().Add(r.backoffFor(nextAttempts))
	const retryQ = `
		UPDATE outbox_events
		SET attempts = $2,
		    last_error = $3,
		    locked_until = NULL,
		    next_attempt_at = $4
		WHERE id = $1
	`
	if _, err := r.db.Exec(ctx, retryQ, row.id, nextAttempts, pubErr.Error(), nextAt); err != nil {
		return fmt.Errorf("schedule outbox retry: %w", err)
	}
	r.cfg.Logger.Warn("outbox publish failed; scheduled retry",
		slog.String("event_id", row.id),
		slog.String("queue", row.queueName),
		slog.Int("attempts", nextAttempts),
		slog.Time("next_attempt_at", nextAt),
		slog.Any("error", pubErr),
	)
	return nil
}

func (r *Relay) backoffFor(attempt int) time.Duration {
	if attempt <= 1 {
		return r.cfg.BaseBackoff
	}
	delay := r.cfg.BaseBackoff
	for i := 1; i < attempt; i++ {
		if delay >= r.cfg.MaxBackoff/2 {
			return r.cfg.MaxBackoff
		}
		delay *= 2
	}
	if delay > r.cfg.MaxBackoff {
		return r.cfg.MaxBackoff
	}
	return delay
}

// PrunePublished deletes outbox rows published earlier than now - retention.
// Terminal failed rows (failed_at IS NOT NULL) are retained for 30 days by worker.RetentionGCWorker
// so operators have time to inspect and replay them.
func (r *Relay) PrunePublished(ctx context.Context, retention time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-retention)
	const q = `
		DELETE FROM outbox_events
		WHERE published_at IS NOT NULL AND published_at < $1
	`
	tag, err := r.db.Exec(ctx, q, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune published outbox events: %w", err)
	}
	return tag.RowsAffected(), nil
}
