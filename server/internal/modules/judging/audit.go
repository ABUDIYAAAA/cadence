package judging

import (
	"context"
	"net/http"
	"strconv"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
)

// WithAuditLogReader injects the audit-module-owned reader for listing judging.* audit logs.
func (s *Service) WithAuditLogReader(fn AuditLogReader) *Service {
	s.auditReader = fn
	return s
}

// recordAudit emits a strongly-typed judging.* audit event into the unified transactional outbox.
func (s *Service) recordAudit(
	ctx context.Context,
	festID, actorID string,
	action pkgAudit.Action,
	targetType pkgAudit.TargetType,
	targetID, description string,
	meta pkgAudit.JudgingMetadata,
) {
	meta.FestID = festID
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, targetType, targetID, description, meta)
}

func (s *Service) ListJudgingAuditLogs(ctx context.Context, festSlug, userID string, limit, offset int) ([]JudgingAuditLogEntry, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestAuditRead)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if s.auditReader == nil {
		return []JudgingAuditLogEntry{}, nil
	}
	return s.auditReader(ctx, fest.ID, limit, offset)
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
