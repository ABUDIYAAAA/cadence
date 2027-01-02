package judging

import (
	"context"
	"fmt"
	"strings"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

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
		if existing.ScoresLocked && st == RoundStatusDraft {
			return nil, ErrScoresLocked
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
		ok, err := s.repo.FormBelongsToEvent(ctx, festID, eventID, *f)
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

