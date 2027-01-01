package audit

import (
	"context"
	"log/slog"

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

// Emit builds, enriches (via context RequestMeta), and records a strongly-typed audit event.
// It is nil-safe on rec and logs any validation or persistence error via slog instead of dropping it.
func Emit[M Metadata](
	ctx context.Context,
	rec Recorder,
	festID, actorID string,
	action Action,
	targetType TargetType,
	targetID, description string,
	meta M,
) {
	if rec == nil {
		return
	}
	ev, err := NewEvent(action, targetType, targetID, description, meta)
	if err != nil {
		slog.Default().Warn("failed to construct audit event",
			slog.String("action", string(action)),
			slog.String("target_type", string(targetType)),
			slog.Any("error", err),
		)
		return
	}
	if festID != "" {
		f := festID
		ev.FestID = &f
	}
	if actorID != "" {
		a := actorID
		ev.Actor.ID = &a
	}
	EmitEvent(ctx, rec, nil, ev)
}

// EmitEvent records a pre-constructed audit event, logging failures consistently via logger (or slog.Default).
func EmitEvent(ctx context.Context, rec Recorder, logger *slog.Logger, ev Event) {
	if rec == nil {
		return
	}
	if err := rec.Record(ctx, ev); err != nil {
		if logger == nil {
			logger = slog.Default()
		}
		logger.Warn("failed to record audit event",
			slog.String("action", string(ev.Action)),
			slog.String("target_type", string(ev.TargetType)),
			slog.Any("error", err),
		)
	}
}
