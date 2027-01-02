package canvasflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"devclubxnst.com/cadence/internal/outbox"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db           *pgxpool.Pool
	outboxWriter *outbox.Writer
}

func NewRepository(db *pgxpool.Pool, outboxWriter *outbox.Writer) *Repository {
	return &Repository{db: db, outboxWriter: outboxWriter}
}

// --- Connections ---

func (r *Repository) CreateConnection(ctx context.Context, conn Connection) (*Connection, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create canvasflow connection tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// If a connection for this scope is in needs_reconnect, update it in place so all
	// bound canvasflow_forms.connection_id references remain intact (SYS-HIGH-08).
	var existingID, existingStatus string
	var lookupErr error
	if conn.Scope == ConnectionScopeFest && conn.FestID != nil {
		lookupErr = tx.QueryRow(ctx, `
			SELECT id::text, status FROM canvasflow_connections
			WHERE scope = 'fest' AND fest_id = $1::uuid AND status <> 'disconnected'
			FOR UPDATE
		`, *conn.FestID).Scan(&existingID, &existingStatus)
	} else {
		lookupErr = tx.QueryRow(ctx, `
			SELECT id::text, status FROM canvasflow_connections
			WHERE scope = 'user' AND owner_user_id = $1::uuid AND status <> 'disconnected'
			FOR UPDATE
		`, conn.OwnerUserID).Scan(&existingID, &existingStatus)
	}

	var out Connection
	if lookupErr == nil {
		if existingStatus != ConnectionStatusNeedsReconnect {
			return nil, ErrAlreadyConnected
		}
		err = tx.QueryRow(ctx, `
			UPDATE canvasflow_connections
			SET owner_user_id = $2::uuid,
			    canvasflow_user_id = $3,
			    canvasflow_kael_id = $4,
			    kael_mismatch = $5,
			    scopes = $6,
			    access_token_enc = $7,
			    refresh_token_enc = $8,
			    expires_at = $9,
			    last_refreshed_at = CURRENT_TIMESTAMP,
			    status = 'active',
			    updated_at = CURRENT_TIMESTAMP
			WHERE id = $1::uuid
			RETURNING id, scope, fest_id, owner_user_id, canvasflow_user_id, canvasflow_kael_id,
			          kael_mismatch, scopes, access_token_enc, refresh_token_enc,
			          expires_at, last_refreshed_at, status, created_at, updated_at
		`, existingID, conn.OwnerUserID, conn.CanvasFlowUserID, conn.CanvasFlowKaelID,
			conn.KaelMismatch, conn.Scopes, conn.AccessTokenEnc, conn.RefreshTokenEnc, conn.ExpiresAt,
		).Scan(
			&out.ID, &out.Scope, &out.FestID, &out.OwnerUserID, &out.CanvasFlowUserID, &out.CanvasFlowKaelID,
			&out.KaelMismatch, &out.Scopes, &out.AccessTokenEnc, &out.RefreshTokenEnc,
			&out.ExpiresAt, &out.LastRefreshedAt, &out.Status, &out.CreatedAt, &out.UpdatedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("reconnect canvasflow connection: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit reconnect canvasflow connection tx: %w", err)
		}
		return &out, nil
	}
	if !errors.Is(lookupErr, pgx.ErrNoRows) {
		return nil, fmt.Errorf("lookup existing canvasflow connection: %w", lookupErr)
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO canvasflow_connections (
			scope, fest_id, owner_user_id, canvasflow_user_id, canvasflow_kael_id,
			kael_mismatch, scopes, access_token_enc, refresh_token_enc,
			expires_at, last_refreshed_at, status
		)
		VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10, CURRENT_TIMESTAMP, 'active')
		RETURNING id, scope, fest_id, owner_user_id, canvasflow_user_id, canvasflow_kael_id,
		          kael_mismatch, scopes, access_token_enc, refresh_token_enc,
		          expires_at, last_refreshed_at, status, created_at, updated_at
	`, conn.Scope, conn.FestID, conn.OwnerUserID, conn.CanvasFlowUserID, conn.CanvasFlowKaelID,
		conn.KaelMismatch, conn.Scopes, conn.AccessTokenEnc, conn.RefreshTokenEnc, conn.ExpiresAt,
	).Scan(
		&out.ID, &out.Scope, &out.FestID, &out.OwnerUserID, &out.CanvasFlowUserID, &out.CanvasFlowKaelID,
		&out.KaelMismatch, &out.Scopes, &out.AccessTokenEnc, &out.RefreshTokenEnc,
		&out.ExpiresAt, &out.LastRefreshedAt, &out.Status, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrAlreadyConnected
		}
		return nil, fmt.Errorf("insert canvasflow connection: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create canvasflow connection tx: %w", err)
	}
	return &out, nil
}

func (r *Repository) GetConnectionByID(ctx context.Context, id string) (*Connection, error) {
	var c Connection
	err := r.db.QueryRow(ctx, `
		SELECT id, scope, fest_id, owner_user_id, canvasflow_user_id, canvasflow_kael_id,
		       kael_mismatch, scopes, access_token_enc, refresh_token_enc,
		       expires_at, last_refreshed_at, status, created_at, updated_at
		FROM canvasflow_connections
		WHERE id = $1::uuid
	`, id).Scan(
		&c.ID, &c.Scope, &c.FestID, &c.OwnerUserID, &c.CanvasFlowUserID, &c.CanvasFlowKaelID,
		&c.KaelMismatch, &c.Scopes, &c.AccessTokenEnc, &c.RefreshTokenEnc,
		&c.ExpiresAt, &c.LastRefreshedAt, &c.Status, &c.CreatedAt, &c.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrConnectionNotFound
		}
		return nil, fmt.Errorf("get canvasflow connection: %w", err)
	}
	return &c, nil
}

func (r *Repository) ListConnectionsForUserAndFest(ctx context.Context, userID string, festID *string) ([]Connection, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, scope, fest_id, owner_user_id, canvasflow_user_id, canvasflow_kael_id,
		       kael_mismatch, scopes, expires_at, last_refreshed_at, status, created_at, updated_at
		FROM canvasflow_connections
		WHERE status <> 'disconnected'
		  AND (
		      (scope = 'user' AND owner_user_id = $1::uuid)
		      OR ($2::uuid IS NOT NULL AND scope = 'fest' AND fest_id = $2::uuid)
		  )
		ORDER BY scope ASC, created_at DESC
	`, userID, festID)
	if err != nil {
		return nil, fmt.Errorf("list canvasflow connections: %w", err)
	}
	defer rows.Close()

	out := make([]Connection, 0)
	for rows.Next() {
		var c Connection
		if err := rows.Scan(
			&c.ID, &c.Scope, &c.FestID, &c.OwnerUserID, &c.CanvasFlowUserID, &c.CanvasFlowKaelID,
			&c.KaelMismatch, &c.Scopes, &c.ExpiresAt, &c.LastRefreshedAt, &c.Status, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan canvasflow connection: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *Repository) MarkConnectionDisconnected(ctx context.Context, id string) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE canvasflow_connections
		SET status = 'disconnected',
		    access_token_enc = ''::bytea,
		    refresh_token_enc = ''::bytea,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
	`, id)
	if err != nil {
		return fmt.Errorf("mark canvasflow connection disconnected: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrConnectionNotFound
	}
	return nil
}

func (r *Repository) ListConnectionsNeedingKeepalive(ctx context.Context, olderThan time.Duration) ([]string, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	rows, err := r.db.Query(ctx, `
		SELECT id::text
		FROM canvasflow_connections
		WHERE status = 'active' AND last_refreshed_at < $1
		ORDER BY last_refreshed_at ASC
		LIMIT 100
	`, cutoff)
	if err != nil {
		return nil, fmt.Errorf("list stale canvasflow connections: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// --- Forms ---

func (r *Repository) CreateForm(ctx context.Context, f Form) (*Form, error) {
	mappingsRaw, err := json.Marshal(f.FieldMappings)
	if err != nil {
		return nil, fmt.Errorf("marshal field mappings: %w", err)
	}
	schemaRaw := f.SchemaJSON
	if len(schemaRaw) == 0 {
		schemaRaw = json.RawMessage("{}")
	}

	var out Form
	var outMappings []byte
	err = r.db.QueryRow(ctx, `
		INSERT INTO canvasflow_forms (
			fest_id, event_id, connection_id, remote_form_id, title, builder_url,
			purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
			auto_sync_action, field_mappings_json, created_by
		)
		VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		RETURNING id, fest_id, event_id, connection_id, remote_form_id, title, builder_url,
		          purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
		          auto_sync_action, field_mappings_json, created_by, created_at, updated_at
	`, f.FestID, f.EventID, f.ConnectionID, f.RemoteFormID, f.Title, f.BuilderURL,
		f.Purpose, f.AccessMode, f.IsActive, f.Deadline, schemaRaw, f.SchemaSyncedAt,
		f.AutoSyncAction, mappingsRaw, f.CreatedBy,
	).Scan(
		&out.ID, &out.FestID, &out.EventID, &out.ConnectionID, &out.RemoteFormID, &out.Title, &out.BuilderURL,
		&out.Purpose, &out.AccessMode, &out.IsActive, &out.Deadline, &out.SchemaJSON, &out.SchemaSyncedAt,
		&out.AutoSyncAction, &outMappings, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert canvasflow form: %w", err)
	}
	_ = json.Unmarshal(outMappings, &out.FieldMappings)
	return &out, nil
}

func (r *Repository) ListFormsByFest(ctx context.Context, festID string, eventID *string) ([]Form, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, fest_id, event_id, connection_id, remote_form_id, title, builder_url,
		       purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
		       auto_sync_action, field_mappings_json, created_by, created_at, updated_at
		FROM canvasflow_forms
		WHERE fest_id = $1::uuid
		  AND ($2::uuid IS NULL OR event_id = $2::uuid)
		ORDER BY created_at DESC
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("list canvasflow forms: %w", err)
	}
	defer rows.Close()

	out := make([]Form, 0)
	for rows.Next() {
		var f Form
		var mappingsRaw []byte
		if err := rows.Scan(
			&f.ID, &f.FestID, &f.EventID, &f.ConnectionID, &f.RemoteFormID, &f.Title, &f.BuilderURL,
			&f.Purpose, &f.AccessMode, &f.IsActive, &f.Deadline, &f.SchemaJSON, &f.SchemaSyncedAt,
			&f.AutoSyncAction, &mappingsRaw, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan canvasflow form: %w", err)
		}
		_ = json.Unmarshal(mappingsRaw, &f.FieldMappings)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) GetFormByID(ctx context.Context, festID, formID string) (*Form, error) {
	var f Form
	var mappingsRaw []byte
	err := r.db.QueryRow(ctx, `
		SELECT id, fest_id, event_id, connection_id, remote_form_id, title, builder_url,
		       purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
		       auto_sync_action, field_mappings_json, created_by, created_at, updated_at
		FROM canvasflow_forms
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, formID).Scan(
		&f.ID, &f.FestID, &f.EventID, &f.ConnectionID, &f.RemoteFormID, &f.Title, &f.BuilderURL,
		&f.Purpose, &f.AccessMode, &f.IsActive, &f.Deadline, &f.SchemaJSON, &f.SchemaSyncedAt,
		&f.AutoSyncAction, &mappingsRaw, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFormNotFound
		}
		return nil, fmt.Errorf("get canvasflow form: %w", err)
	}
	_ = json.Unmarshal(mappingsRaw, &f.FieldMappings)
	return &f, nil
}

func (r *Repository) GetFormsByRemoteID(ctx context.Context, remoteFormID string) ([]Form, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, fest_id, event_id, connection_id, remote_form_id, title, builder_url,
		       purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
		       auto_sync_action, field_mappings_json, created_by, created_at, updated_at
		FROM canvasflow_forms
		WHERE remote_form_id = $1
		  AND is_active = TRUE
		  AND (deadline IS NULL OR deadline > CURRENT_TIMESTAMP)
	`, remoteFormID)
	if err != nil {
		return nil, fmt.Errorf("get canvasflow forms by remote id: %w", err)
	}
	defer rows.Close()

	var out []Form
	for rows.Next() {
		var f Form
		var mappingsRaw []byte
		if err := rows.Scan(
			&f.ID, &f.FestID, &f.EventID, &f.ConnectionID, &f.RemoteFormID, &f.Title, &f.BuilderURL,
			&f.Purpose, &f.AccessMode, &f.IsActive, &f.Deadline, &f.SchemaJSON, &f.SchemaSyncedAt,
			&f.AutoSyncAction, &mappingsRaw, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(mappingsRaw, &f.FieldMappings)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) ListActiveFormsForReconcile(ctx context.Context) ([]Form, error) {
	rows, err := r.db.Query(ctx, `
		SELECT f.id, f.fest_id, f.event_id, f.connection_id, f.remote_form_id, f.title, f.builder_url,
		       f.purpose, f.access_mode, f.is_active, f.deadline, f.schema_json, f.schema_synced_at,
		       f.auto_sync_action, f.field_mappings_json, f.created_by, f.created_at, f.updated_at
		FROM canvasflow_forms f
		JOIN canvasflow_connections c ON c.id = f.connection_id
		WHERE f.is_active = TRUE
		  AND c.status = 'active'
		  AND (f.deadline IS NULL OR f.deadline > CURRENT_TIMESTAMP)
		ORDER BY f.updated_at DESC
		LIMIT 200
	`)
	if err != nil {
		return nil, fmt.Errorf("list active forms for reconcile: %w", err)
	}
	defer rows.Close()

	var out []Form
	for rows.Next() {
		var f Form
		var mappingsRaw []byte
		if err := rows.Scan(
			&f.ID, &f.FestID, &f.EventID, &f.ConnectionID, &f.RemoteFormID, &f.Title, &f.BuilderURL,
			&f.Purpose, &f.AccessMode, &f.IsActive, &f.Deadline, &f.SchemaJSON, &f.SchemaSyncedAt,
			&f.AutoSyncAction, &mappingsRaw, &f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(mappingsRaw, &f.FieldMappings)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) UpdateForm(ctx context.Context, f Form) (*Form, error) {
	mappingsRaw, err := json.Marshal(f.FieldMappings)
	if err != nil {
		return nil, err
	}
	var out Form
	var outMappings []byte
	err = r.db.QueryRow(ctx, `
		UPDATE canvasflow_forms
		SET title = $3, event_id = $4, connection_id = $5::uuid, purpose = $6, access_mode = $7, is_active = $8,
		    deadline = $9, auto_sync_action = $10, field_mappings_json = $11, created_by = $12, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND id = $2::uuid
		RETURNING id, fest_id, event_id, connection_id, remote_form_id, title, builder_url,
		          purpose, access_mode, is_active, deadline, schema_json, schema_synced_at,
		          auto_sync_action, field_mappings_json, created_by, created_at, updated_at
	`, f.FestID, f.ID, f.Title, f.EventID, f.ConnectionID, f.Purpose, f.AccessMode, f.IsActive,
		f.Deadline, f.AutoSyncAction, mappingsRaw, f.CreatedBy,
	).Scan(
		&out.ID, &out.FestID, &out.EventID, &out.ConnectionID, &out.RemoteFormID, &out.Title, &out.BuilderURL,
		&out.Purpose, &out.AccessMode, &out.IsActive, &out.Deadline, &out.SchemaJSON, &out.SchemaSyncedAt,
		&out.AutoSyncAction, &outMappings, &out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrFormNotFound
		}
		return nil, fmt.Errorf("update canvasflow form: %w", err)
	}
	_ = json.Unmarshal(outMappings, &out.FieldMappings)
	return &out, nil
}

func (r *Repository) UpdateFormSchema(ctx context.Context, formID string, schemaJSON json.RawMessage) error {
	_, err := r.db.Exec(ctx, `
		UPDATE canvasflow_forms
		SET schema_json = $2, schema_synced_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
	`, formID, schemaJSON)
	return err
}

func (r *Repository) DeactivateForm(ctx context.Context, formID string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE canvasflow_forms
		SET is_active = FALSE, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
	`, formID)
	return err
}

func (r *Repository) DeleteForm(ctx context.Context, festID, formID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM canvasflow_forms
		WHERE fest_id = $1::uuid AND id = $2::uuid
	`, festID, formID)
	if err != nil {
		return fmt.Errorf("delete canvasflow form: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrFormNotFound
	}
	return nil
}

// --- Webhooks (Atomic Idempotent Ingest + Outbox Enqueue) ---

func (r *Repository) RecordWebhookAndEnqueueSync(ctx context.Context, ev *WebhookEvent, rawPayload []byte) (inserted bool, err error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin webhook ingest tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO canvasflow_webhook_events (event_id, event_type, remote_form_id, remote_response_id, payload_json)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (event_id) DO NOTHING
	`, ev.ID, ev.Type, ev.Data.FormID, ev.Data.ResponseID, rawPayload)
	if err != nil {
		return false, fmt.Errorf("insert canvasflow webhook event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Redelivery: already persisted.
		return false, tx.Commit(ctx)
	}

	if ev.Type == "response.created" && ev.Data.FormID != "" && ev.Data.ResponseID != "" && r.outboxWriter != nil {
		job := SyncJob{
			EventID:          ev.ID,
			RemoteFormID:     ev.Data.FormID,
			RemoteResponseID: ev.Data.ResponseID,
		}
		if err := r.outboxWriter.EnqueueTx(ctx, tx, uuid.NewString(), SyncQueueName, "canvasflow.response_sync", job); err != nil {
			return false, fmt.Errorf("enqueue canvasflow sync outbox event: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit webhook ingest tx: %w", err)
	}
	return true, nil
}

func (r *Repository) MarkWebhookProcessed(ctx context.Context, eventID string) error {
	if eventID == "" {
		return nil
	}
	_, err := r.db.Exec(ctx, `UPDATE canvasflow_webhook_events SET processed_at = CURRENT_TIMESTAMP WHERE event_id = $1`, eventID)
	return err
}

// --- Responses ---

func (r *Repository) UpsertResponse(ctx context.Context, rec ResponseRecord) (*ResponseRecord, error) {
	var out ResponseRecord
	err := r.db.QueryRow(ctx, `
		INSERT INTO canvasflow_responses (
			form_id, fest_id, remote_response_id, external_id, user_id, team_id,
			answers_json, files_json, shortlist_status, shortlist_note,
			sync_status, sync_error, submitted_at
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (form_id, remote_response_id) DO UPDATE
		SET answers_json = EXCLUDED.answers_json,
		    files_json   = EXCLUDED.files_json,
		    updated_at   = CURRENT_TIMESTAMP
		RETURNING id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
		          answers_json, files_json, shortlist_status, shortlist_note,
		          sync_status, sync_error, submitted_at, created_at, updated_at
	`, rec.FormID, rec.FestID, rec.RemoteResponseID, rec.ExternalID, rec.UserID, rec.TeamID,
		rec.AnswersJSON, rec.FilesJSON, rec.ShortlistStatus, rec.ShortlistNote,
		rec.SyncStatus, rec.SyncError, rec.SubmittedAt,
	).Scan(
		&out.ID, &out.FormID, &out.FestID, &out.RemoteResponseID, &out.ExternalID, &out.UserID, &out.TeamID,
		&out.AnswersJSON, &out.FilesJSON, &out.ShortlistStatus, &out.ShortlistNote,
		&out.SyncStatus, &out.SyncError, &out.SubmittedAt, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("upsert canvasflow response: %w", err)
	}
	return &out, nil
}

func (r *Repository) UpdateResponseSyncStatus(ctx context.Context, responseID, status string, syncErr *string, resolvedUserID *string) error {
	_, err := r.db.Exec(ctx, `
		UPDATE canvasflow_responses
		SET sync_status = $2,
		    sync_error  = $3,
		    user_id     = COALESCE($4::uuid, user_id),
		    updated_at  = CURRENT_TIMESTAMP
		WHERE id = $1::uuid
	`, responseID, status, syncErr, resolvedUserID)
	return err
}

func (r *Repository) ListResponses(ctx context.Context, festID, formID, shortlistFilter, syncFilter string, limit, offset int) ([]ResponseRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := r.db.Query(ctx, `
		SELECT id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
		       answers_json, files_json, shortlist_status, shortlist_note,
		       sync_status, sync_error, submitted_at, created_at, updated_at
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid
		  AND ($3 = '' OR shortlist_status = $3)
		  AND ($4 = '' OR sync_status = $4)
		ORDER BY submitted_at DESC
		LIMIT $5 OFFSET $6
	`, festID, formID, shortlistFilter, syncFilter, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list canvasflow responses: %w", err)
	}
	defer rows.Close()

	out := make([]ResponseRecord, 0)
	for rows.Next() {
		var rec ResponseRecord
		if err := rows.Scan(
			&rec.ID, &rec.FormID, &rec.FestID, &rec.RemoteResponseID, &rec.ExternalID, &rec.UserID, &rec.TeamID,
			&rec.AnswersJSON, &rec.FilesJSON, &rec.ShortlistStatus, &rec.ShortlistNote,
			&rec.SyncStatus, &rec.SyncError, &rec.SubmittedAt, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan canvasflow response: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (r *Repository) GetResponseByID(ctx context.Context, festID, formID, responseID string) (*ResponseRecord, error) {
	var rec ResponseRecord
	err := r.db.QueryRow(ctx, `
		SELECT id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
		       answers_json, files_json, shortlist_status, shortlist_note,
		       sync_status, sync_error, submitted_at, created_at, updated_at
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid AND id = $3::uuid
	`, festID, formID, responseID).Scan(
		&rec.ID, &rec.FormID, &rec.FestID, &rec.RemoteResponseID, &rec.ExternalID, &rec.UserID, &rec.TeamID,
		&rec.AnswersJSON, &rec.FilesJSON, &rec.ShortlistStatus, &rec.ShortlistNote,
		&rec.SyncStatus, &rec.SyncError, &rec.SubmittedAt, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrResponseNotFound
		}
		return nil, fmt.Errorf("get canvasflow response: %w", err)
	}
	return &rec, nil
}

func (r *Repository) UpdateResponseShortlist(ctx context.Context, festID, formID, responseID, status, note string) (*ResponseRecord, error) {
	var rec ResponseRecord
	err := r.db.QueryRow(ctx, `
		UPDATE canvasflow_responses
		SET shortlist_status = $4, shortlist_note = $5, updated_at = CURRENT_TIMESTAMP
		WHERE fest_id = $1::uuid AND form_id = $2::uuid AND id = $3::uuid
		RETURNING id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
		          answers_json, files_json, shortlist_status, shortlist_note,
		          sync_status, sync_error, submitted_at, created_at, updated_at
	`, festID, formID, responseID, status, note).Scan(
		&rec.ID, &rec.FormID, &rec.FestID, &rec.RemoteResponseID, &rec.ExternalID, &rec.UserID, &rec.TeamID,
		&rec.AnswersJSON, &rec.FilesJSON, &rec.ShortlistStatus, &rec.ShortlistNote,
		&rec.SyncStatus, &rec.SyncError, &rec.SubmittedAt, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrResponseNotFound
		}
		return nil, fmt.Errorf("update canvasflow response shortlist: %w", err)
	}
	return &rec, nil
}

func (r *Repository) ListResponsesForImport(ctx context.Context, festID, formID string, responseIDs []string, onlyShortlisted bool) ([]ResponseRecord, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if len(responseIDs) > 0 {
		rows, err = r.db.Query(ctx, `
			SELECT id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
			       answers_json, files_json, shortlist_status, shortlist_note,
			       sync_status, sync_error, submitted_at, created_at, updated_at
			FROM canvasflow_responses
			WHERE fest_id = $1::uuid AND form_id = $2::uuid
			  AND id = ANY($3::uuid[])
			ORDER BY submitted_at ASC
		`, festID, formID, responseIDs)
	} else if onlyShortlisted {
		rows, err = r.db.Query(ctx, `
			SELECT id, form_id, fest_id, remote_response_id, external_id, user_id, team_id,
			       answers_json, files_json, shortlist_status, shortlist_note,
			       sync_status, sync_error, submitted_at, created_at, updated_at
			FROM canvasflow_responses
			WHERE fest_id = $1::uuid AND form_id = $2::uuid
			  AND shortlist_status = 'shortlisted'
			ORDER BY submitted_at ASC
		`, festID, formID)
	} else {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list canvasflow responses for import: %w", err)
	}
	defer rows.Close()

	out := make([]ResponseRecord, 0)
	for rows.Next() {
		var rec ResponseRecord
		if err := rows.Scan(
			&rec.ID, &rec.FormID, &rec.FestID, &rec.RemoteResponseID, &rec.ExternalID, &rec.UserID, &rec.TeamID,
			&rec.AnswersJSON, &rec.FilesJSON, &rec.ShortlistStatus, &rec.ShortlistNote,
			&rec.SyncStatus, &rec.SyncError, &rec.SubmittedAt, &rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan canvasflow response for import: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
