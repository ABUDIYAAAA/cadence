package judging

import (
	"context"
	"fmt"
	"strings"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// --- Tracks ---

func (s *Service) ListTracks(ctx context.Context, festSlug, eventSlug, userID string) ([]Track, error) {
	_, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListTracks(ctx, ev.ID)
}

func (s *Service) CreateTrack(ctx context.Context, festSlug, eventSlug, userID string, req CreateTrackRequest) (*Track, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidTrackName
	}
	createdBy := userID
	tr, err := s.repo.CreateTrack(ctx, Track{
		FestID:      fest.ID,
		EventID:     ev.ID,
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		WaitingRoom: strings.TrimSpace(req.WaitingRoom),
		SortOrder:   req.SortOrder,
		CreatedBy:   &createdBy,
	})
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackCreated, pkgAudit.TargetJudgingTrack, tr.ID,
		fmt.Sprintf("Created track %q in %s", tr.Name, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: tr.ID, Details: map[string]any{"name": tr.Name, "waiting_room": tr.WaitingRoom}},
	)
	return tr, nil
}

func (s *Service) UpdateTrack(ctx context.Context, festSlug, eventSlug, trackID, userID string, req UpdateTrackRequest) (*Track, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetTrackByID(ctx, ev.ID, trackID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, ErrInvalidTrackName
		}
		existing.Name = n
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.WaitingRoom != nil {
		existing.WaitingRoom = strings.TrimSpace(*req.WaitingRoom)
	}
	if req.SortOrder != nil {
		existing.SortOrder = *req.SortOrder
	}
	updated, err := s.repo.UpdateTrack(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackUpdated, pkgAudit.TargetJudgingTrack, updated.ID,
		fmt.Sprintf("Updated track %q in %s", updated.Name, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: updated.ID, Details: map[string]any{"name": updated.Name, "waiting_room": updated.WaitingRoom}},
	)
	return updated, nil
}

func (s *Service) DeleteTrack(ctx context.Context, festSlug, eventSlug, trackID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteTrack(ctx, ev.ID, trackID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackDeleted, pkgAudit.TargetJudgingTrack, trackID,
		fmt.Sprintf("Deleted track %s from %s", trackID, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: trackID},
	)
	return nil
}

func (s *Service) ListTrackEntries(ctx context.Context, festSlug, eventSlug, trackID, userID string) ([]TrackEntry, error) {
	_, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetTrackByID(ctx, ev.ID, trackID); err != nil {
		return nil, err
	}
	return s.repo.ListTrackEntries(ctx, ev.ID, trackID)
}

func (s *Service) AssignTrackEntries(ctx context.Context, festSlug, eventSlug, trackID, userID string, req AssignEntriesRequest) (*TrackImportResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetTrackByID(ctx, ev.ID, trackID); err != nil {
		return nil, err
	}
	subjects, err := normalizeSubjectsForEvent(ev, req)
	if err != nil {
		return nil, err
	}
	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}
	eligibleByKey := make(map[string]EligibleEntry, len(eligible))
	for _, e := range eligible {
		eligibleByKey[e.Key()] = e
	}
	existingMap, err := s.repo.GetEventTrackEntryMap(ctx, ev.ID)
	if err != nil {
		return nil, err
	}

	res := &TrackImportResult{Unmatched: []UnmatchedImportRow{}}
	for idx, subj := range subjects {
		key := subj.Key()
		if _, ok := eligibleByKey[key]; !ok {
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{
				Row:    idx + 1,
				Value:  key,
				Reason: ErrEntryNotConfirmed.Error(),
			})
			continue
		}
		if curTrack, exists := existingMap[key]; exists {
			if curTrack == trackID {
				res.AlreadyAssignedCount++
				continue
			}
			if err := s.repo.UpsertTrackEntry(ctx, fest.ID, ev.ID, trackID, subj, AssignedViaManual, userID); err != nil {
				return nil, err
			}
			existingMap[key] = trackID
			res.MovedCount++
			continue
		}
		if err := s.repo.UpsertTrackEntry(ctx, fest.ID, ev.ID, trackID, subj, AssignedViaManual, userID); err != nil {
			return nil, err
		}
		existingMap[key] = trackID
		res.AssignedCount++
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackEntriesAssigned, pkgAudit.TargetJudgingTrack, trackID,
		fmt.Sprintf("Assigned %d / moved %d entries to track %s", res.AssignedCount, res.MovedCount, trackID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: trackID, Details: map[string]any{"assigned": res.AssignedCount, "moved": res.MovedCount}},
	)
	return res, nil
}

func (s *Service) RemoveTrackEntry(ctx context.Context, festSlug, eventSlug, trackID, entryID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteTrackEntry(ctx, ev.ID, trackID, entryID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackEntryRemoved, pkgAudit.TargetJudgingTrack, trackID,
		fmt.Sprintf("Removed entry %s from track %s", entryID, trackID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: trackID, EntityID: entryID},
	)
	return nil
}

func (s *Service) ImportSingleTrackEntries(ctx context.Context, festSlug, eventSlug, trackID, userID string, raw []byte, columnName string) (*TrackImportResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetTrackByID(ctx, ev.ID, trackID); err != nil {
		return nil, err
	}
	rows, err := ParseSingleTrackInput(raw, columnName)
	if err != nil {
		return nil, err
	}
	res, err := s.applyParsedTrackRows(ctx, fest.ID, ev, rows, trackID, userID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackImported, pkgAudit.TargetJudgingTrack, trackID,
			fmt.Sprintf("Imported %d entries into track %s", res.AssignedCount+res.MovedCount, trackID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, TrackID: trackID, Details: map[string]any{"assigned": res.AssignedCount, "moved": res.MovedCount, "unmatched": len(res.Unmatched)}},
		)
	}
	return res, err
}

func (s *Service) ImportMultiTrackEntries(ctx context.Context, festSlug, eventSlug, userID string, raw []byte, entryColumn, trackColumn string) (*TrackImportResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	rows, err := ParseMultiTrackCSV(raw, entryColumn, trackColumn)
	if err != nil {
		return nil, err
	}
	res, err := s.applyParsedTrackRows(ctx, fest.ID, ev, rows, "", userID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackImported, pkgAudit.TargetJudgingTrack, ev.ID,
			fmt.Sprintf("Multi-track CSV import: %d assigned, %d moved", res.AssignedCount, res.MovedCount),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, Details: map[string]any{"assigned": res.AssignedCount, "moved": res.MovedCount, "unmatched": len(res.Unmatched)}},
		)
	}
	return res, err
}

func (s *Service) applyParsedTrackRows(ctx context.Context, festID string, ev *EventInfo, rows []parsedEntryRow, fixedTrackID, actorID string) (*TrackImportResult, error) {
	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}
	lookup := buildEntryLookup(eligible)

	trackByName := make(map[string]string)
	if fixedTrackID == "" {
		tracks, err := s.repo.ListTracks(ctx, ev.ID)
		if err != nil {
			return nil, err
		}
		for _, tr := range tracks {
			trackByName[strings.ToLower(strings.TrimSpace(tr.Name))] = tr.ID
		}
	}

	existingMap, err := s.repo.GetEventTrackEntryMap(ctx, ev.ID)
	if err != nil {
		return nil, err
	}

	res := &TrackImportResult{Unmatched: []UnmatchedImportRow{}}
	for _, row := range rows {
		targetTrackID := fixedTrackID
		if targetTrackID == "" {
			if row.TrackName == "" {
				res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "missing track name"})
				continue
			}
			tid, ok := trackByName[strings.ToLower(strings.TrimSpace(row.TrackName))]
			if !ok {
				res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: row.RowNumber, Value: row.TrackName, Reason: "unknown track name"})
				continue
			}
			targetTrackID = tid
		}

		entry, ok := lookup.match(row.EntryKey)
		if !ok {
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: row.RowNumber, Value: row.EntryKey, Reason: "no confirmed team/participant matched"})
			continue
		}

		key := entry.Key()
		if curTrack, exists := existingMap[key]; exists {
			if curTrack == targetTrackID {
				res.AlreadyAssignedCount++
				continue
			}
			if err := s.repo.UpsertTrackEntry(ctx, festID, ev.ID, targetTrackID, entry.Subject(), AssignedViaImport, actorID); err != nil {
				return nil, err
			}
			existingMap[key] = targetTrackID
			res.MovedCount++
			continue
		}
		if err := s.repo.UpsertTrackEntry(ctx, festID, ev.ID, targetTrackID, entry.Subject(), AssignedViaImport, actorID); err != nil {
			return nil, err
		}
		existingMap[key] = targetTrackID
		res.AssignedCount++
	}
	return res, nil
}

func (s *Service) AssignTracksFromForm(ctx context.Context, festSlug, eventSlug, userID string, req AssignTracksFromFormRequest) (*TrackImportResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.FormID) == "" || strings.TrimSpace(req.TrackFieldID) == "" {
		return nil, ErrInvalidImportData
	}
	belongs, err := s.repo.FormBelongsToEvent(ctx, fest.ID, ev.ID, req.FormID)
	if err != nil {
		return nil, err
	}
	if !belongs {
		return nil, ErrFormNotFound
	}

	tracks, err := s.repo.ListTracks(ctx, ev.ID)
	if err != nil {
		return nil, err
	}
	trackByID := make(map[string]bool, len(tracks))
	trackByName := make(map[string]string, len(tracks))
	for _, tr := range tracks {
		trackByID[tr.ID] = true
		trackByName[strings.ToLower(strings.TrimSpace(tr.Name))] = tr.ID
	}

	valueMapNorm := make(map[string]string, len(req.ValueToTrackMap))
	for rawVal, tid := range req.ValueToTrackMap {
		if trackByID[tid] {
			valueMapNorm[strings.ToLower(strings.TrimSpace(rawVal))] = tid
		}
	}

	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}
	lookup := buildEntryLookup(eligible)

	responses, err := s.repo.ListFormResponses(ctx, fest.ID, req.FormID, req.OnlyShortlisted)
	if err != nil {
		return nil, err
	}
	existingMap, err := s.repo.GetEventTrackEntryMap(ctx, ev.ID)
	if err != nil {
		return nil, err
	}

	res := &TrackImportResult{Unmatched: []UnmatchedImportRow{}}
	for idx, resp := range responses {
		rawTrack := extractAnswerString(resp.Answers, req.TrackFieldID)
		if rawTrack == "" {
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: idx + 1, Value: resp.ID, Reason: "missing track answer"})
			continue
		}
		normTrack := strings.ToLower(strings.TrimSpace(rawTrack))
		targetTrackID, ok := valueMapNorm[normTrack]
		if !ok {
			targetTrackID, ok = trackByName[normTrack]
		}
		if !ok {
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: idx + 1, Value: resp.ID, Reason: "track value did not match any event track"})
			continue
		}

		// Match entry: 1) team_id / user_id / external_id first, 2) team_name_field_id, 3) email_field_id
		var matched EligibleEntry
		var found bool
		if resp.TeamID != nil && *resp.TeamID != "" {
			matched, found = lookup.byKey["team:"+*resp.TeamID]
		}
		if !found && resp.UserID != nil && *resp.UserID != "" {
			matched, found = lookup.byKey["user:"+*resp.UserID]
		}
		if !found && resp.ExternalID != nil && *resp.ExternalID != "" {
			ext := strings.TrimSpace(*resp.ExternalID)
			if e, ok := lookup.byKey["team:"+ext]; ok {
				matched, found = e, true
			} else if e, ok := lookup.byKey["user:"+ext]; ok {
				matched, found = e, true
			}
		}
		if !found && req.TeamNameFieldID != "" {
			if nameVal := extractAnswerString(resp.Answers, req.TeamNameFieldID); nameVal != "" {
				matched, found = lookup.match(nameVal)
			}
		}
		if !found && req.EmailFieldID != "" {
			if emailVal := extractAnswerString(resp.Answers, req.EmailFieldID); emailVal != "" {
				matched, found = lookup.match(emailVal)
			}
		}
		if !found {
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: idx + 1, Value: resp.ID, Reason: "could not match response to a confirmed team/participant"})
			continue
		}

		key := matched.Key()
		if curTrack, exists := existingMap[key]; exists {
			if curTrack == targetTrackID {
				res.AlreadyAssignedCount++
				continue
			}
			if err := s.repo.UpsertTrackEntry(ctx, fest.ID, ev.ID, targetTrackID, matched.Subject(), AssignedViaForm, userID); err != nil {
				return nil, err
			}
			existingMap[key] = targetTrackID
			res.MovedCount++
			continue
		}
		if err := s.repo.UpsertTrackEntry(ctx, fest.ID, ev.ID, targetTrackID, matched.Subject(), AssignedViaForm, userID); err != nil {
			return nil, err
		}
		existingMap[key] = targetTrackID
		res.AssignedCount++
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingTrackFormSynced, pkgAudit.TargetJudgingTrack, ev.ID,
		fmt.Sprintf("Synced tracks from CanvasFlow form %s (%d assigned, %d moved)", req.FormID, res.AssignedCount, res.MovedCount),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, Details: map[string]any{"form_id": req.FormID, "assigned": res.AssignedCount, "moved": res.MovedCount}},
	)
	return res, nil
}

