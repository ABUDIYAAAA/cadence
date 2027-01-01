package canvasflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func (s *Service) ImportResponsesAsMembers(ctx context.Context, festSlug, formID, userID string, req ImportResponsesAsMembersRequest) (*ImportResponsesAsMembersResponse, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}

	recs, err := s.repo.ListResponsesForImport(ctx, fest.ID, form.ID, req.ResponseIDs, req.OnlyShortlisted)
	if err != nil {
		return nil, err
	}
	res := &ImportResponsesAsMembersResponse{TotalSelected: len(recs)}
	if len(recs) == 0 {
		return res, nil
	}

	emailField := strings.TrimSpace(req.EmailFieldID)
	if emailField == "" {
		emailField = form.FieldMappings.EmailFieldID
	}
	nameField := strings.TrimSpace(req.NameFieldID)
	if nameField == "" {
		nameField = form.FieldMappings.NameFieldID
	}
	defaultRoleID := strings.TrimSpace(req.DefaultRoleID)
	if defaultRoleID == "" {
		defaultRoleID = strings.TrimSpace(form.FieldMappings.RoleID)
	}

	mappings := FieldMappings{
		EmailFieldID: emailField,
		NameFieldID:  nameField,
	}

	items := make([]fests.BulkAddMemberItem, 0, len(recs))
	recByEmail := make(map[string]string, len(recs))
	for _, rec := range recs {
		var answers []RemoteAnswer
		_ = json.Unmarshal(rec.AnswersJSON, &answers)
		email, name := ExtractMappedIdentity(answers, mappings)
		if email == "" {
			msg := "mapped email field is empty or missing"
			_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
			res.Failed++
			res.Errors = append(res.Errors, ImportResponsesError{ResponseID: rec.ID, Reason: msg})
			continue
		}
		if name == "" {
			name = strings.Split(email, "@")[0]
		}
		roleID := resolveImportRole(rec.ID, defaultRoleID, req.RoleOverrides)
		item := fests.BulkAddMemberItem{
			Email: email,
			Name:  name,
		}
		if roleID != "" {
			r := roleID
			item.RoleID = &r
		}
		items = append(items, item)
		recByEmail[email] = rec.ID
	}

	if len(items) == 0 {
		return res, nil
	}

	bulkRes, err := s.festsSvc.BulkAddMembers(ctx, festSlug, userID, fests.BulkAddMembersRequest{Members: items})
	if err != nil {
		return nil, err
	}

	for _, m := range bulkRes.Added {
		email := strings.ToLower(strings.TrimSpace(m.Email))
		if rid, ok := recByEmail[email]; ok {
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusSynced, nil, m.UserID)
		}
		res.Added++
	}
	for _, skippedEmail := range bulkRes.Skipped {
		email := strings.ToLower(strings.TrimSpace(skippedEmail))
		if rid, ok := recByEmail[email]; ok {
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusSynced, nil, nil)
		}
		res.Skipped++
	}
	for _, bErr := range bulkRes.Errors {
		email := strings.ToLower(strings.TrimSpace(bErr.Email))
		rid := recByEmail[email]
		if rid != "" {
			reason := bErr.Reason
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusFailed, &reason, nil)
		}
		res.Failed++
		res.Errors = append(res.Errors, ImportResponsesError{
			ResponseID: rid,
			Email:      bErr.Email,
			Reason:     bErr.Reason,
		})
	}
	return res, nil
}

// resolveImportRole gives inline per-response override priority over the batch default role.
func resolveImportRole(responseID, defaultRoleID string, overrides map[string]string) string {
	if overrides != nil {
		if ov := strings.TrimSpace(overrides[responseID]); ov != "" {
			return ov
		}
	}
	return strings.TrimSpace(defaultRoleID)
}

// ImportResponsesToEvent imports selected (or shortlisted) CanvasFlow responses into the form's
// linked Event. For solo events with max_capacity, if importing would exceed remaining capacity
// and the caller hasn't selected enough waitlist_response_ids, it returns
// requires_waitlist_selection=true without mutating registrations so the organiser decides who
// gets waitlisted.
func (s *Service) ImportResponsesToEvent(ctx context.Context, festSlug, formID, userID string, req ImportEventResponsesRequest) (*ImportEventResponsesResponse, error) {
	fest, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	if form.EventID == nil || *form.EventID == "" {
		return nil, errors.New("form is not linked to an event")
	}
	if s.hooks.GetEventCapacity == nil {
		return nil, ErrNotConfigured
	}

	capInfo, err := s.hooks.GetEventCapacity(ctx, fest.ID, *form.EventID)
	if err != nil {
		return nil, err
	}

	recs, err := s.repo.ListResponsesForImport(ctx, fest.ID, form.ID, req.ResponseIDs, req.OnlyShortlisted)
	if err != nil {
		return nil, err
	}

	emailField := strings.TrimSpace(req.EmailFieldID)
	if emailField == "" {
		emailField = form.FieldMappings.EmailFieldID
	}
	nameField := strings.TrimSpace(req.NameFieldID)
	if nameField == "" {
		nameField = form.FieldMappings.NameFieldID
	}
	mappings := FieldMappings{EmailFieldID: emailField, NameFieldID: nameField}

	candidates := make([]EventImportCandidate, 0, len(recs))
	out := &ImportEventResponsesResponse{
		ParticipationMode: capInfo.ParticipationMode,
		MaxCapacity:       capInfo.MaxCapacity,
		ConfirmedCount:    capInfo.ConfirmedCount,
	}

	for _, rec := range recs {
		var answers []RemoteAnswer
		_ = json.Unmarshal(rec.AnswersJSON, &answers)
		email, name := ExtractMappedIdentity(answers, mappings)
		if email == "" {
			msg := "mapped email field is empty or missing"
			_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
			out.Failed++
			out.Errors = append(out.Errors, ImportResponsesError{ResponseID: rec.ID, Reason: msg})
			continue
		}
		if name == "" {
			name = strings.Split(email, "@")[0]
		}
		candidates = append(candidates, EventImportCandidate{
			ResponseID: rec.ID,
			Email:      email,
			Name:       name,
		})
	}

	if len(candidates) == 0 {
		return out, nil
	}

	waitlistSet := make(map[string]struct{}, len(req.WaitlistResponseIDs))
	for _, id := range req.WaitlistResponseIDs {
		waitlistSet[strings.TrimSpace(id)] = struct{}{}
	}

	// Capacity check for solo events: ask organiser which users to place in waitlist if over cap.
	if capInfo.ParticipationMode != "team" && capInfo.MaxCapacity != nil {
		remaining := *capInfo.MaxCapacity - capInfo.ConfirmedCount
		if remaining < 0 {
			remaining = 0
		}
		out.RemainingCapacity = &remaining

		plannedConfirmed := 0
		for _, c := range candidates {
			if _, wl := waitlistSet[c.ResponseID]; !wl {
				plannedConfirmed++
			}
		}
		if plannedConfirmed > remaining {
			out.RequiresWaitlistSelection = true
			out.OverBy = plannedConfirmed - remaining
			out.Candidates = candidates
			return out, nil
		}
	}

	for _, c := range candidates {
		_, isWaitlisted := waitlistSet[c.ResponseID]
		var (
			resolvedUID *string
			impErr      error
		)
		if capInfo.ParticipationMode == "team" {
			// Team events: add to event allowlist so participants can form teams under event preferences.
			if s.hooks.AddEventUser == nil {
				impErr = errors.New("import hook not configured for add_event_user")
			} else {
				resolvedUID, impErr = s.hooks.AddEventUser(ctx, fest.ID, *form.EventID, userID, c.Email, c.Name)
			}
		} else {
			status := "confirmed"
			if isWaitlisted {
				status = "waitlisted"
			}
			if s.hooks.RegisterSoloWithMode == nil {
				impErr = errors.New("import hook not configured for register_solo")
			} else {
				resolvedUID, impErr = s.hooks.RegisterSoloWithMode(ctx, fest.ID, *form.EventID, userID, c.Email, c.Name, status)
			}
		}
		if impErr != nil {
			msg := impErr.Error()
			_ = s.repo.UpdateResponseSyncStatus(ctx, c.ResponseID, SyncStatusFailed, &msg, nil)
			out.Failed++
			out.Errors = append(out.Errors, ImportResponsesError{ResponseID: c.ResponseID, Email: c.Email, Reason: msg})
			continue
		}
		_ = s.repo.UpdateResponseSyncStatus(ctx, c.ResponseID, SyncStatusSynced, nil, resolvedUID)
		if isWaitlisted {
			out.ImportedWaitlisted++
		} else {
			out.ImportedConfirmed++
		}
	}
	return out, nil
}

// ConfirmSubmission is the instant no-webhook sync path: the browser supplies only the
// remote_response_id returned by CanvasFlow after submit, and Cadence fetches the real,
// verified response directly from CanvasFlow's API before persisting and running auto-sync.
