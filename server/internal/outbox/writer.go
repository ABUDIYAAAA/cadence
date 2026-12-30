package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrMissingQueueName = errors.New("outbox: queue_name is required")
	ErrMissingEventType = errors.New("outbox: event_type is required")
	ErrNilTx            = errors.New("outbox: transaction cannot be nil")
)

// Writer persists outbox events either inside an existing DB transaction or standalone.
type Writer struct {
	db *pgxpool.Pool
}

func NewWriter(db *pgxpool.Pool) *Writer {
	return &Writer{db: db}
}

// EnqueueTx inserts an outbox row inside the caller's PostgreSQL transaction so the
// business mutation and event commit or roll back atomically.
func (w *Writer) EnqueueTx(ctx context.Context, tx pgx.Tx, id, queueName, eventType string, payload any) error {
	if tx == nil {
		return ErrNilTx
	}
	id, raw, err := prepareEvent(id, queueName, eventType, payload)
	if err != nil {
		return err
	}
	const q = `
		INSERT INTO outbox_events (id, queue_name, event_type, payload)
		VALUES ($1, $2, $3, $4)
	`
	if _, err := tx.Exec(ctx, q, id, queueName, eventType, raw); err != nil {
		return fmt.Errorf("outbox insert in tx: %w", err)
	}
	return nil
}

// Enqueue inserts a standalone outbox row outside an existing transaction.
func (w *Writer) Enqueue(ctx context.Context, id, queueName, eventType string, payload any) error {
	if w == nil || w.db == nil {
		return errors.New("outbox: database pool is nil")
	}
	id, raw, err := prepareEvent(id, queueName, eventType, payload)
	if err != nil {
		return err
	}
	const q = `
		INSERT INTO outbox_events (id, queue_name, event_type, payload)
		VALUES ($1, $2, $3, $4)
	`
	if _, err := w.db.Exec(ctx, q, id, queueName, eventType, raw); err != nil {
		return fmt.Errorf("outbox insert: %w", err)
	}
	return nil
}

func prepareEvent(id, queueName, eventType string, payload any) (string, []byte, error) {
	if queueName == "" {
		return "", nil, ErrMissingQueueName
	}
	if eventType == "" {
		return "", nil, ErrMissingEventType
	}
	if id == "" {
		id = uuid.NewString()
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", nil, fmt.Errorf("marshal outbox payload: %w", err)
	}
	return id, raw, nil
}
