package judging

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// recordAudit emits a strongly-typed judging.* audit event into the unified transactional outbox.
func (s *Service) recordAudit(
	ctx context.Context,
	festID, actorID string,
	action pkgAudit.Action,
	targetType pkgAudit.TargetType,
	targetID, description string,
	meta pkgAudit.JudgingMetadata,
) {
	if s.auditor == nil {
		return
	}
	meta.FestID = festID
	ev, err := pkgAudit.NewEvent(action, targetType, targetID, description, meta)
	if err != nil {
		return
	}
	if festID != "" {
		fCopy := festID
		ev.FestID = &fCopy
	}
	if actorID != "" {
		aCopy := actorID
		ev.Actor = pkgAudit.Actor{ID: &aCopy}
	}
	_ = s.auditor.Record(ctx, ev)
}

func (r *Repository) ListJudgingAuditLogs(ctx context.Context, festID string, limit, offset int) ([]JudgingAuditLogEntry, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := r.db.Query(ctx, `
		SELECT id::text, actor_id::text, COALESCE(actor_email, ''), action,
		       target_type, target_id, description, metadata, created_at
		FROM audit_logs
		WHERE fest_id = $1::uuid
		  AND action LIKE 'judging.%'
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, festID, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("list judging audit logs: %w", err)
	}
	defer rows.Close()

	out := make([]JudgingAuditLogEntry, 0)
	for rows.Next() {
		var item JudgingAuditLogEntry
		var rawMeta []byte
		if err := rows.Scan(
			&item.ID, &item.ActorID, &item.ActorEmail, &item.Action,
			&item.TargetType, &item.TargetID, &item.Description, &rawMeta, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		if len(rawMeta) > 0 {
			var decoded any
			if json.Unmarshal(rawMeta, &decoded) == nil {
				item.Metadata = decoded
			}
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Service) ListJudgingAuditLogs(ctx context.Context, festSlug, userID string, limit, offset int) ([]JudgingAuditLogEntry, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestAuditRead)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return s.repo.ListJudgingAuditLogs(ctx, fest.ID, limit, offset)
}

func (h *Handler) HandleListJudgingAuditLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	logs, err := h.service.ListJudgingAuditLogs(r.Context(), chi.URLParam(r, "slug"), userID, limit, offset)
	if err != nil {
		writeError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{"audit_logs": logs})
}
