package canvasflow

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func (s *Service) ListResponses(ctx context.Context, festSlug, formID, userID, shortlistFilter, syncFilter string, limit, offset int) ([]ResponseRecord, error) {
	fest, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, userID, fests.PermFestFormsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListResponses(ctx, fest.ID, form.ID, shortlistFilter, syncFilter, limit, offset)
}

func (s *Service) UpdateResponseShortlist(ctx context.Context, festSlug, formID, responseID, userID string, req UpdateResponseShortlistRequest) (*ResponseRecord, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	status := strings.ToLower(strings.TrimSpace(req.ShortlistStatus))
	if status != ShortlistPending && status != ShortlistShortlisted && status != ShortlistWaitlisted && status != ShortlistRejected {
		return nil, ErrInvalidShortlist
	}
	return s.repo.UpdateResponseShortlist(ctx, fest.ID, formID, responseID, status, strings.TrimSpace(req.ShortlistNote))
}

func (s *Service) RetryResponseSync(ctx context.Context, festSlug, formID, responseID, userID string) (*ResponseRecord, error) {
	fest, access, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeAutoSyncConfig(ctx, fest.ID, access, form.AutoSyncAction, form.FieldMappings.RoleID); err != nil {
		return nil, err
	}
	rec, err := s.repo.GetResponseByID(ctx, fest.ID, formID, responseID)
	if err != nil {
		return nil, err
	}
	s.runAutoSyncWithActor(ctx, form, rec, userID)
	return s.repo.GetResponseByID(ctx, fest.ID, formID, responseID)
}

// ImportResponsesAsMembers selectively imports chosen (or shortlisted) CanvasFlow responses
// into fest_members via festsService.BulkAddMembers, supporting a default role dropdown plus
// inline per-response role overrides.

func (s *Service) ConfirmSubmission(ctx context.Context, festSlug, formID, userID, remoteResponseID string) (*ResponseRecord, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	remoteResponseID = strings.TrimSpace(remoteResponseID)
	if remoteResponseID == "" {
		return nil, ErrResponseNotFound
	}
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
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
	if form.Deadline != nil && time.Now().UTC().After(*form.Deadline) {
		return nil, ErrFormClosed
	}
	if (form.AccessMode == AccessModeSignedIn || form.AccessMode == AccessModeTeam || form.AccessMode == AccessModeOrganisers) && userID == "" {
		return nil, ErrSignInRequired
	}
	if form.AccessMode == AccessModeOrganisers {
		_, access, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if aErr != nil {
			return nil, aErr
		}
		if access == nil || !access.IsOrganiser {
			return nil, ErrForbidden
		}
	}

	var remote *RemoteResponse
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var gErr error
		remote, gErr = s.client.GetResponse(ctx, tok, form.RemoteFormID, remoteResponseID)
		return gErr
	}); err != nil {
		return nil, err
	}
	if remote == nil {
		return nil, ErrResponseNotFound
	}
	var isUserInTeam func(teamID string) (bool, error)
	if s.hooks.IsUserInTeam != nil {
		isUserInTeam = func(teamID string) (bool, error) {
			return s.hooks.IsUserInTeam(ctx, fest.ID, form.EventID, teamID, userID)
		}
	}
	if err := verifySubmissionOwnership(form.AccessMode, userID, remote.ExternalID, isUserInTeam); err != nil {
		return nil, err
	}
	return s.persistAndAutoSync(ctx, form, remote)
}

func verifySubmissionOwnership(accessMode, userID string, externalID *string, isUserInTeam func(teamID string) (bool, error)) error {
	if accessMode == AccessModePublic {
		return nil
	}
	if userID == "" {
		return ErrSignInRequired
	}
	extUserID, extTeamID := parseExternalID(externalID)
	switch accessMode {
	case AccessModeSignedIn, AccessModeOrganisers:
		if extUserID == nil || *extUserID != userID {
			return ErrForbidden
		}
		return nil
	case AccessModeTeam:
		if extUserID != nil && *extUserID == userID {
			return nil
		}
		if extTeamID != nil && *extTeamID != "" {
			if isUserInTeam == nil {
				return ErrForbidden
			}
			inTeam, err := isUserInTeam(*extTeamID)
			if err != nil {
				return err
			}
			if !inTeam {
				return ErrForbidden
			}
			return nil
		}
		return ErrForbidden
	default:
		return ErrForbidden
	}
}

// SyncFormResponses pulls all responses for a single form on demand (ideal when webhooks are
// disabled or immediately after attaching an existing CanvasFlow form with historical responses).
func (s *Service) SyncFormResponses(ctx context.Context, festSlug, formID, userID string) (int, error) {
	if !s.IsConfigured() {
		return 0, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return 0, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return 0, err
	}

	synced := 0
	var cursor string
	for pages := 0; pages < 25; pages++ {
		var page *RemoteResponsesPage
		if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
			var pErr error
			page, pErr = s.client.ListResponses(ctx, tok, form.RemoteFormID, cursor)
			return pErr
		}); err != nil {
			return synced, err
		}
		for i := range page.Responses {
			if _, err := s.persistAndAutoSync(ctx, form, &page.Responses[i]); err == nil {
				synced++
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	return synced, nil
}

// --- Webhook Processing & Auto-Sync Pipeline ---

func (s *Service) IngestWebhook(ctx context.Context, ev *WebhookEvent, rawPayload []byte) error {
	_, err := s.repo.RecordWebhookAndEnqueueSync(ctx, ev, rawPayload)
	return err
}

// SyncRemoteResponse fetches a response from CanvasFlow, persists it into canvasflow_responses,
// and runs the form's configured automatic sync pipeline.
func (s *Service) SyncRemoteResponse(ctx context.Context, job SyncJob) error {
	forms, err := s.repo.GetFormsByRemoteID(ctx, job.RemoteFormID)
	if err != nil {
		return err
	}
	if len(forms) == 0 {
		_ = s.repo.MarkWebhookProcessed(ctx, job.EventID)
		return nil
	}

	now := time.Now().UTC()
	var firstErr error
	for i := range forms {
		form := &forms[i]
		if isFormClosed(form, now) {
			continue
		}
		var remote *RemoteResponse
		if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
			var gErr error
			remote, gErr = s.client.GetResponse(ctx, tok, form.RemoteFormID, job.RemoteResponseID)
			return gErr
		}); err != nil {
			s.logger.Warn("canvasflow webhook fetch failed for form",
				slog.String("form_id", form.ID),
				slog.String("fest_id", form.FestID),
				slog.Any("error", err),
			)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if remote == nil {
			continue
		}
		if _, err := s.persistAndAutoSync(ctx, form, remote); err != nil {
			s.logger.Warn("canvasflow webhook persist failed for form",
				slog.String("form_id", form.ID),
				slog.String("fest_id", form.FestID),
				slog.Any("error", err),
			)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return s.repo.MarkWebhookProcessed(ctx, job.EventID)
}

func (s *Service) persistAndAutoSync(ctx context.Context, form *Form, remote *RemoteResponse) (*ResponseRecord, error) {
	answersRaw, _ := json.Marshal(remote.Answers)
	filesRaw, _ := json.Marshal(remote.Files)

	userID, teamID := parseExternalID(remote.ExternalID)
	submittedAt := remote.CreatedAt
	if submittedAt.IsZero() {
		submittedAt = time.Now().UTC()
	}

	saved, err := s.repo.UpsertResponse(ctx, ResponseRecord{
		FormID:           form.ID,
		FestID:           form.FestID,
		RemoteResponseID: remote.ID,
		ExternalID:       remote.ExternalID,
		UserID:           userID,
		TeamID:           teamID,
		AnswersJSON:      answersRaw,
		FilesJSON:        filesRaw,
		ShortlistStatus:  ShortlistPending,
		SyncStatus:       SyncStatusSkipped,
		SubmittedAt:      submittedAt,
	})
	if err != nil {
		return nil, err
	}

	if saved.SyncStatus != SyncStatusSynced && form.AutoSyncAction != "" && form.AutoSyncAction != AutoSyncNone {
		s.runAutoSync(ctx, form, saved)
		if refreshed, gErr := s.repo.GetResponseByID(ctx, form.FestID, form.ID, saved.ID); gErr == nil {
			return refreshed, nil
		}
	}
	return saved, nil
}

func (s *Service) runAutoSync(ctx context.Context, form *Form, rec *ResponseRecord) {
	actorID := ""
	if form.CreatedBy != nil {
		actorID = *form.CreatedBy
	}
	s.runAutoSyncWithActor(ctx, form, rec, actorID)
}

func (s *Service) runAutoSyncWithActor(ctx context.Context, form *Form, rec *ResponseRecord, actorID string) {
	if form.AutoSyncAction == "" || form.AutoSyncAction == AutoSyncNone {
		return
	}
	var answers []RemoteAnswer
	_ = json.Unmarshal(rec.AnswersJSON, &answers)

	email, name := ExtractMappedIdentity(answers, form.FieldMappings)
	if email == "" {
		msg := "auto-sync skipped: mapped email field was empty or missing"
		_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
		return
	}
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	resolvedUserID, syncErr := s.executeAutoSyncHook(ctx, form, actorID, email, name)

	if syncErr != nil {
		errMsg := syncErr.Error()
		_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &errMsg, nil)
		if s.hooks.NotifySyncOutcome != nil {
			s.hooks.NotifySyncOutcome(ctx, form.FestID, form.EventID, form.ID, form.Title, actorID, nil, SyncStatusFailed, errMsg)
		}
		return
	}
	_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusSynced, nil, resolvedUserID)
	if s.hooks.NotifySyncOutcome != nil && form.AutoSyncAction == AutoSyncRegisterEvent && resolvedUserID != nil && *resolvedUserID != "" {
		s.hooks.NotifySyncOutcome(ctx, form.FestID, form.EventID, form.ID, form.Title, actorID, resolvedUserID, SyncStatusSynced, "")
	}
}

func (s *Service) executeAutoSyncHook(ctx context.Context, form *Form, actorID, email, name string) (*string, error) {
	switch form.AutoSyncAction {
	case AutoSyncAddFestMember:
		if s.hooks.AddFestMember == nil || s.hooks.FestSlugByID == nil {
			return nil, errors.New("auto-sync hook not configured for add_fest_member")
		}
		slug, slugErr := s.hooks.FestSlugByID(ctx, form.FestID)
		if slugErr != nil {
			return nil, slugErr
		}
		return s.hooks.AddFestMember(ctx, slug, actorID, email, name, form.FieldMappings.RoleID)
	case AutoSyncAddEventUser:
		if form.EventID == nil || *form.EventID == "" {
			return nil, errors.New("form is not linked to an event")
		}
		if s.hooks.AddEventUser == nil {
			return nil, errors.New("auto-sync hook not configured for add_event_user")
		}
		return s.hooks.AddEventUser(ctx, form.FestID, *form.EventID, actorID, email, name)
	case AutoSyncRegisterEvent:
		if form.EventID == nil || *form.EventID == "" {
			return nil, errors.New("form is not linked to an event")
		}
		if s.hooks.RegisterEvent == nil {
			return nil, errors.New("auto-sync hook not configured for register_event")
		}
		return s.hooks.RegisterEvent(ctx, form.FestID, *form.EventID, actorID, email, name)
	default:
		return nil, nil
	}
}

// RunKeepaliveAndReconcile refreshes connections idle >30 days (preventing CanvasFlow's 90-day
// disconnect) and pages through active forms to backfill any missed webhook responses.
func (s *Service) RunKeepaliveAndReconcile(ctx context.Context) {
	if !s.IsConfigured() {
		return
	}
	staleIDs, err := s.repo.ListConnectionsNeedingKeepalive(ctx, 30*24*time.Hour)
	if err != nil {
		s.logger.Warn("canvasflow keepalive query failed", slog.Any("error", err))
	} else {
		for _, id := range staleIDs {
			if _, err := s.tokens.AccessToken(ctx, id, true); err != nil {
				s.logger.Warn("canvasflow keepalive refresh failed", slog.String("connection_id", id), slog.Any("error", err))
			}
		}
	}

	forms, err := s.repo.ListActiveFormsForReconcile(ctx)
	if err != nil {
		s.logger.Warn("canvasflow reconcile forms query failed", slog.Any("error", err))
		return
	}
	now := time.Now().UTC()
	for i := range forms {
		form := &forms[i]
		if isFormClosed(form, now) {
			continue
		}
		var cursor string
		for pages := 0; pages < 10; pages++ {
			var page *RemoteResponsesPage
			if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
				var pErr error
				page, pErr = s.client.ListResponses(ctx, tok, form.RemoteFormID, cursor)
				return pErr
			}); err != nil {
				var apiErr *APIError
				if errors.As(err, &apiErr) && apiErr.Status == 404 {
					s.logger.Warn("canvasflow remote form returned 404; deactivating local form",
						slog.String("form_id", form.ID), slog.String("remote_form_id", form.RemoteFormID))
					_ = s.repo.DeactivateForm(ctx, form.ID)
				}
				break
			}
			for j := range page.Responses {
				_, _ = s.persistAndAutoSync(ctx, form, &page.Responses[j])
			}
			if page.NextCursor == nil || *page.NextCursor == "" {
				break
			}
			cursor = *page.NextCursor
		}
	}
}

func (s *Service) withAccessTokenRetry(ctx context.Context, connectionID string, fn func(accessToken string) error) error {
	tok, err := s.tokens.AccessToken(ctx, connectionID, false)
	if err != nil {
		return err
	}
	err = fn(tok)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == 401 {
		tok, rErr := s.tokens.AccessToken(ctx, connectionID, true)
		if rErr != nil {
			return rErr
		}
		return fn(tok)
	}
	return err
}

// --- Helpers ---

// ExtractMappedIdentity extracts normalized email and name values from CanvasFlow answers using FieldMappings.
