package audit

import (
	"context"
	"fmt"

	pkg "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Repository persists strongly-typed audit events into audit_logs idempotently.
type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

// Insert persists an audit event using its UUID primary key with ON CONFLICT (id) DO NOTHING
// so duplicate deliveries from RabbitMQ never create duplicate rows.
func (r *Repository) Insert(ctx context.Context, event pkg.Event) error {
	if err := event.Normalize(ctx); err != nil {
		return err
	}

	var actorEmail *string
	if event.Actor.Email != "" {
		e := event.Actor.Email
		actorEmail = &e
	}

	var metadata any
	if len(event.Metadata) > 0 {
		metadata = event.Metadata
	}

	const q = `
		INSERT INTO audit_logs (
			id, fest_id, actor_id, actor_email, action, target_type, target_id,
			description, metadata, device_id, user_agent, ip_address, created_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (id) DO NOTHING
	`
	_, err := r.db.Exec(ctx, q,
		event.ID,
		event.FestID,
		event.Actor.ID,
		actorEmail,
		string(event.Action),
		string(event.TargetType),
		event.TargetID,
		event.Description,
		metadata,
		event.DeviceID,
		event.UserAgent,
		event.IPAddress,
		event.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}
