package events

import (
	"context"
	"errors"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
)

func (s *Service) CreateTeam(ctx context.Context, festSlug, eventSlug, userID, userEmail string, req CreateTeamRequest) (*Team, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished {
		return nil, ErrEventNotPublished
	}
	if ev.ParticipationMode != ParticipationTeam || !ev.CanFormTeams {
		return nil, ErrTeamsDisabled
	}

	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidTeamName
	}

	// Retry join code generation on rare collision.
	for i := 0; i < 5; i++ {
		code, err := generateJoinCode(8)
		if err != nil {
			return nil, err
		}
		team, err := s.repo.CreateTeam(ctx, fest, ev, name, userID, code)
		if err == nil {
			return team, nil
		}
		if errors.Is(err, ErrInvalidJoinCode) {
			continue
		}
		return nil, err
	}
	return nil, errors.New("failed to generate unique join code")
}

func (s *Service) JoinTeam(ctx context.Context, festSlug, eventSlug, userID, userEmail, joinCode string) (*Team, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	if ev.Status != StatusPublished {
		return nil, ErrEventNotPublished
	}
	if ev.ParticipationMode != ParticipationTeam || !ev.CanFormTeams {
		return nil, ErrTeamsDisabled
	}
	code := strings.ToUpper(strings.TrimSpace(joinCode))
	if len(code) < 4 || len(code) > 12 {
		return nil, ErrInvalidJoinCode
	}
	return s.repo.JoinTeamByCode(ctx, fest, ev, code, userID)
}

func (s *Service) ListTeams(ctx context.Context, festSlug, eventSlug, userID, userEmail string, mineOnly bool, limit, offset int) ([]Team, int, int, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	canReadAll := access != nil && access.HasPermission(fests.PermFestTeamsRead)
	if !canReadAll {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID); err == nil && isEvOrg {
			canReadAll = true
		}
	}
	if mineOnly || !canReadAll {
		items, err := s.repo.ListTeams(ctx, ev.ID, userID, limit, offset)
		return items, limit, offset, err
	}
	items, err := s.repo.ListTeams(ctx, ev.ID, "", limit, offset)
	return items, limit, offset, err
}

func (s *Service) GetTeam(ctx context.Context, festSlug, eventSlug, teamID, userID, userEmail string) (*Team, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	team, err := s.repo.GetTeamByID(ctx, ev.ID, teamID)
	if err != nil {
		return nil, err
	}
	if access != nil && access.HasPermission(fests.PermFestTeamsRead) {
		return team, nil
	}
	if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID); err == nil && isEvOrg {
		return team, nil
	}
	for _, m := range team.Members {
		if m.UserID == userID {
			return team, nil
		}
	}
	return nil, ErrForbidden
}

func (s *Service) LeaveTeam(ctx context.Context, festSlug, eventSlug, teamID, userID, userEmail string) (bool, error) {
	fest, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return false, err
	}
	disbanded, err := s.repo.LeaveTeam(ctx, fest, ev, teamID, userID)
	if err != nil {
		return false, err
	}
	if s.onAccessChanged != nil && userID != "" {
		s.onAccessChanged(ctx, ev.ID, userID)
	}
	return disbanded, nil
}

func (s *Service) KickTeamMember(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail, targetUserID string) error {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	if !isOrganiser {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, callerID); err == nil && isEvOrg {
			isOrganiser = true
		}
	}
	if err := s.repo.KickTeamMember(ctx, fest, ev, teamID, callerID, isOrganiser, targetUserID); err != nil {
		return err
	}
	if s.onAccessChanged != nil && targetUserID != "" {
		s.onAccessChanged(ctx, ev.ID, targetUserID)
	}
	return nil
}

func (s *Service) TransferTeamLeadership(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail, newLeaderID string) (*Team, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return nil, err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	if !isOrganiser {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, callerID); err == nil && isEvOrg {
			isOrganiser = true
		}
	}
	return s.repo.TransferTeamLeadership(ctx, fest, ev, teamID, callerID, isOrganiser, newLeaderID)
}

func (s *Service) DisbandTeam(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail string) error {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	if !isOrganiser {
		if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, callerID); err == nil && isEvOrg {
			isOrganiser = true
		}
	}
	affectedUserIDs, err := s.repo.DisbandTeam(ctx, fest, ev, teamID, callerID, isOrganiser)
	if err != nil {
		return err
	}
	if s.onAccessChanged != nil {
		for _, uid := range affectedUserIDs {
			s.onAccessChanged(ctx, ev.ID, uid)
		}
	}
	return nil
}
