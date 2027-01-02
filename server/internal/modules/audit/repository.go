package audit

import (
	"context"
	"fmt"
	"strings"
	"time"

	pkg "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LogEntry represents a persisted row from audit_logs.
type LogEntry struct {
	ID          string
	FestID      *string
	ActorID     *string
	ActorEmail  *string
	Action      string
	TargetType  string
	TargetID    *string
	Description string
	Metadata    []byte
	DeviceID    *string
	UserAgent   *string
	IPAddress   *string
	CreatedAt   time.Time
}

// FestLogFilter controls pagination and filtering for fest-scoped audit logs.
type FestLogFilter struct {
	Action       string
	ActionPrefix string
	ActorID      string
	TargetType   string
	From         *time.Time
	To           *time.Time
	Limit        int
	Offset       int
}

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

// ListByFest returns paginated, filtered audit log entries scoped strictly to festID.
func (r *Repository) ListByFest(ctx context.Context, festID string, filter FestLogFilter) ([]LogEntry, int64, error) {
	where := []string{"fest_id = $1"}
	args := []any{festID}
	argIdx := 2

	if filter.Action != "" {
		where = append(where, fmt.Sprintf("action = $%d", argIdx))
		args = append(args, filter.Action)
		argIdx++
	}
	if filter.ActionPrefix != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filter.ActionPrefix)
		where = append(where, fmt.Sprintf("action LIKE $%d ESCAPE '\\'", argIdx))
		args = append(args, escaped+"%")
		argIdx++
	}
	if filter.ActorID != "" {
		where = append(where, fmt.Sprintf("actor_id = $%d", argIdx))
		args = append(args, filter.ActorID)
		argIdx++
	}
	if filter.TargetType != "" {
		where = append(where, fmt.Sprintf("target_type = $%d", argIdx))
		args = append(args, filter.TargetType)
		argIdx++
	}
	if filter.From != nil {
		where = append(where, fmt.Sprintf("created_at >= $%d", argIdx))
		args = append(args, *filter.From)
		argIdx++
	}
	if filter.To != nil {
		where = append(where, fmt.Sprintf("created_at <= $%d", argIdx))
		args = append(args, *filter.To)
		argIdx++
	}

	whereSQL := strings.Join(where, " AND ")

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count fest audit logs: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	listSQL := fmt.Sprintf(`
		SELECT id, fest_id, actor_id, actor_email, action, target_type, target_id,
		       description, metadata, device_id, user_agent, ip_address, created_at
		FROM audit_logs
		WHERE %s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d
	`, whereSQL, argIdx, argIdx+1)
	args = append(args, limit, offset)

	rows, err := r.db.Query(ctx, listSQL, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list fest audit logs: %w", err)
	}
	defer rows.Close()

	entries := make([]LogEntry, 0)
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(
			&e.ID, &e.FestID, &e.ActorID, &e.ActorEmail, &e.Action, &e.TargetType, &e.TargetID,
			&e.Description, &e.Metadata, &e.DeviceID, &e.UserAgent, &e.IPAddress, &e.CreatedAt,
		); err != nil {
			return nil, 0, fmt.Errorf("scan fest audit log: %w", err)
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate fest audit logs: %w", err)
	}
	return entries, total, nil
}
