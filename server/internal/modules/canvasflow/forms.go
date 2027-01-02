package canvasflow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

func (s *Service) ListRemoteForms(ctx context.Context, festSlug, userID, connectionID string) ([]RemoteFormSummary, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	conn, err := s.resolveConnectionForFest(ctx, fest.ID, userID, connectionID)
	if err != nil {
		return nil, err
	}
	var out []RemoteFormSummary
	err = s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
		var listErr error
		out, listErr = s.client.ListForms(ctx, tok)
		return listErr
	})
	return out, err
}

func (s *Service) shareURLFor(festSlug, formID string) string {
	return fmt.Sprintf("%s/fests/%s/forms/%s", s.websiteOrigin, url.PathEscape(festSlug), url.PathEscape(formID))
}

func (s *Service) authorizeEventFormAccess(ctx context.Context, festSlug, formID, userID, festPerm string) (*fests.Fest, *Form, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, err
	}
	if access == nil {
		return nil, nil, ErrForbidden
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, nil, err
	}
	if access.HasPermission(festPerm) {
		form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
		return fest, form, nil
	}
	if form.EventID != nil && *form.EventID != "" && s.hooks.IsEventOrganiser != nil {
		if ok, oErr := s.hooks.IsEventOrganiser(ctx, fest.ID, *form.EventID, userID); oErr == nil && ok {
			form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
			return fest, form, nil
		}
	}
	// Explicitly added viewers get full read access to this form and all of its response data.
	if festPerm == fests.PermFestFormsRead {
		if ok, vErr := s.repo.IsFormViewer(ctx, form.ID, userID); vErr == nil && ok {
			form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
			return fest, form, nil
		}
	}
	return nil, nil, ErrForbidden
}

func isFormClosed(f *Form, now time.Time) bool {
	if !f.IsActive {
		return true
	}
	return f.Deadline != nil && now.After(*f.Deadline)
}

func (s *Service) decorateForm(festSlug string, f *Form) {
	f.ShareURL = s.shareURLFor(festSlug, f.ID)
	f.IsClosed = isFormClosed(f, time.Now().UTC())
}

// GetPublicForm returns safe metadata for a shareable Cadence form URL (no auth required for public forms).
func (s *Service) GetPublicForm(ctx context.Context, festSlug, formID, userID string) (*PublicFormResponse, error) {
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
	}
	if fest.Status == fests.StatusDraft {
		return nil, fests.ErrFestNotFound
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	return &PublicFormResponse{
		ID:         form.ID,
		FestSlug:   fest.Slug,
		FestName:   fest.Name,
		EventID:    form.EventID,
		Title:      form.Title,
		Purpose:    form.Purpose,
		AccessMode: form.AccessMode,
		IsActive:   form.IsActive,
		Deadline:   form.Deadline,
		IsClosed:   isFormClosed(form, time.Now().UTC()),
		ShareURL:   s.shareURLFor(fest.Slug, form.ID),
	}, nil
}

func (s *Service) ListForms(ctx context.Context, festSlug, userID string, eventID *string) ([]Form, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, ErrForbidden
	}
	if !access.HasPermission(fests.PermFestFormsRead) {
		// Allow event organisers to list forms attached to their own event.
		if eventID != nil && *eventID != "" && s.hooks.IsEventOrganiser != nil {
			if isOrg, oErr := s.hooks.IsEventOrganiser(ctx, fest.ID, *eventID, userID); oErr == nil && isOrg {
				forms, err := s.repo.ListFormsByFest(ctx, fest.ID, eventID)
				if err != nil {
					return nil, err
				}
				for i := range forms {
					s.decorateForm(fest.Slug, &forms[i])
				}
				return forms, nil
			}
		}
		// Otherwise return only forms explicitly shared with this viewer.
		forms, err := s.repo.ListFormsByViewer(ctx, fest.ID, userID, eventID)
		if err != nil {
			return nil, err
		}
		for i := range forms {
			s.decorateForm(fest.Slug, &forms[i])
		}
		return forms, nil
	}
	forms, err := s.repo.ListFormsByFest(ctx, fest.ID, eventID)
	if err != nil {
		return nil, err
	}
	for i := range forms {
		s.decorateForm(fest.Slug, &forms[i])
	}
	return forms, nil
}

func (s *Service) validateEventInFest(ctx context.Context, festID string, eventID *string) error {
	if eventID == nil || strings.TrimSpace(*eventID) == "" {
		return nil
	}
	if s.hooks.EventBelongsToFest == nil {
		return ErrInvalidEvent
	}
	ok, err := s.hooks.EventBelongsToFest(ctx, festID, strings.TrimSpace(*eventID))
	if err != nil || !ok {
		return ErrInvalidEvent
	}
	return nil
}

func (s *Service) authorizeAutoSyncConfig(ctx context.Context, festID string, access *fests.MemberAccess, action, roleID string) error {
	norm := strings.ToLower(strings.TrimSpace(action))
	if norm == "" || norm == AutoSyncNone {
		return nil
	}
	if access == nil {
		return ErrForbidden
	}
	if !access.HasPermission(fests.PermFestMembersAdd) {
		return ErrForbidden
	}
	if norm == AutoSyncAddFestMember && strings.TrimSpace(roleID) != "" && !access.IsOwner {
		if s.festsSvc == nil {
			return ErrForbidden
		}
		if err := s.festsSvc.ValidateAssignableRole(ctx, festID, strings.TrimSpace(roleID), access); err != nil {
			return ErrForbidden
		}
	}
	return nil
}

func (s *Service) CreateOrAttachForm(ctx context.Context, festSlug, userID string, req CreateOrAttachFormRequest) (*Form, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, access, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	if err := validateFormConfig(req.Purpose, req.AccessMode, req.AutoSyncAction); err != nil {
		return nil, err
	}
	if fest.Status == fests.StatusArchived {
		if strings.ToLower(strings.TrimSpace(req.Purpose)) != PurposeFeedback {
			return nil, ErrFestArchived
		}
		if as := strings.ToLower(strings.TrimSpace(req.AutoSyncAction)); as != "" && as != AutoSyncNone {
			return nil, ErrFestArchived
		}
	}
	if err := s.authorizeAutoSyncConfig(ctx, fest.ID, access, req.AutoSyncAction, req.FieldMappings.RoleID); err != nil {
		return nil, err
	}
	if err := s.validateEventInFest(ctx, fest.ID, req.EventID); err != nil {
		return nil, err
	}
	conn, err := s.resolveConnectionForFest(ctx, fest.ID, userID, req.ConnectionID)
	if err != nil {
		return nil, err
	}

	purpose := normalizeOrDefault(req.Purpose, PurposeCustom)
	accessMode := normalizeOrDefault(req.AccessMode, AccessModeSignedIn)
	autoSync := normalizeOrDefault(req.AutoSyncAction, AutoSyncNone)

	// Post-event feedback forms may be prepared before archival; fill-link activation enforces StatusArchived.

	var (
		remoteFormID = strings.TrimSpace(req.RemoteFormID)
		title        = strings.TrimSpace(req.Title)
		builderURL   string
		schemaJSON   json.RawMessage
		syncedAt     *time.Time
	)

	if remoteFormID == "" {
		if title == "" {
			title = "Untitled Form"
		}
		idemKey := fmt.Sprintf("cadence-%s-%s", fest.ID, uuid.NewString())
		var created *CreateRemoteFormResponse
		if err := s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
			var cErr error
			created, cErr = s.client.CreateForm(ctx, tok, idemKey, title, req.ReturnURL)
			return cErr
		}); err != nil {
			return nil, err
		}
		remoteFormID = created.ID
		title = created.Title
		builderURL = created.BuilderURL
	} else {
		if err := s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
			raw, gErr := s.client.GetFormSchema(ctx, tok, remoteFormID)
			if gErr != nil {
				return gErr
			}
			schemaJSON = raw
			now := time.Now().UTC()
			syncedAt = &now
			if title == "" {
				var meta struct {
					Title      string `json:"title"`
					BuilderURL string `json:"builderUrl"`
				}
				if json.Unmarshal(raw, &meta) == nil {
					if meta.Title != "" {
						title = meta.Title
					}
					if meta.BuilderURL != "" {
						builderURL = meta.BuilderURL
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if title == "" {
			title = "Linked CanvasFlow Form"
		}
	}

	createdBy := userID
	saved, err := s.repo.CreateForm(ctx, Form{
		FestID:         fest.ID,
		EventID:        req.EventID,
		ConnectionID:   conn.ID,
		RemoteFormID:   remoteFormID,
		Title:          title,
		BuilderURL:     builderURL,
		Purpose:        purpose,
		AccessMode:     accessMode,
		IsActive:       true,
		Deadline:       req.Deadline,
		SchemaJSON:     schemaJSON,
		SchemaSyncedAt: syncedAt,
		AutoSyncAction: autoSync,
		FieldMappings:  req.FieldMappings,
		CreatedBy:      &createdBy,
	})
	if err != nil {
		return nil, err
	}
	if saved.Purpose == PurposeRegistration && saved.EventID != nil && *saved.EventID != "" && saved.Deadline != nil && s.hooks.SyncEventRegEnd != nil {
		_ = s.hooks.SyncEventRegEnd(ctx, fest.ID, *saved.EventID, saved.Deadline)
	}
	s.decorateForm(fest.Slug, saved)
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCanvasFlowFormCreated, saved.ID,
		fmt.Sprintf("Created/attached CanvasFlow form %q (purpose=%s)", saved.Title, saved.Purpose),
		map[string]any{"title": saved.Title, "purpose": saved.Purpose, "access_mode": saved.AccessMode, "auto_sync_action": saved.AutoSyncAction},
	)
	return saved, nil
}

func (s *Service) UpdateForm(ctx context.Context, festSlug, formID, userID string, req UpdateFormRequest) (*Form, error) {
	fest, access, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	prevAction := existing.AutoSyncAction
	prevRoleID := existing.FieldMappings.RoleID
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		existing.Title = strings.TrimSpace(*req.Title)
	}
	if req.EventID != nil {
		if strings.TrimSpace(*req.EventID) == "" {
			existing.EventID = nil
		} else {
			if err := s.validateEventInFest(ctx, fest.ID, req.EventID); err != nil {
				return nil, err
			}
			existing.EventID = req.EventID
		}
	}
	if req.ConnectionID != nil && strings.TrimSpace(*req.ConnectionID) != "" {
		conn, err := s.resolveConnectionForFest(ctx, fest.ID, userID, strings.TrimSpace(*req.ConnectionID))
		if err != nil {
			return nil, err
		}
		existing.ConnectionID = conn.ID
	}
	if req.Purpose != nil {
		if err := validateFormConfig(*req.Purpose, "", ""); err != nil {
			return nil, err
		}
		existing.Purpose = strings.ToLower(strings.TrimSpace(*req.Purpose))
	}
	if req.AccessMode != nil {
		if err := validateFormConfig("", *req.AccessMode, ""); err != nil {
			return nil, err
		}
		existing.AccessMode = strings.ToLower(strings.TrimSpace(*req.AccessMode))
	}
	if req.IsActive != nil {
		existing.IsActive = *req.IsActive
	}
	if req.Deadline != nil {
		existing.Deadline = req.Deadline
	}
	if req.AutoSyncAction != nil {
		if err := validateFormConfig("", "", *req.AutoSyncAction); err != nil {
			return nil, err
		}
		existing.AutoSyncAction = strings.ToLower(strings.TrimSpace(*req.AutoSyncAction))
	}
	if req.FieldMappings != nil {
		existing.FieldMappings = *req.FieldMappings
	}
	autoSyncChanged := existing.AutoSyncAction != prevAction || existing.FieldMappings.RoleID != prevRoleID
	if autoSyncChanged {
		if err := s.authorizeAutoSyncConfig(ctx, fest.ID, access, existing.AutoSyncAction, existing.FieldMappings.RoleID); err != nil {
			return nil, err
		}
		// Bind subsequent auto-sync executions to the actor who last configured auto-sync (prevents confused deputy).
		actor := userID
		existing.CreatedBy = &actor
	}
	updated, err := s.repo.UpdateForm(ctx, *existing)
	if err != nil {
		return nil, err
	}
	if updated.Purpose == PurposeRegistration && req.Deadline != nil && updated.EventID != nil && *updated.EventID != "" && s.hooks.SyncEventRegEnd != nil {
		_ = s.hooks.SyncEventRegEnd(ctx, fest.ID, *updated.EventID, updated.Deadline)
	}
	s.decorateForm(fest.Slug, updated)
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCanvasFlowFormUpdated, updated.ID,
		fmt.Sprintf("Updated CanvasFlow form %q (active=%v)", updated.Title, updated.IsActive),
		map[string]any{"title": updated.Title, "purpose": updated.Purpose, "is_active": updated.IsActive, "auto_sync_action": updated.AutoSyncAction},
	)
	return updated, nil
}

func (s *Service) DeleteForm(ctx context.Context, festSlug, formID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteForm(ctx, fest.ID, formID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCanvasFlowFormDeleted, formID,
		fmt.Sprintf("Deleted CanvasFlow form %s", formID),
		map[string]any{"form_id": formID},
	)
	return nil
}

func (s *Service) SyncFormSchema(ctx context.Context, festSlug, formID, userID string) (*Form, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var gErr error
		raw, gErr = s.client.GetFormSchema(ctx, tok, form.RemoteFormID)
		return gErr
	}); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateFormSchema(ctx, form.ID, raw); err != nil {
		return nil, err
	}
	return s.repo.GetFormByID(ctx, fest.ID, form.ID)
}

// CreateFillLink generates (or serves cached) CanvasFlow fill link for a respondent.
// External IDs are strictly opaque non-PII identifiers derived from the session (never from request body).
func (s *Service) CreateFillLink(ctx context.Context, festSlug, formID, userID, teamID string) (*FillLinkResponse, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
	}
	if fest.Status == fests.StatusDraft {
		return nil, fests.ErrFestNotFound
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	if !form.IsActive {
		return nil, ErrFormInactive
	}
	if fest.Status == fests.StatusArchived && form.Purpose != PurposeFeedback {
		return nil, &APIError{
			Status:  423,
			Code:    "fest_archived",
			Message: "this fest is archived; only post-event feedback forms accept submissions",
		}
	}
	if form.Purpose == PurposeFeedback && fest.Status != fests.StatusArchived {
		return nil, &APIError{
			Status:  409,
			Code:    "fest_not_archived",
			Message: "post-event feedback forms can only be submitted after the fest is archived",
		}
	}
	if form.Deadline != nil && time.Now().UTC().After(*form.Deadline) {
		return nil, ErrFormClosed
	}

	var externalID string
	switch form.AccessMode {
	case AccessModePublic:
		if userID != "" {
			externalID = "u:" + userID
		} else {
			externalID = "a:" + uuid.NewString()
		}
	case AccessModeSignedIn:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		externalID = "u:" + userID
	case AccessModeTeam:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		if teamID == "" {
			return nil, ErrTeamRequired
		}
		if s.hooks.IsUserInTeam == nil {
			return nil, ErrForbidden
		}
		inTeam, tErr := s.hooks.IsUserInTeam(ctx, fest.ID, form.EventID, teamID, userID)
		if tErr != nil || !inTeam {
			return nil, ErrForbidden
		}
		externalID = "t:" + teamID
	case AccessModeOrganisers:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		_, access, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if aErr != nil {
			return nil, aErr
		}
		if access == nil || !access.IsOrganiser {
			return nil, ErrForbidden
		}
		externalID = "u:" + userID
	default:
		return nil, ErrInvalidAccessMode
	}

	// Cache deterministic links (u:<id> / t:<id>) until 1 hour before expiry to protect API rate limits.
	cacheKey := ""
	if s.redis != nil && !strings.HasPrefix(externalID, "a:") {
		cacheKey = fillLinkPrefix + form.ID + ":" + externalID
		if raw, err := s.redis.Get(ctx, cacheKey).Bytes(); err == nil {
			var cached FillLinkResponse
			if json.Unmarshal(raw, &cached) == nil && cached.ExpiresAt.After(time.Now().UTC().Add(time.Hour)) {
				return &cached, nil
			}
		}
	}

	var link *RemoteFillLink
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var lErr error
		link, lErr = s.client.CreateFillLink(ctx, tok, form.RemoteFormID, externalID, s.websiteOrigin)
		return lErr
	}); err != nil {
		return nil, err
	}

	resp := &FillLinkResponse{
		URL:       link.URL,
		APIURL:    link.APIURL,
		ExpiresAt: link.ExpiresAt,
	}
	if cacheKey != "" {
		if ttl := time.Until(link.ExpiresAt) - time.Hour; ttl > time.Minute {
			if raw, err := json.Marshal(resp); err == nil {
				_ = s.redis.Set(ctx, cacheKey, raw, ttl).Err()
			}
		}
	}
	return resp, nil
}

// --- Responses & Shortlisting ---

