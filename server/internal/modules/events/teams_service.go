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

func (s *Service) ListTeams(ctx context.Context, festSlug, eventSlug, userID, userEmail, statusFilter string, mineOnly bool) ([]Team, error) {
	_, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	canReadAll := access != nil && access.HasPermission(fests.PermFestTeamsRead)
	if mineOnly || !canReadAll {
		return s.repo.ListTeams(ctx, ev.ID, "", userID)
	}
	return s.repo.ListTeams(ctx, ev.ID, strings.ToLower(strings.TrimSpace(statusFilter)), "")
}

func (s *Service) GetTeam(ctx context.Context, festSlug, eventSlug, teamID, userID, userEmail string) (*Team, error) {
	_, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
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
	return s.repo.LeaveTeam(ctx, fest, ev, teamID, userID)
}

func (s *Service) KickTeamMember(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail, targetUserID string) error {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	return s.repo.KickTeamMember(ctx, fest, ev, teamID, callerID, isOrganiser, targetUserID)
}

func (s *Service) TransferTeamLeadership(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail, newLeaderID string) (*Team, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return nil, err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	return s.repo.TransferTeamLeadership(ctx, fest, ev, teamID, callerID, isOrganiser, newLeaderID)
}

func (s *Service) DisbandTeam(ctx context.Context, festSlug, eventSlug, teamID, callerID, callerEmail string) error {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, callerID, callerEmail)
	if err != nil {
		return err
	}
	isOrganiser := access != nil && access.HasPermission(fests.PermFestTeamsManage)
	return s.repo.DisbandTeam(ctx, fest, ev, teamID, callerID, isOrganiser)
}

func (s *Service) ReviewTeam(ctx context.Context, festSlug, eventSlug, teamID, reviewerID string, req ReviewTeamRequest) (*Team, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, reviewerID, fests.PermFestTeamsManage)
	if err != nil {
		return nil, mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), false)
	if err != nil {
		return nil, err
	}
	st := strings.ToLower(strings.TrimSpace(req.Status))
	if st != TeamStatusApproved && st != TeamStatusRejected && st != TeamStatusPending {
		return nil, ErrInvalidReviewStatus
	}
	return s.repo.ReviewTeam(ctx, fest, ev, teamID, reviewerID, st, req.RejectionReason)
}
