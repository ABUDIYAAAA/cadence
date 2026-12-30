package audit

import (
	"context"

	"devclubxnst.com/cadence/internal/outbox"
	pkg "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
)

// QueueName is the durable RabbitMQ queue for strongly-typed audit events.
const QueueName = "cadence_audit_events"

// DLQName is the dead-letter queue for malformed or permanently failing audit events.
const DLQName = "cadence_audit_events.dlq"

// OutboxRecorder implements pkg/audit.Recorder by persisting events into outbox_events.
type OutboxRecorder struct {
	writer *outbox.Writer
}

func NewOutboxRecorder(writer *outbox.Writer) *OutboxRecorder {
	return &OutboxRecorder{writer: writer}
}

// RecordTx writes the normalized strongly-typed event inside the caller's DB transaction.
func (r *OutboxRecorder) RecordTx(ctx context.Context, tx pgx.Tx, event pkg.Event) error {
	if err := event.Normalize(ctx); err != nil {
		return err
	}
	return r.writer.EnqueueTx(ctx, tx, event.ID, QueueName, string(event.Action), event)
}

// Record writes a standalone strongly-typed event into outbox_events.
func (r *OutboxRecorder) Record(ctx context.Context, event pkg.Event) error {
	if err := event.Normalize(ctx); err != nil {
		return err
	}
	return r.writer.Enqueue(ctx, event.ID, QueueName, string(event.Action), event)
}
