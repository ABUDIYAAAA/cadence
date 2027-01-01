package judging

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/realtime"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// EventOrganiserChecker reports whether userID is an Event Organiser for the given event.
type EventOrganiserChecker func(ctx context.Context, festID, eventID, userID string) (bool, error)

// RealtimePublisher is the narrow seam used to stream live leaderboard/lineup updates over WebSockets.
type RealtimePublisher interface {
	Publish(ctx context.Context, topic string, env realtime.Envelope) error
}

// PanelsReleasedRecipient describes one participant or judge notified when panels/lineup are released.
type PanelsReleasedRecipient struct {
	UserID    string
	Role      string // "participant" | "judge"
	PanelName string
	Venue     string
	ETA       *time.Time
}

type PanelsReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, recipients []PanelsReleasedRecipient)
type LeaderboardReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, userIDs []string)
type SubmissionFormReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, userIDs []string)

type Service struct {
	repo                    *Repository
	festsSvc                *fests.Service
	isEventOrganiser        EventOrganiserChecker
	publisher               RealtimePublisher
	auditor                 pkgAudit.Recorder
	panelsReleasedNotifier  PanelsReleasedNotifier
	leaderboardRelNotifier  LeaderboardReleasedNotifier
	submissionFormNotifier  SubmissionFormReleasedNotifier
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

func (s *Service) WithEventOrganiserChecker(fn EventOrganiserChecker) *Service {
	s.isEventOrganiser = fn
	return s
}

func (s *Service) WithRealtimePublisher(pub RealtimePublisher) *Service {
	s.publisher = pub
	return s
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	return s
}

func (s *Service) WithPanelsReleasedNotifier(fn PanelsReleasedNotifier) *Service {
	s.panelsReleasedNotifier = fn
	return s
}

func (s *Service) WithLeaderboardReleasedNotifier(fn LeaderboardReleasedNotifier) *Service {
	s.leaderboardRelNotifier = fn
	return s
}

func (s *Service) WithSubmissionFormReleasedNotifier(fn SubmissionFormReleasedNotifier) *Service {
	s.submissionFormNotifier = fn
	return s
}

func (s *Service) authorizeFestJudgingManage(ctx context.Context, festSlug, userID string) (*fests.Fest, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestJudgingManage)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return fest, nil
}

func (s *Service) authorizeEventJudgingManage(ctx context.Context, festSlug, eventSlug, userID string) (*fests.Fest, *EventInfo, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, nil, err
	}
	if access.HasPermission(fests.PermFestJudgingManage) || access.HasPermission(fests.PermFestEventsUpdate) {
		return fest, ev, nil
	}
	if s.isEventOrganiser != nil {
		ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID)
		if oErr == nil && ok {
			return fest, ev, nil
		}
	}
	return nil, nil, ErrForbidden
}

func (s *Service) authorizePanelRead(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) (*fests.Fest, *EventInfo, *Panel, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, nil, nil, err
	}
	panel, err := s.repo.GetPanelByID(ctx, roundID, panelID)
	if err != nil {
		return nil, nil, nil, err
	}
	if access.HasPermission(fests.PermFestJudgingManage) || access.HasPermission(fests.PermFestEventsUpdate) {
		return fest, ev, panel, nil
	}
	if s.isEventOrganiser != nil {
		if ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID); oErr == nil && ok {
			return fest, ev, panel, nil
		}
	}
	if ok, jErr := s.repo.IsJudgeOnPanel(ctx, panel.ID, userID); jErr == nil && ok {
		return fest, ev, panel, nil
	}
	return nil, nil, nil, ErrForbidden
}

// --- Fest-Level Judge Endpoints ---

func (s *Service) ListFestJudges(ctx context.Context, festSlug, userID string) ([]FestJudgeMember, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	// Any organiser / judging manager / event organiser may need the judge picker;
	// non-organiser participants & judges cannot list all fest judges unless they hold judging.manage.
	if !access.IsOrganiser && !access.HasPermission(fests.PermFestJudgingManage) {
		return nil, ErrForbidden
	}
	return s.repo.ListFestJudges(ctx, fest.ID)
}

func (s *Service) ListMyPanels(ctx context.Context, festSlug, userID string) ([]JudgeAssignedPanel, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	return s.repo.ListJudgePanels(ctx, fest.ID, userID)
}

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
	belongs, err := s.repo.FormBelongsToFest(ctx, fest.ID, req.FormID)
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
			res.Unmatched = append(res.Unmatched, UnmatchedImportRow{Row: idx + 1, Value: rawTrack, Reason: "track value did not match any event track"})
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

// --- Rounds ---

func (s *Service) ListRounds(ctx context.Context, festSlug, eventSlug, userID string, trackID *string) ([]Round, error) {
	_, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListRounds(ctx, ev.ID, trackID)
}

func (s *Service) CreateRound(ctx context.Context, festSlug, eventSlug, userID string, req CreateRoundRequest) (*Round, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidRoundName
	}
	roundType := strings.ToLower(strings.TrimSpace(req.RoundType))
	if roundType == "" {
		roundType = RoundTypeJudging
	}
	if !isValidRoundType(roundType) {
		return nil, ErrInvalidRoundType
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = RoundStatusDraft
	}
	if !isValidRoundStatus(status) {
		return nil, ErrInvalidRoundStatus
	}
	if err := s.validateRoundReferences(ctx, fest.ID, ev.ID, req.TrackID, req.FormID, req.PreviousRoundID); err != nil {
		return nil, err
	}
	order := req.RoundOrder
	if order <= 0 {
		order = 1
	}
	expMins := req.ExpectedMinutesPerTeam
	if expMins < 1 || expMins > 240 {
		expMins = 10
	}
	onCall := 2
	if req.OnCallCount != nil && *req.OnCallCount >= 0 && *req.OnCallCount <= 50 {
		onCall = *req.OnCallCount
	}
	lbVis := strings.ToLower(strings.TrimSpace(req.LeaderboardVisibility))
	if lbVis == "" {
		lbVis = LeaderboardVisibilityOrganisers
	}
	if lbVis != LeaderboardVisibilityOrganisers && lbVis != LeaderboardVisibilityPublic {
		return nil, ErrInvalidLeaderboardCfg
	}
	metric := strings.ToLower(strings.TrimSpace(req.RankingMetric))
	if metric == "" {
		metric = RankingMetricAvg
	}
	if metric != RankingMetricAvg && metric != RankingMetricSum {
		return nil, ErrInvalidLeaderboardCfg
	}
	tieMode := strings.ToLower(strings.TrimSpace(req.TieBreakerMode))
	if tieMode == "" {
		tieMode = TieBreakerCompetition
	}
	if tieMode != TieBreakerCompetition && tieMode != TieBreakerDense && tieMode != TieBreakerRowNumber {
		return nil, ErrInvalidLeaderboardCfg
	}

	createdBy := userID
	created, err := s.repo.CreateRound(ctx, Round{
		FestID:                 fest.ID,
		EventID:                ev.ID,
		TrackID:                trimPtr(req.TrackID),
		FormID:                 trimPtr(req.FormID),
		PreviousRoundID:        trimPtr(req.PreviousRoundID),
		Name:                   name,
		Description:            strings.TrimSpace(req.Description),
		RoundType:              roundType,
		RoundOrder:             order,
		Status:                 status,
		StartTime:              req.StartTime,
		EndTime:                req.EndTime,
		SubmissionDeadline:     req.SubmissionDeadline,
		ExpectedMinutesPerTeam: expMins,
		OnCallCount:            onCall,
		WaitingRoom:            strings.TrimSpace(req.WaitingRoom),
		LineupPublished:        req.LineupPublished,
		LeaderboardVisibility:  lbVis,
		LeaderboardLive:        req.LeaderboardLive,
		RankingMetric:          metric,
		TieBreakerMode:         tieMode,
		CreatedBy:              &createdBy,
	})
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRoundCreated, pkgAudit.TargetJudgingRound, created.ID,
		fmt.Sprintf("Created %s round %q in %s", created.RoundType, created.Name, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: created.ID, TrackID: derefStr(created.TrackID), Details: map[string]any{"name": created.Name, "round_type": created.RoundType, "status": created.Status}},
	)
	s.maybeNotifyRoundReleases(ctx, fest, ev, nil, created)
	return created, nil
}

func (s *Service) UpdateRound(ctx context.Context, festSlug, eventSlug, roundID, userID string, req UpdateRoundRequest) (*Round, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	before := *existing
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, ErrInvalidRoundName
		}
		existing.Name = n
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.RoundType != nil {
		rt := strings.ToLower(strings.TrimSpace(*req.RoundType))
		if !isValidRoundType(rt) {
			return nil, ErrInvalidRoundType
		}
		existing.RoundType = rt
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if !isValidRoundStatus(st) {
			return nil, ErrInvalidRoundStatus
		}
		existing.Status = st
	}
	if req.RoundOrder != nil && *req.RoundOrder > 0 {
		existing.RoundOrder = *req.RoundOrder
	}
	if req.TrackID != nil {
		existing.TrackID = trimPtr(req.TrackID)
	}
	if req.FormID != nil {
		existing.FormID = trimPtr(req.FormID)
	}
	if req.PreviousRoundID != nil {
		prev := trimPtr(req.PreviousRoundID)
		if prev != nil && *prev == existing.ID {
			return nil, ErrCrossEventReference
		}
		existing.PreviousRoundID = prev
	}
	if req.StartTime != nil {
		existing.StartTime = req.StartTime
	}
	if req.EndTime != nil {
		existing.EndTime = req.EndTime
	}
	if req.SubmissionDeadline != nil {
		existing.SubmissionDeadline = req.SubmissionDeadline
	}
	if req.ExpectedMinutesPerTeam != nil && *req.ExpectedMinutesPerTeam >= 1 && *req.ExpectedMinutesPerTeam <= 240 {
		existing.ExpectedMinutesPerTeam = *req.ExpectedMinutesPerTeam
	}
	if req.OnCallCount != nil && *req.OnCallCount >= 0 && *req.OnCallCount <= 50 {
		existing.OnCallCount = *req.OnCallCount
	}
	if req.WaitingRoom != nil {
		existing.WaitingRoom = strings.TrimSpace(*req.WaitingRoom)
	}
	if req.LineupPublished != nil {
		existing.LineupPublished = *req.LineupPublished
	}
	if req.LeaderboardVisibility != nil {
		v := strings.ToLower(strings.TrimSpace(*req.LeaderboardVisibility))
		if v != LeaderboardVisibilityOrganisers && v != LeaderboardVisibilityPublic {
			return nil, ErrInvalidLeaderboardCfg
		}
		existing.LeaderboardVisibility = v
	}
	if req.LeaderboardLive != nil {
		existing.LeaderboardLive = *req.LeaderboardLive
	}
	if req.RankingMetric != nil {
		m := strings.ToLower(strings.TrimSpace(*req.RankingMetric))
		if m != RankingMetricAvg && m != RankingMetricSum {
			return nil, ErrInvalidLeaderboardCfg
		}
		existing.RankingMetric = m
	}
	if req.TieBreakerMode != nil {
		tm := strings.ToLower(strings.TrimSpace(*req.TieBreakerMode))
		if tm != TieBreakerCompetition && tm != TieBreakerDense && tm != TieBreakerRowNumber {
			return nil, ErrInvalidLeaderboardCfg
		}
		existing.TieBreakerMode = tm
	}
	if err := s.validateRoundReferences(ctx, fest.ID, ev.ID, existing.TrackID, existing.FormID, existing.PreviousRoundID); err != nil {
		return nil, err
	}
	updated, err := s.repo.UpdateRound(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRoundUpdated, pkgAudit.TargetJudgingRound, updated.ID,
		fmt.Sprintf("Updated round %q in %s", updated.Name, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: updated.ID, TrackID: derefStr(updated.TrackID), Details: map[string]any{
			"status":                 updated.Status,
			"lineup_published":       updated.LineupPublished,
			"leaderboard_visibility": updated.LeaderboardVisibility,
			"leaderboard_live":       updated.LeaderboardLive,
		}},
	)
	s.maybeNotifyRoundReleases(ctx, fest, ev, &before, updated)
	return updated, nil
}

func (s *Service) DeleteRound(ctx context.Context, festSlug, eventSlug, roundID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteRound(ctx, ev.ID, roundID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRoundDeleted, pkgAudit.TargetJudgingRound, roundID,
		fmt.Sprintf("Deleted round %s from %s", roundID, ev.Slug),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID},
	)
	return nil
}

func (s *Service) validateRoundReferences(ctx context.Context, festID, eventID string, trackID, formID, prevRoundID *string) error {
	if t := trimPtr(trackID); t != nil {
		if _, err := s.repo.GetTrackByID(ctx, eventID, *t); err != nil {
			return ErrCrossEventReference
		}
	}
	if f := trimPtr(formID); f != nil {
		ok, err := s.repo.FormBelongsToFest(ctx, festID, *f)
		if err != nil {
			return err
		}
		if !ok {
			return ErrFormNotFound
		}
	}
	if p := trimPtr(prevRoundID); p != nil {
		if _, err := s.repo.GetRoundByID(ctx, eventID, *p); err != nil {
			return ErrCrossEventReference
		}
	}
	return nil
}

// --- Panels & Judge Assignment ---

func (s *Service) ListPanels(ctx context.Context, festSlug, eventSlug, roundID, userID string) ([]Panel, error) {
	_, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	return s.repo.ListPanels(ctx, roundID)
}

func (s *Service) CreatePanel(ctx context.Context, festSlug, eventSlug, roundID, userID string, req CreatePanelRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidPanelName
	}
	createdBy := userID
	p, err := s.repo.CreatePanel(ctx, Panel{
		FestID:      fest.ID,
		EventID:     ev.ID,
		RoundID:     roundID,
		Name:        name,
		Venue:       strings.TrimSpace(req.Venue),
		Description: strings.TrimSpace(req.Description),
		SortOrder:   req.SortOrder,
		CreatedBy:   &createdBy,
	})
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelCreated, pkgAudit.TargetJudgingPanel, p.ID,
		fmt.Sprintf("Created panel %q (%s) in round %s", p.Name, p.Venue, roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: p.ID, Details: map[string]any{"name": p.Name, "venue": p.Venue}},
	)
	return p, nil
}

func (s *Service) UpdatePanel(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string, req UpdatePanelRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	existing, err := s.repo.GetPanelByID(ctx, roundID, panelID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, ErrInvalidPanelName
		}
		existing.Name = n
	}
	if req.Venue != nil {
		existing.Venue = strings.TrimSpace(*req.Venue)
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.SortOrder != nil {
		existing.SortOrder = *req.SortOrder
	}
	updated, err := s.repo.UpdatePanel(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelUpdated, pkgAudit.TargetJudgingPanel, updated.ID,
		fmt.Sprintf("Updated panel %q (%s)", updated.Name, updated.Venue),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: updated.ID, Details: map[string]any{"name": updated.Name, "venue": updated.Venue}},
	)
	return updated, nil
}

func (s *Service) DeletePanel(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if err := s.repo.DeletePanel(ctx, roundID, panelID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelDeleted, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Deleted panel %s from round %s", panelID, roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID},
	)
	return nil
}

func (s *Service) CopyPanelsFromRound(ctx context.Context, festSlug, eventSlug, targetRoundID, sourceRoundID, userID string) ([]Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sourceRoundID) == "" || sourceRoundID == targetRoundID {
		return nil, ErrSameRoundCopy
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, targetRoundID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, sourceRoundID); err != nil {
		return nil, ErrCrossEventReference
	}
	panels, err := s.repo.CopyPanelsFromRound(ctx, fest.ID, ev.ID, sourceRoundID, targetRoundID, userID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelsCopied, pkgAudit.TargetJudgingRound, targetRoundID,
			fmt.Sprintf("Copied %d panels from round %s to round %s", len(panels), sourceRoundID, targetRoundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: targetRoundID, Details: map[string]any{"source_round_id": sourceRoundID, "panel_count": len(panels)}},
		)
	}
	return panels, err
}

func (s *Service) AssignPanelJudges(ctx context.Context, festSlug, eventSlug, roundID, panelID, actorID string, req AssignJudgesRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return nil, err
	}
	if len(req.UserIDs) == 0 {
		return nil, ErrInvalidImportData
	}

	cleaned := make([]string, 0, len(req.UserIDs))
	seen := make(map[string]bool, len(req.UserIDs))
	for _, raw := range req.UserIDs {
		uid := strings.TrimSpace(raw)
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		ok, err := s.repo.IsFestJudge(ctx, fest.ID, uid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrNotJudgeRole
		}
		cleaned = append(cleaned, uid)
	}
	if len(cleaned) == 0 {
		return nil, ErrInvalidImportData
	}
	if err := s.repo.AddPanelJudges(ctx, panelID, cleaned, actorID); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelJudgesAssigned, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Assigned %d judge(s) to panel %s", len(cleaned), panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, Details: map[string]any{"judge_user_ids": cleaned}},
	)
	return s.repo.GetPanelByID(ctx, roundID, panelID)
}

func (s *Service) RemovePanelJudge(ctx context.Context, festSlug, eventSlug, roundID, panelID, judgeUserID, actorID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return err
	}
	if err := s.repo.RemovePanelJudge(ctx, panelID, judgeUserID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelJudgeRemoved, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Removed judge %s from panel %s", judgeUserID, panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: judgeUserID},
	)
	return nil
}

// --- Panel Entries & Distribution ---

func (s *Service) ListPanelEntries(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) ([]PanelEntry, error) {
	_, _, _, err := s.authorizePanelRead(ctx, festSlug, eventSlug, roundID, panelID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPanelEntries(ctx, roundID, panelID)
}

func (s *Service) AssignPanelEntries(ctx context.Context, festSlug, eventSlug, roundID, panelID, actorID string, req AssignEntriesRequest) ([]PanelEntry, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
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
	eligibleByKey := make(map[string]bool, len(eligible))
	for _, e := range eligible {
		eligibleByKey[e.Key()] = true
	}
	for _, subj := range subjects {
		if !eligibleByKey[subj.Key()] {
			return nil, ErrEntryNotConfirmed
		}
	}

	if err := s.repo.UpsertPanelEntries(ctx, fest.ID, ev.ID, roundID, panelID, subjects, AssignedViaManual, actorID); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelEntriesAssigned, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Manually assigned %d entry/entries to panel %s", len(subjects), panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, Details: map[string]any{"count": len(subjects)}},
	)
	return s.repo.ListPanelEntries(ctx, roundID, panelID)
}

func (s *Service) RemovePanelEntry(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, actorID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if err := s.repo.DeletePanelEntry(ctx, roundID, panelID, entryID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelEntryRemoved, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Removed entry %s from panel %s", entryID, panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID},
	)
	return nil
}

func (s *Service) AutoDistributeEntries(ctx context.Context, festSlug, eventSlug, roundID, actorID string, req AutoDistributeRequest) (*AutoDistributeResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	panels, err := s.repo.ListPanels(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	if len(panels) == 0 {
		return nil, ErrNoPanelsToDistribute
	}

	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}

	// Filter by track if the round is track-scoped.
	if round.TrackID != nil && *round.TrackID != "" {
		trackMap, err := s.repo.GetEventTrackEntryMap(ctx, ev.ID)
		if err != nil {
			return nil, err
		}
		filtered := make([]EligibleEntry, 0, len(eligible))
		for _, e := range eligible {
			if trackMap[e.Key()] == *round.TrackID {
				filtered = append(filtered, e)
			}
		}
		eligible = filtered
	}

	// Optionally filter to only entries that submitted the round's linked CanvasFlow form.
	if req.OnlySubmitted && round.FormID != nil && *round.FormID != "" {
		submittedKeys, err := s.repo.ListSubmittedSubjectKeys(ctx, fest.ID, *round.FormID)
		if err != nil {
			return nil, err
		}
		filtered := make([]EligibleEntry, 0, len(eligible))
		for _, e := range eligible {
			if submittedKeys[e.Key()] {
				filtered = append(filtered, e)
			}
		}
		eligible = filtered
	}

	existingAssignments := make(map[string]string)
	existingCounts := make(map[string]int, len(panels))
	if !req.Reset {
		existingAssignments, err = s.repo.GetRoundPanelAssignments(ctx, round.ID)
		if err != nil {
			return nil, err
		}
		for _, pid := range existingAssignments {
			existingCounts[pid]++
		}
	}

	pending := make([]EntrySubject, 0, len(eligible))
	skippedExisting := 0
	for _, e := range eligible {
		if !req.Reset {
			if _, already := existingAssignments[e.Key()]; already {
				skippedExisting++
				continue
			}
		}
		pending = append(pending, e.Subject())
	}

	plan := ComputeBalancedDistribution(panels, pending, existingCounts, req.Shuffle, cryptoRandIntn)
	if err := s.repo.ApplyDistributionPlan(ctx, fest.ID, ev.ID, round.ID, req.Reset, plan, actorID); err != nil {
		return nil, err
	}

	updatedPanels, err := s.repo.ListPanels(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	summaries := make([]PanelDistributionSummary, 0, len(updatedPanels))
	totalAssigned := 0
	for _, p := range updatedPanels {
		summaries = append(summaries, PanelDistributionSummary{
			PanelID:    p.ID,
			PanelName:  p.Name,
			Venue:      p.Venue,
			EntryCount: p.EntryCount,
		})
		totalAssigned += p.EntryCount
	}
	res := &AutoDistributeResult{
		RoundID:            round.ID,
		NewlyAssignedCount: len(pending),
		TotalAssignedCount: totalAssigned,
		SkippedExisting:    skippedExisting,
		Panels:             summaries,
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingAutoDistributed, pkgAudit.TargetJudgingRound, round.ID,
		fmt.Sprintf("Auto-distributed %d entries across %d panels in round %s", res.NewlyAssignedCount, len(summaries), round.Name),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: round.ID, Details: map[string]any{"newly_assigned": res.NewlyAssignedCount, "total_assigned": res.TotalAssignedCount, "reset": req.Reset, "shuffle": req.Shuffle}},
	)
	return res, nil
}

// ComputeBalancedDistribution assigns pending entries to panels using least-loaded selection
// (ties broken by panel order), preserving existing panel loads so all panels stay balanced
// within +/- 1 entry.
func ComputeBalancedDistribution(
	panels []Panel,
	pending []EntrySubject,
	existingCounts map[string]int,
	shuffle bool,
	randIntn func(int) int,
) map[string][]EntrySubject {
	plan := make(map[string][]EntrySubject, len(panels))
	if len(panels) == 0 || len(pending) == 0 {
		return plan
	}

	items := make([]EntrySubject, len(pending))
	copy(items, pending)
	if shuffle && randIntn != nil && len(items) > 1 {
		for i := len(items) - 1; i > 0; i-- {
			j := randIntn(i + 1)
			items[i], items[j] = items[j], items[i]
		}
	}

	loads := make([]int, len(panels))
	for i, p := range panels {
		loads[i] = existingCounts[p.ID]
	}

	for _, subj := range items {
		bestIdx := 0
		for i := 1; i < len(panels); i++ {
			if loads[i] < loads[bestIdx] {
				bestIdx = i
			}
		}
		pid := panels[bestIdx].ID
		plan[pid] = append(plan[pid], subj)
		loads[bestIdx]++
	}
	return plan
}

// --- Helpers ---

type entryLookup struct {
	byKey   map[string]EligibleEntry
	byName  map[string]EligibleEntry
	byEmail map[string]EligibleEntry
}

func buildEntryLookup(entries []EligibleEntry) entryLookup {
	l := entryLookup{
		byKey:   make(map[string]EligibleEntry, len(entries)),
		byName:  make(map[string]EligibleEntry, len(entries)),
		byEmail: make(map[string]EligibleEntry, len(entries)*2),
	}
	for _, e := range entries {
		l.byKey[e.Key()] = e
		if e.TeamName != "" {
			l.byName[strings.ToLower(strings.TrimSpace(e.TeamName))] = e
		}
		if e.UserName != "" {
			l.byName[strings.ToLower(strings.TrimSpace(e.UserName))] = e
		}
		if e.UserEmail != "" {
			l.byEmail[strings.ToLower(strings.TrimSpace(e.UserEmail))] = e
		}
		if e.LeaderEmail != "" {
			l.byEmail[strings.ToLower(strings.TrimSpace(e.LeaderEmail))] = e
		}
		for _, em := range e.MemberEmails {
			if em != "" {
				l.byEmail[strings.ToLower(strings.TrimSpace(em))] = e
			}
		}
	}
	return l
}

func (l entryLookup) match(raw string) (EligibleEntry, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return EligibleEntry{}, false
	}
	if e, ok := l.byName[norm]; ok {
		return e, true
	}
	if e, ok := l.byEmail[norm]; ok {
		return e, true
	}
	if e, ok := l.byKey["team:"+raw]; ok {
		return e, true
	}
	if e, ok := l.byKey["user:"+raw]; ok {
		return e, true
	}
	return EligibleEntry{}, false
}

func normalizeSubjectsForEvent(ev *EventInfo, req AssignEntriesRequest) ([]EntrySubject, error) {
	var subjects []EntrySubject
	seen := make(map[string]bool)
	if ev.ParticipationMode == "team" {
		if len(req.TeamIDs) == 0 || len(req.UserIDs) > 0 {
			return nil, ErrInvalidSubject
		}
		for _, raw := range req.TeamIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			idCopy := id
			subjects = append(subjects, EntrySubject{TeamID: &idCopy})
		}
	} else {
		if len(req.UserIDs) == 0 || len(req.TeamIDs) > 0 {
			return nil, ErrInvalidSubject
		}
		for _, raw := range req.UserIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			idCopy := id
			subjects = append(subjects, EntrySubject{UserID: &idCopy})
		}
	}
	if len(subjects) == 0 {
		return nil, ErrInvalidSubject
	}
	return subjects, nil
}

func isValidRoundType(rt string) bool {
	return rt == RoundTypeSubmission || rt == RoundTypeJudging || rt == RoundTypeHybrid
}

func isValidRoundStatus(st string) bool {
	return st == RoundStatusDraft || st == RoundStatusActive || st == RoundStatusClosed
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	return &t
}

func cryptoRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func mapFestErr(err error) error {
	if err == fests.ErrForbidden {
		return ErrForbidden
	}
	return err
}
