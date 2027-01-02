package judging

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/realtime"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// authorizeEventCoordinator allows volunteers and above (fest.judging.coordinate, fest.judging.manage,
// fest.events.update, or event organisers) — explicitly denying judges and participants.
func (s *Service) authorizeEventCoordinator(ctx context.Context, festSlug, eventSlug, userID string) (*fests.Fest, *EventInfo, error) {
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
	if access.HasPermission(fests.PermFestJudgingCoordinate) ||
		access.HasPermission(fests.PermFestJudgingManage) ||
		access.HasPermission(fests.PermFestEventsUpdate) {
		return fest, ev, nil
	}
	if s.isEventOrganiser != nil {
		if ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID); oErr == nil && ok {
			return fest, ev, nil
		}
	}
	return nil, nil, ErrForbidden
}

// --- Rubrics ---

func (s *Service) GetRubric(ctx context.Context, festSlug, eventSlug, roundID, userID string) (*Rubric, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}

	allowed := access.HasPermission(fests.PermFestJudgingManage) ||
		access.HasPermission(fests.PermFestJudgingCoordinate) ||
		access.HasPermission(fests.PermFestEventsUpdate)
	if !allowed && s.isEventOrganiser != nil {
		if ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID); oErr == nil && ok {
			allowed = true
		}
	}
	if !allowed && round.Status != RoundStatusDraft && access.HasPermission(fests.PermFestJudgingScore) {
		// Allow active judges assigned to any panel in this non-draft round to view the rubric.
		panels, pErr := s.repo.ListPanels(ctx, roundID)
		if pErr == nil {
			for _, p := range panels {
				for _, j := range p.Judges {
					if j.UserID == userID {
						allowed = true
						break
					}
				}
			}
		}
	}
	if !allowed {
		return nil, ErrForbidden
	}
	return s.repo.GetRubricByRound(ctx, roundID)
}

func (s *Service) UpsertRubric(ctx context.Context, festSlug, eventSlug, roundID, userID string, req UpsertRubricRequest) (*Rubric, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.ScoresLocked {
		return nil, ErrScoresLocked
	}

	mode := strings.ToLower(strings.TrimSpace(req.ScoringMode))
	if mode == "" {
		mode = ScoringModeSimple
	}
	if mode != ScoringModeSimple && mode != ScoringModeWeighted {
		return nil, ErrInvalidScoringMode
	}
	targetMax := req.TargetMaxScore
	if targetMax <= 0 {
		targetMax = 100
	}
	if len(req.Criteria) == 0 {
		return nil, ErrInvalidRubric
	}

	criteria := make([]RubricCriterion, 0, len(req.Criteria))
	for idx, in := range req.Criteria {
		name := strings.TrimSpace(in.Name)
		if name == "" || in.MaxScore <= 0 {
			return nil, ErrInvalidRubric
		}
		minScore := 0.0
		if in.MinScore != nil {
			minScore = *in.MinScore
		} else if req.NegativeMarking {
			minScore = -in.MaxScore
		}
		if !req.NegativeMarking && minScore < 0 {
			minScore = 0
		}
	const maxNumeric8_2 = 999999.99
	if in.MaxScore > maxNumeric8_2 || math.IsNaN(in.MaxScore) || math.IsInf(in.MaxScore, 0) {
		return nil, ErrInvalidRubric
	}
	if minScore >= in.MaxScore || math.Abs(minScore) > maxNumeric8_2 || math.IsNaN(minScore) || math.IsInf(minScore, 0) {
		return nil, ErrInvalidRubric
	}
	weight := 1.0
	if in.Weight != nil && *in.Weight >= 0 {
		if *in.Weight > maxNumeric8_2 || math.IsNaN(*in.Weight) || math.IsInf(*in.Weight, 0) {
			return nil, ErrInvalidRubric
		}
		weight = *in.Weight
	}
	allowEmpty := req.AllowEmptyDefault
	if in.AllowEmpty != nil {
		allowEmpty = *in.AllowEmpty
	}
	defVal := 0.0
	if in.DefaultValue != nil {
		defVal = *in.DefaultValue
	}
	if defVal < minScore || defVal > in.MaxScore || math.Abs(defVal) > maxNumeric8_2 || math.IsNaN(defVal) || math.IsInf(defVal, 0) {
		return nil, ErrInvalidRubric
	}
		sortOrder := in.SortOrder
		if sortOrder == 0 {
			sortOrder = idx + 1
		}
		criteria = append(criteria, RubricCriterion{
			Name:         name,
			Description:  strings.TrimSpace(in.Description),
			MinScore:     minScore,
			MaxScore:     in.MaxScore,
			Weight:       weight,
			AllowEmpty:   allowEmpty,
			DefaultValue: defVal,
			SortOrder:    sortOrder,
		})
	}

	createdBy := userID
	rub, err := s.repo.UpsertRubric(ctx, Rubric{
		FestID:            fest.ID,
		EventID:           ev.ID,
		RoundID:           roundID,
		ScoringMode:       mode,
		TargetMaxScore:    targetMax,
		AllowEmptyDefault: req.AllowEmptyDefault,
		NegativeMarking:   req.NegativeMarking,
		Criteria:          criteria,
		CreatedBy:         &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRubricUpserted, pkgAudit.TargetJudgingRubric, rub.ID,
			fmt.Sprintf("Upserted %s rubric (%d criteria) for round %s", rub.ScoringMode, len(rub.Criteria), roundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, EntityID: rub.ID, Details: map[string]any{"scoring_mode": rub.ScoringMode, "target_max_score": rub.TargetMaxScore, "negative_marking": rub.NegativeMarking, "criteria_count": len(rub.Criteria)}},
		)
	}
	return rub, err
}

func (s *Service) CopyRubricFromRound(ctx context.Context, festSlug, eventSlug, targetRoundID, sourceRoundID, userID string) (*Rubric, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sourceRoundID) == "" || sourceRoundID == targetRoundID {
		return nil, ErrSameRoundCopy
	}
	targetRound, err := s.repo.GetRoundByID(ctx, ev.ID, targetRoundID)
	if err != nil {
		return nil, err
	}
	if targetRound.ScoresLocked {
		return nil, ErrScoresLocked
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, sourceRoundID); err != nil {
		return nil, ErrCrossEventReference
	}
	src, err := s.repo.GetRubricByRound(ctx, sourceRoundID)
	if err != nil {
		return nil, err
	}
	createdBy := userID
	rub, err := s.repo.UpsertRubric(ctx, Rubric{
		FestID:            fest.ID,
		EventID:           ev.ID,
		RoundID:           targetRoundID,
		ScoringMode:       src.ScoringMode,
		TargetMaxScore:    src.TargetMaxScore,
		AllowEmptyDefault: src.AllowEmptyDefault,
		NegativeMarking:   src.NegativeMarking,
		Criteria:          src.Criteria,
		CreatedBy:         &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRubricCopied, pkgAudit.TargetJudgingRubric, rub.ID,
			fmt.Sprintf("Copied rubric from round %s to round %s", sourceRoundID, targetRoundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: targetRoundID, EntityID: rub.ID, Details: map[string]any{"source_round_id": sourceRoundID}},
		)
	}
	return rub, err
}

// --- Move / Advance Teams Between Rounds ---

func validateSubjectsEligible(subjects []EntrySubject, eligible []EligibleEntry) error {
	eligibleByKey := make(map[string]bool, len(eligible))
	for _, e := range eligible {
		eligibleByKey[e.Key()] = true
	}
	for _, subj := range subjects {
		if !eligibleByKey[subj.Key()] {
			return ErrEntryNotConfirmed
		}
	}
	return nil
}

func (s *Service) AdvanceEntriesToRound(ctx context.Context, festSlug, eventSlug, targetRoundID, actorID string, req AdvanceEntriesRequest) (*AdvanceEntriesResult, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, targetRoundID); err != nil {
		return nil, err
	}
	panels, err := s.repo.ListPanels(ctx, targetRoundID)
	if err != nil {
		return nil, err
	}
	if len(panels) == 0 {
		return nil, ErrNoPanelsToDistribute
	}

	var subjects []EntrySubject
	if req.TopN > 0 {
		srcID := strings.TrimSpace(req.SourceRoundID)
		if srcID == "" {
			return nil, ErrInvalidImportData
		}
		if srcID == targetRoundID {
			return nil, ErrSameRoundCopy
		}
		srcRound, err := s.repo.GetRoundByID(ctx, ev.ID, srcID)
		if err != nil {
			return nil, ErrCrossEventReference
		}
		lb, err := s.buildRoundLeaderboard(ctx, srcRound)
		if err != nil {
			return nil, err
		}
		limit := req.TopN
		if limit > len(lb.Entries) {
			limit = len(lb.Entries)
		}
		for i := 0; i < limit; i++ {
			subjects = append(subjects, EntrySubject{
				TeamID: lb.Entries[i].TeamID,
				UserID: lb.Entries[i].UserID,
			})
		}
	} else {
		subjects, err = normalizeSubjectsForEvent(ev, AssignEntriesRequest{
			TeamIDs: req.TeamIDs,
			UserIDs: req.UserIDs,
		})
		if err != nil {
			return nil, err
		}
		if len(subjects) > 0 {
			eligible, err := s.repo.ListEligibleEntries(ctx, ev)
			if err != nil {
				return nil, err
			}
			if err := validateSubjectsEligible(subjects, eligible); err != nil {
				return nil, err
			}
		}
	}

	if len(subjects) == 0 {
		return &AdvanceEntriesResult{TargetRoundID: targetRoundID, MovedCount: 0}, nil
	}

	if req.TargetPanelID != nil && strings.TrimSpace(*req.TargetPanelID) != "" {
		if _, err := s.repo.GetPanelByID(ctx, targetRoundID, *req.TargetPanelID); err != nil {
			return nil, err
		}
		if err := s.repo.UpsertPanelEntries(ctx, fest.ID, ev.ID, targetRoundID, *req.TargetPanelID, subjects, AssignedViaManual, actorID); err != nil {
			return nil, err
		}
		s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingEntriesAdvanced, pkgAudit.TargetJudgingRound, targetRoundID,
			fmt.Sprintf("Advanced %d entries into round %s (panel %s)", len(subjects), targetRoundID, *req.TargetPanelID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: targetRoundID, PanelID: *req.TargetPanelID, Details: map[string]any{"moved_count": len(subjects), "source_round_id": req.SourceRoundID, "top_n": req.TopN}},
		)
		return &AdvanceEntriesResult{TargetRoundID: targetRoundID, MovedCount: len(subjects)}, nil
	}

	existing, err := s.repo.GetRoundPanelAssignments(ctx, targetRoundID)
	if err != nil {
		return nil, err
	}
	newSubjects := make([]EntrySubject, 0, len(subjects))
	for _, subj := range subjects {
		if _, alreadyAssigned := existing[subj.Key()]; alreadyAssigned {
			continue
		}
		newSubjects = append(newSubjects, subj)
	}
	if len(newSubjects) == 0 {
		return &AdvanceEntriesResult{TargetRoundID: targetRoundID, MovedCount: 0}, nil
	}
	existingCounts := make(map[string]int, len(panels))
	for _, pid := range existing {
		existingCounts[pid]++
	}
	plan := ComputeBalancedDistribution(panels, newSubjects, existingCounts, false, nil)
	if err := s.repo.ApplyDistributionPlan(ctx, fest.ID, ev.ID, targetRoundID, false, plan, actorID); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingEntriesAdvanced, pkgAudit.TargetJudgingRound, targetRoundID,
		fmt.Sprintf("Advanced %d entries into round %s", len(newSubjects), targetRoundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: targetRoundID, Details: map[string]any{"moved_count": len(newSubjects), "source_round_id": req.SourceRoundID, "top_n": req.TopN}},
	)
	return &AdvanceEntriesResult{TargetRoundID: targetRoundID, MovedCount: len(newSubjects)}, nil
}

// --- Queue, Lineup, Dynamic ETA & Waiting Rooms ---

func effectiveWaitingRoom(round *Round) string {
	if strings.TrimSpace(round.TrackWaitingRoom) != "" {
		return strings.TrimSpace(round.TrackWaitingRoom)
	}
	return strings.TrimSpace(round.WaitingRoom)
}

func (s *Service) GetRoundLineup(ctx context.Context, festSlug, eventSlug, roundID, userID string) (*RoundLineupResponse, error) {
	_, ev, err := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	return s.buildRoundLineup(ctx, ev, round, true)
}

func (s *Service) GetMyLineup(ctx context.Context, festSlug, eventSlug, roundID, userID string) (*MyLineupEntry, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if !round.LineupPublished {
		return nil, ErrLineupNotPublished
	}

	userTeams, err := s.repo.ListUserTeamIDsInEvent(ctx, ev.ID, userID)
	if err != nil {
		return nil, err
	}
	lineup, err := s.buildRoundLineup(ctx, ev, round, false)
	if err != nil {
		return nil, err
	}

	for _, panel := range lineup.Panels {
		for _, entry := range panel.Entries {
			matched := false
			if entry.UserID != nil && *entry.UserID == userID {
				matched = true
			}
			if !matched && entry.TeamID != nil && userTeams[*entry.TeamID] {
				matched = true
			}
			if matched {
				wr := ""
				if entry.IsOnCall {
					wr = entry.WaitingRoom
				}
				return &MyLineupEntry{
					RoundID:     round.ID,
					RoundName:   round.Name,
					PanelName:   entry.PanelName,
					Venue:       entry.Venue,
					WaitingRoom: wr,
					QueueStatus: entry.QueueStatus,
					IsOnCall:    entry.IsOnCall,
					ETA:         entry.ETA,
					TeamID:      entry.TeamID,
					TeamName:    entry.TeamName,
				}, nil
			}
		}
	}
	return nil, ErrEntryNotFound
}

func (s *Service) buildRoundLineup(ctx context.Context, ev *EventInfo, round *Round, includeContacts bool) (*RoundLineupResponse, error) {
	panels, err := s.repo.ListPanels(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	var teamContacts map[string][]TeamMemberContact
	if includeContacts && ev.ParticipationMode == "team" {
		teamContacts, err = s.repo.ListTeamMembersMap(ctx, ev.ID)
		if err != nil {
			return nil, err
		}
	}

	waitingRoom := effectiveWaitingRoom(round)
	now := time.Now().UTC()
	outPanels := make([]LineupPanel, 0, len(panels))

	for _, p := range panels {
		rawEntries, err := s.repo.ListPanelEntries(ctx, round.ID, p.ID)
		if err != nil {
			return nil, err
		}
		lineupEntries := make([]LineupEntry, 0, len(rawEntries))
		for _, e := range rawEntries {
			le := LineupEntry{
				PanelEntryID:  e.ID,
				PanelID:       p.ID,
				PanelName:     p.Name,
				Venue:         p.Venue,
				WaitingRoom:   waitingRoom,
				TeamID:        e.TeamID,
				TeamName:      e.TeamName,
				UserID:        e.UserID,
				UserName:      e.UserName,
				UserEmail:     e.UserEmail,
				QueuePosition: e.QueuePosition,
				QueueStatus:   e.QueueStatus,
				StartedAt:     e.StartedAt,
				CompletedAt:   e.CompletedAt,
			}
			if includeContacts && e.TeamID != nil {
				le.Members = teamContacts[*e.TeamID]
			}
			lineupEntries = append(lineupEntries, le)
		}

		estFinish, remaining := ComputeDynamicETAs(now, round.StartTime, round.ExpectedMinutesPerTeam, round.OnCallCount, lineupEntries)
		outPanels = append(outPanels, LineupPanel{
			PanelID:             p.ID,
			PanelName:           p.Name,
			Venue:               p.Venue,
			WaitingRoom:         waitingRoom,
			RemainingCount:      remaining,
			EstimatedFinishTime: estFinish,
			Entries:             lineupEntries,
		})
	}

	return &RoundLineupResponse{
		RoundID:                round.ID,
		RoundName:              round.Name,
		ExpectedMinutesPerTeam: round.ExpectedMinutesPerTeam,
		OnCallCount:            round.OnCallCount,
		WaitingRoom:            waitingRoom,
		LineupPublished:        round.LineupPublished,
		Panels:                 outPanels,
	}, nil
}

func (s *Service) ReorderPanelQueue(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string, req ReorderQueueRequest) error {
	fest, ev, err := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return err
	}
	if len(req.EntryIDs) == 0 {
		return ErrInvalidImportData
	}
	if err := s.repo.ReorderPanelQueue(ctx, roundID, panelID, req.EntryIDs); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingQueueReordered, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Reordered %d queue entries in panel %s", len(req.EntryIDs), panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, Details: map[string]any{"entry_ids": req.EntryIDs}},
	)
	s.publishEventUpdate(ctx, ev.ID, "judging.queue_updated", map[string]any{
		"round_id":  roundID,
		"panel_id":  panelID,
		"entry_ids": req.EntryIDs,
	})
	return nil
}

func (s *Service) UpdatePanelEntryQueueStatus(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, userID string, req UpdateQueueStatusRequest) error {
	fest, ev, err := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return err
	}
	st := strings.ToLower(strings.TrimSpace(req.QueueStatus))
	switch st {
	case QueueStatusWaiting, QueueStatusOnCall, QueueStatusInProgress, QueueStatusCompleted, QueueStatusSkipped, QueueStatusDisqualified:
	default:
		return ErrInvalidQueueStatus
	}
	// Disqualifying an entry is restricted to fest.judging.manage (owner / judging manager) or event organiser;
	// queue coordinators (fest.judging.coordinate) cannot disqualify.
	if st == QueueStatusDisqualified {
		if _, _, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID); err != nil {
			return err
		}
	}
	if err := s.repo.UpdatePanelEntryQueueStatus(ctx, roundID, panelID, entryID, st); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingQueueStatusUpdated, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Updated queue status of entry %s to %s", entryID, st),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID, Details: map[string]any{"queue_status": st}},
	)
	if round.LineupPublished {
		s.publishEventUpdate(ctx, ev.ID, "judging.lineup_updated", map[string]any{
			"round_id":       round.ID,
			"panel_id":       panelID,
			"panel_entry_id": entryID,
			"queue_status":   st,
		})
	}
	return nil
}

// --- Judge Scoring ---

func (s *Service) ListPanelScorecards(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) (*PanelScorecardsResponse, error) {
	fest, ev, _, err := s.authorizePanelRead(ctx, festSlug, eventSlug, roundID, panelID, userID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	rubric, _ := s.repo.GetRubricByRound(ctx, roundID)

	// Judges see only their own scorecards; managers see all scorecards on the panel.
	onlyJudge := userID
	if _, _, mErr := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID); mErr == nil {
		onlyJudge = ""
	}
	_ = fest

	cards, err := s.repo.ListPanelScorecards(ctx, panelID, onlyJudge)
	if err != nil {
		return nil, err
	}
	return &PanelScorecardsResponse{
		RoundID:                round.ID,
		PanelID:                panelID,
		ExpectedMinutesPerTeam: round.ExpectedMinutesPerTeam,
		Rubric:                 rubric,
		Scorecards:             cards,
	}, nil
}

func (s *Service) DeleteRubric(ctx context.Context, festSlug, eventSlug, roundID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if err := s.repo.DeleteRubric(ctx, roundID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingRubricUpserted, pkgAudit.TargetJudgingRound, roundID,
		fmt.Sprintf("Cleared/reset rubric for round %s", roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, Details: map[string]any{"cleared": true}},
	)
	return nil
}

func (s *Service) StartScoringEntry(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, judgeUserID string) (*Scorecard, error) {
	fest, ev, _, err := s.authorizePanelRead(ctx, festSlug, eventSlug, roundID, panelID, judgeUserID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.Status != RoundStatusActive {
		return nil, ErrRoundNotActive
	}
	if round.ScoresLocked {
		return nil, ErrScoresLocked
	}
	ok, err := s.repo.IsJudgeOnPanel(ctx, panelID, judgeUserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	panelEntry, err := s.repo.GetPanelEntryByID(ctx, roundID, panelID, entryID)
	if err != nil {
		return nil, err
	}
	if panelEntry.QueueStatus == QueueStatusDisqualified {
		return nil, ErrInvalidQueueStatus
	}
	if panelEntry.ScoresLocked {
		return nil, ErrScoresLocked
	}
	if coi, coiErr := s.repo.IsJudgeParticipantInEntry(ctx, entryID, judgeUserID); coiErr != nil {
		return nil, coiErr
	} else if coi {
		return nil, ErrForbidden
	}
	sc, err := s.repo.StartScorecardTimer(ctx, fest.ID, ev.ID, roundID, panelID, entryID, judgeUserID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, judgeUserID, pkgAudit.ActionJudgingScoreStarted, pkgAudit.TargetJudgingScorecard, sc.ID,
			fmt.Sprintf("Judge started scoring entry %s on panel %s", entryID, panelID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID},
		)
	}
	return sc, err
}

func (s *Service) SubmitScorecard(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, judgeUserID string, req SubmitScorecardRequest) (*Scorecard, error) {
	fest, ev, _, err := s.authorizePanelRead(ctx, festSlug, eventSlug, roundID, panelID, judgeUserID)
	if err != nil {
		return nil, err
	}
	ok, err := s.repo.IsJudgeOnPanel(ctx, panelID, judgeUserID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrForbidden
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.Status != RoundStatusActive {
		return nil, ErrRoundNotActive
	}
	if round.ScoresLocked {
		return nil, ErrScoresLocked
	}
	panelEntry, err := s.repo.GetPanelEntryByID(ctx, roundID, panelID, entryID)
	if err != nil {
		return nil, err
	}
	if panelEntry.QueueStatus == QueueStatusDisqualified {
		return nil, ErrInvalidQueueStatus
	}
	if panelEntry.ScoresLocked {
		return nil, ErrScoresLocked
	}
	if coi, coiErr := s.repo.IsJudgeParticipantInEntry(ctx, entryID, judgeUserID); coiErr != nil {
		return nil, coiErr
	} else if coi {
		return nil, ErrForbidden
	}
	rubric, err := s.repo.GetRubricByRound(ctx, roundID)
	if err != nil {
		return nil, err
	}

	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = ScorecardStatusSubmitted
	}
	if status != ScorecardStatusDraft && status != ScorecardStatusSubmitted {
		return nil, ErrInvalidImportData
	}
	if status == ScorecardStatusSubmitted && round.SubmissionDeadline != nil && time.Now().UTC().After(*round.SubmissionDeadline) {
		return nil, ErrRoundNotActive
	}

	total, computed, err := ComputeScorecardTotal(rubric, req.Scores)
	if err != nil {
		return nil, err
	}

	sc, err := s.repo.UpsertScorecard(
		ctx, fest.ID, ev.ID, roundID, panelID, entryID, judgeUserID,
		status, strings.TrimSpace(req.Notes), total, req.DurationSeconds, computed,
	)
	if err != nil {
		return nil, err
	}

	s.recordAudit(ctx, fest.ID, judgeUserID, pkgAudit.ActionJudgingScoreSubmitted, pkgAudit.TargetJudgingScorecard, sc.ID,
		fmt.Sprintf("Judge saved %s scorecard (total=%.2f) for entry %s", status, total, entryID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID, Details: map[string]any{"status": status, "total_score": total, "duration_seconds": sc.DurationSeconds}},
	)

	// Auto-lock the team/entry once all judges assigned to this panel have submitted.
	if status == ScorecardStatusSubmitted {
		if autoLocked, lockErr := s.repo.CheckAndAutoLockPanelEntry(ctx, panelID, entryID); lockErr == nil && autoLocked {
			s.recordAudit(ctx, fest.ID, judgeUserID, pkgAudit.ActionJudgingScoresLocked, pkgAudit.TargetJudgingLock, entryID,
				fmt.Sprintf("Auto-locked entry %s after all panel judges submitted scores", entryID),
				pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID, Scope: "entry", Details: map[string]any{"reason": LockReasonAllJudgesSubmitted}},
			)
		}
	}

	if status == ScorecardStatusSubmitted && round.LeaderboardLive && round.LeaderboardVisibility == LeaderboardVisibilityPublic {
		s.publishEventUpdate(ctx, ev.ID, "judging.leaderboard_updated", map[string]any{
			"round_id":       round.ID,
			"track_id":       round.TrackID,
			"panel_id":       panelID,
			"panel_entry_id": entryID,
		})
	}
	return sc, nil
}

// --- Analytics & Leaderboards ---

func (s *Service) GetRoundAnalytics(ctx context.Context, festSlug, eventSlug, roundID, userID string) (*RoundAnalyticsResponse, error) {
	_, ev, err := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	cards, crits, err := s.repo.ListSubmittedScorecardsForRound(ctx, round.ID)
	if err != nil {
		return nil, err
	}

	lb, judges, overallAvg, overallDur := aggregateRoundMetrics(round, cards, crits)
	return &RoundAnalyticsResponse{
		RoundID:            round.ID,
		RoundName:          round.Name,
		TotalEntries:       round.AssignedEntryCount,
		ScoredEntries:      len(lb.Entries),
		TotalScorecards:    len(cards),
		OverallAvgScore:    overallAvg,
		OverallAvgDuration: overallDur,
		Entries:            lb.Entries,
		Judges:             judges,
	}, nil
}

func (s *Service) GetRoundLeaderboard(ctx context.Context, festSlug, eventSlug, roundID, userID string) (*LeaderboardResponse, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}

	if round.LeaderboardVisibility != LeaderboardVisibilityPublic {
		// Organisers-only: strictly volunteers and above (judges & participants blocked).
		if _, _, cErr := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID); cErr != nil {
			return nil, ErrForbidden
		}
	}
	return s.buildRoundLeaderboard(ctx, round)
}

func (s *Service) GetTrackLeaderboard(ctx context.Context, festSlug, eventSlug, trackID, userID string) (*LeaderboardResponse, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, err
	}
	tr, err := s.repo.GetTrackByID(ctx, ev.ID, trackID)
	if err != nil {
		return nil, err
	}
	rounds, err := s.repo.ListRounds(ctx, ev.ID, &tr.ID)
	if err != nil {
		return nil, err
	}

	isCoordinator := false
	if _, _, cErr := s.authorizeEventCoordinator(ctx, festSlug, eventSlug, userID); cErr == nil {
		isCoordinator = true
	}

	// Determine visibility & preferences from the track's latest round (defaulting to organisers_only).
	visibility := LeaderboardVisibilityOrganisers
	isLive := false
	metric := RankingMetricAvg
	tieMode := TieBreakerCompetition
	if len(rounds) > 0 {
		last := rounds[len(rounds)-1]
		visibility = last.LeaderboardVisibility
		isLive = last.LeaderboardLive
		metric = last.RankingMetric
		tieMode = last.TieBreakerMode
	}
	if visibility != LeaderboardVisibilityPublic && !isCoordinator {
		return nil, ErrForbidden
	}

	type acc struct {
		entry      LeaderboardEntry
		sumScore   float64
		judgeCount int
	}
	bySubject := make(map[string]*acc)
	for _, rd := range rounds {
		if rd.LeaderboardVisibility != LeaderboardVisibilityPublic && !isCoordinator {
			continue
		}
		cards, _, err := s.repo.ListSubmittedScorecardsForRound(ctx, rd.ID)
		if err != nil {
			return nil, err
		}
		for _, c := range cards {
			key := EntrySubject{TeamID: c.TeamID, UserID: c.UserID}.Key()
			if key == "" {
				continue
			}
			a, ok := bySubject[key]
			if !ok {
				tid := tr.ID
				a = &acc{
					entry: LeaderboardEntry{
						TeamID:    c.TeamID,
						TeamName:  c.TeamName,
						UserID:    c.UserID,
						UserName:  c.UserName,
						TrackID:   &tid,
						TrackName: tr.Name,
					},
				}
				bySubject[key] = a
			}
			a.sumScore += c.TotalScore
			a.judgeCount++
		}
	}

	raw := make([]LeaderboardEntry, 0, len(bySubject))
	for _, a := range bySubject {
		e := a.entry
		e.AggregatedScore = a.sumScore
		e.JudgeCount = a.judgeCount
		if a.judgeCount > 0 {
			e.AvgScore = a.sumScore / float64(a.judgeCount)
		}
		raw = append(raw, e)
	}
	ranked := ComputeLeaderboard(raw, metric, tieMode)
	return &LeaderboardResponse{
		Scope:          "track",
		TrackID:        tr.ID,
		TrackName:      tr.Name,
		Visibility:     visibility,
		IsLive:         isLive,
		RankingMetric:  metric,
		TieBreakerMode: tieMode,
		UpdatedAt:      time.Now().UTC(),
		Entries:        ranked,
	}, nil
}

func (s *Service) RotatePublicLeaderboardToken(ctx context.Context, festSlug, eventSlug, roundID, userID string) (string, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return "", err
	}
	tok, err := s.repo.RotatePublicLeaderboardToken(ctx, ev.ID, roundID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPublicTokenRotated, pkgAudit.TargetJudgingRound, roundID,
			fmt.Sprintf("Rotated public leaderboard projector token for round %s", roundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID},
		)
	}
	return tok, err
}

// maybeNotifyRoundReleases checks for release transitions on a round and dispatches notifications:
// 1. lineup_published: false -> true (notifies assigned participants + judges)
// 2. leaderboard_visibility: !public -> public (notifies event/track confirmed participants)
// 3. submission/hybrid round with form_id becoming active or gaining a form while active
func (s *Service) maybeNotifyRoundReleases(ctx context.Context, fest *fests.Fest, ev *EventInfo, before, after *Round) {
	if after == nil {
		return
	}

	// 1. Panels / Lineup Released
	wasLineup := before != nil && before.LineupPublished
	if !wasLineup && after.LineupPublished && s.panelsReleasedNotifier != nil {
		lineup, err := s.buildRoundLineup(ctx, ev, after, true)
		if err == nil {
			var recipients []PanelsReleasedRecipient
			seen := make(map[string]bool)
			for _, p := range lineup.Panels {
				for _, e := range p.Entries {
					if e.UserID != nil && *e.UserID != "" && !seen["p:"+*e.UserID] {
						seen["p:"+*e.UserID] = true
						recipients = append(recipients, PanelsReleasedRecipient{
							UserID: *e.UserID, Role: "participant", PanelName: p.PanelName, Venue: p.Venue, ETA: e.ETA,
						})
					}
					for _, m := range e.Members {
						if m.UserID != "" && !seen["p:"+m.UserID] {
							seen["p:"+m.UserID] = true
							recipients = append(recipients, PanelsReleasedRecipient{
								UserID: m.UserID, Role: "participant", PanelName: p.PanelName, Venue: p.Venue, ETA: e.ETA,
							})
						}
					}
				}
			}
			if panels, pErr := s.repo.ListPanels(ctx, after.ID); pErr == nil {
				for _, p := range panels {
					for _, j := range p.Judges {
						if j.UserID != "" && !seen["j:"+j.UserID] {
							seen["j:"+j.UserID] = true
							recipients = append(recipients, PanelsReleasedRecipient{
								UserID: j.UserID, Role: "judge", PanelName: p.Name, Venue: p.Venue,
							})
						}
					}
				}
			}
			if len(recipients) > 0 {
				s.panelsReleasedNotifier(ctx, fest, ev, after, recipients)
			}
		}
	}

	// Helper to collect confirmed participant user IDs scoped to the round's track (or whole event).
	resolveParticipants := func() []string {
		eligible, err := s.repo.ListEligibleEntries(ctx, ev)
		if err != nil {
			return nil
		}
		var trackMap map[string]string
		if after.TrackID != nil && *after.TrackID != "" {
			trackMap, _ = s.repo.GetEventTrackEntryMap(ctx, ev.ID)
		}
		var teamMembers map[string][]TeamMemberContact
		if ev.ParticipationMode == "team" {
			teamMembers, _ = s.repo.ListTeamMembersMap(ctx, ev.ID)
		}
		seen := make(map[string]bool)
		var out []string
		for _, e := range eligible {
			if after.TrackID != nil && *after.TrackID != "" && trackMap[e.Key()] != *after.TrackID {
				continue
			}
			if e.UserID != nil && *e.UserID != "" && !seen[*e.UserID] {
				seen[*e.UserID] = true
				out = append(out, *e.UserID)
			}
			if e.TeamID != nil {
				for _, m := range teamMembers[*e.TeamID] {
					if m.UserID != "" && !seen[m.UserID] {
						seen[m.UserID] = true
						out = append(out, m.UserID)
					}
				}
			}
		}
		return out
	}

	// 2. Leaderboard Released (became public)
	wasPublicLB := before != nil && before.LeaderboardVisibility == LeaderboardVisibilityPublic
	if !wasPublicLB && after.LeaderboardVisibility == LeaderboardVisibilityPublic && s.leaderboardRelNotifier != nil {
		if uids := resolveParticipants(); len(uids) > 0 {
			s.leaderboardRelNotifier(ctx, fest, ev, after, uids)
		}
	}

	// 3. Submission Form Released (submission/hybrid round with form_id becomes active or gains form while active)
	hasFormNow := after.Status == RoundStatusActive && after.FormID != nil && *after.FormID != "" &&
		(after.RoundType == RoundTypeSubmission || after.RoundType == RoundTypeHybrid)
	hadFormBefore := before != nil && before.Status == RoundStatusActive && before.FormID != nil && *before.FormID != "" &&
		(before.RoundType == RoundTypeSubmission || before.RoundType == RoundTypeHybrid)
	if hasFormNow && !hadFormBefore && s.submissionFormNotifier != nil {
		if uids := resolveParticipants(); len(uids) > 0 {
			s.submissionFormNotifier(ctx, fest, ev, after, uids)
		}
	}
}

func (s *Service) GetPublicLeaderboardByToken(ctx context.Context, token string) (*LeaderboardResponse, error) {
	round, err := s.repo.GetRoundByPublicToken(ctx, strings.TrimSpace(token))
	if err != nil {
		return nil, err
	}
	if round.Status == RoundStatusDraft || round.LeaderboardVisibility != LeaderboardVisibilityPublic {
		return nil, ErrLeaderboardNotPublic
	}
	return s.buildRoundLeaderboard(ctx, round)
}

func (s *Service) buildRoundLeaderboard(ctx context.Context, round *Round) (*LeaderboardResponse, error) {
	cards, crits, err := s.repo.ListSubmittedScorecardsForRound(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	lb, _, _, _ := aggregateRoundMetrics(round, cards, crits)
	return lb, nil
}

func aggregateRoundMetrics(
	round *Round,
	cards []rawSubmittedScorecard,
	crits []rawCriterionRow,
) (*LeaderboardResponse, []JudgeAnalyticsRow, float64, float64) {
	critsByScorecard := make(map[string][]rawCriterionRow)
	for _, cr := range crits {
		critsByScorecard[cr.ScorecardID] = append(critsByScorecard[cr.ScorecardID], cr)
	}

	type entryAcc struct {
		entry      LeaderboardEntry
		sumScore   float64
		judgeCount int
		critSums   map[string]float64
		critCounts map[string]int
	}
	type judgeAcc struct {
		row           JudgeAnalyticsRow
		sumScore      float64
		totalDuration int
		critNames     map[string]string
		critSums      map[string]float64
		critCounts    map[string]int
	}

	byEntry := make(map[string]*entryAcc)
	byJudge := make(map[string]*judgeAcc)
	var totalScoreSum float64
	var totalDurSum int

	for _, c := range cards {
		totalScoreSum += c.TotalScore
		totalDurSum += c.DurationSeconds

		ea, ok := byEntry[c.PanelEntryID]
		if !ok {
			ea = &entryAcc{
				entry: LeaderboardEntry{
					TeamID:    c.TeamID,
					TeamName:  c.TeamName,
					UserID:    c.UserID,
					UserName:  c.UserName,
					PanelID:   c.PanelID,
					PanelName: c.PanelName,
					TrackID:   c.TrackID,
					TrackName: c.TrackName,
				},
				critSums:   make(map[string]float64),
				critCounts: make(map[string]int),
			}
			byEntry[c.PanelEntryID] = ea
		}
		ea.sumScore += c.TotalScore
		ea.judgeCount++

		ja, ok := byJudge[c.JudgeUserID]
		if !ok {
			ja = &judgeAcc{
				row: JudgeAnalyticsRow{
					JudgeUserID: c.JudgeUserID,
					JudgeName:   c.JudgeName,
					JudgeEmail:  c.JudgeEmail,
				},
				critNames:  make(map[string]string),
				critSums:   make(map[string]float64),
				critCounts: make(map[string]int),
			}
			byJudge[c.JudgeUserID] = ja
		}
		ja.row.TeamsScored++
		ja.sumScore += c.TotalScore
		ja.totalDuration += c.DurationSeconds

		for _, cr := range critsByScorecard[c.ScorecardID] {
			ea.critSums[cr.CriterionName] += cr.EffectiveValue
			ea.critCounts[cr.CriterionName]++

			ja.critNames[cr.CriterionID] = cr.CriterionName
			ja.critSums[cr.CriterionID] += cr.EffectiveValue
			ja.critCounts[cr.CriterionID]++
		}
	}

	rawEntries := make([]LeaderboardEntry, 0, len(byEntry))
	for _, ea := range byEntry {
		e := ea.entry
		e.AggregatedScore = ea.sumScore
		e.JudgeCount = ea.judgeCount
		if ea.judgeCount > 0 {
			e.AvgScore = ea.sumScore / float64(ea.judgeCount)
		}
		if len(ea.critSums) > 0 {
			e.CriterionAvgs = make(map[string]float64, len(ea.critSums))
			for cname, sum := range ea.critSums {
				e.CriterionAvgs[cname] = round4(sum / float64(ea.critCounts[cname]))
			}
		}
		rawEntries = append(rawEntries, e)
	}
	ranked := ComputeLeaderboard(rawEntries, round.RankingMetric, round.TieBreakerMode)

	judges := make([]JudgeAnalyticsRow, 0, len(byJudge))
	for _, ja := range byJudge {
		r := ja.row
		if r.TeamsScored > 0 {
			r.AvgScoringSeconds = round2(float64(ja.totalDuration) / float64(r.TeamsScored))
			r.OverallAvgScore = round4(ja.sumScore / float64(r.TeamsScored))
		}
		r.ByCriterion = make([]JudgeCriterionAvg, 0, len(ja.critSums))
		for cid, sum := range ja.critSums {
			cnt := ja.critCounts[cid]
			r.ByCriterion = append(r.ByCriterion, JudgeCriterionAvg{
				CriterionID:   cid,
				CriterionName: ja.critNames[cid],
				AvgScore:      round4(sum / float64(cnt)),
				SampleCount:   cnt,
			})
		}
		sort.Slice(r.ByCriterion, func(i, j int) bool {
			return r.ByCriterion[i].CriterionName < r.ByCriterion[j].CriterionName
		})
		judges = append(judges, r)
	}
	sort.Slice(judges, func(i, j int) bool {
		return judges[i].JudgeName < judges[j].JudgeName
	})

	var overallAvg, overallDur float64
	if len(cards) > 0 {
		overallAvg = round4(totalScoreSum / float64(len(cards)))
		overallDur = round2(float64(totalDurSum) / float64(len(cards)))
	}

	lb := &LeaderboardResponse{
		Scope:          "round",
		RoundID:        round.ID,
		RoundName:      round.Name,
		TrackID:        derefStr(round.TrackID),
		TrackName:      round.TrackName,
		Visibility:     round.LeaderboardVisibility,
		IsLive:         round.LeaderboardLive,
		RankingMetric:  round.RankingMetric,
		TieBreakerMode: round.TieBreakerMode,
		UpdatedAt:      time.Now().UTC(),
		Entries:        ranked,
	}
	return lb, judges, overallAvg, overallDur
}

func (s *Service) publishEventUpdate(ctx context.Context, eventID, eventName string, payload map[string]any) {
	if s.publisher == nil || eventID == "" {
		return
	}
	payload["event"] = eventName
	env, err := realtime.NewEnvelope(realtime.MsgEvent, realtime.EventTopic(eventID), payload)
	if err == nil {
		if pubErr := s.publisher.Publish(ctx, realtime.EventTopic(eventID), env); pubErr != nil {
			slog.Default().Warn("judging live WS publish failed",
				slog.String("event_id", eventID),
				slog.String("event_name", eventName),
				slog.Any("error", pubErr),
			)
		}
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
