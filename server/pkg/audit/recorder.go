package audit

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Recorder is the lightweight abstraction packages use to record strongly-typed audit events.
// Production uses OutboxRecorder backed by the transactional outbox in PostgreSQL.
type Recorder interface {
	// RecordTx writes an audit event into the outbox inside the caller's DB transaction.
	// Callers should fail closed (rollback tx) when RecordTx returns an error.
	RecordTx(ctx context.Context, tx pgx.Tx, event Event) error

	// Record writes a standalone audit event into the outbox outside an existing transaction.
	Record(ctx context.Context, event Event) error
}
