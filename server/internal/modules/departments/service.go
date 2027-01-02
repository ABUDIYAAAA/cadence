package departments

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

var hexColorRE = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

func validateDepartmentColor(raw string) (string, error) {
	c := strings.TrimSpace(raw)
	if c == "" {
		return "", nil
	}
	if !hexColorRE.MatchString(c) {
		return "", fmt.Errorf("color must be a valid hex code (e.g. #RRGGBB)")
	}
	return c, nil
}

// MemberVerifier verifies that a memberID belongs to festID via the fests owner seam.
type MemberVerifier func(ctx context.Context, festID, memberID string) (bool, error)

type Service struct {
	repo           *Repository
	festsSvc       *fests.Service
	auditor        pkgAudit.Recorder
	memberVerifier MemberVerifier
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{repo: repo, festsSvc: festsSvc}
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	if s.repo != nil {
		s.repo.WithAuditor(rec)
	}
	return s
}

func (s *Service) WithMemberVerifier(fn MemberVerifier) *Service {
	s.memberVerifier = fn
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetID, desc string, details map[string]any) {
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, pkgAudit.TargetDepartment, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "departments",
		EntityID: targetID,
		Details:  details,
	})
}

func validateDepartmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if len(name) < 2 || len(name) > 80 {
		return "", ErrInvalidName
	}
	return name, nil
}

func (s *Service) List(ctx context.Context, festSlug, userID string) ([]Department, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.List(ctx, fest.ID)
}

func (s *Service) Get(ctx context.Context, festSlug, deptID, userID string) (*Department, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.GetByID(ctx, fest.ID, deptID)
}

func (s *Service) Create(ctx context.Context, festSlug, userID string, req CreateDepartmentRequest) (*Department, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsManage)
	if err != nil {
		return nil, err
	}
	name, err := validateDepartmentName(req.Name)
	if err != nil {
		return nil, err
	}
	slug := fests.NormalizeSlug(req.Slug)
	if slug == "" {
		slug = fests.Slugify(name)
	}
	if err := fests.ValidateSlug(slug); err != nil {
		return nil, err
	}
	color, err := validateDepartmentColor(req.Color)
	if err != nil {
		return nil, err
	}
	createdBy := userID
	dept, err := s.repo.Create(ctx, Department{
		FestID:      fest.ID,
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(req.Description),
		Color:       color,
		CreatedBy:   &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionDepartmentCreated, dept.ID,
			fmt.Sprintf("Created department %q", dept.Name),
			map[string]any{"name": dept.Name, "slug": dept.Slug},
		)
	}
	return dept, err
}

func (s *Service) Update(ctx context.Context, festSlug, deptID, userID string, req UpdateDepartmentRequest) (*Department, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsManage)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetByID(ctx, fest.ID, deptID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		name, err := validateDepartmentName(*req.Name)
		if err != nil {
			return nil, err
		}
		existing.Name = name
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.Color != nil {
		color, err := validateDepartmentColor(*req.Color)
		if err != nil {
			return nil, err
		}
		existing.Color = color
	}
	updated, err := s.repo.Update(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionDepartmentUpdated, updated.ID,
			fmt.Sprintf("Updated department %q", updated.Name),
			map[string]any{"name": updated.Name},
		)
	}
	return updated, err
}

func (s *Service) Delete(ctx context.Context, festSlug, deptID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, fest.ID, deptID); err != nil {
		return err
	}
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionDepartmentDeleted, deptID,
			fmt.Sprintf("Deleted department %s", deptID), nil,
		)
	}
	return nil
}

func (s *Service) UpsertMember(ctx context.Context, festSlug, deptID, actorID string, req UpsertMemberRequest) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	if s.memberVerifier != nil {
		ok, vErr := s.memberVerifier(ctx, fest.ID, req.MemberID)
		if vErr != nil {
			return vErr
		}
		if !ok {
			return ErrInvalidMember
		}
	}
	if req.IsHead {
		ok, hErr := s.repo.IsEligibleHead(ctx, fest.ID, req.MemberID)
		if hErr != nil {
			return hErr
		}
		if !ok {
			return ErrInvalidMember
		}
	}
	if err := s.repo.UpsertMember(ctx, fest.ID, deptID, req.MemberID, req.IsHead, actorID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionDepartmentMemberUpsert, deptID,
		fmt.Sprintf("Added/updated member %s in department %s (is_head=%v)", req.MemberID, deptID, req.IsHead),
		map[string]any{"member_id": req.MemberID, "is_head": req.IsHead},
	)
	return nil
}

func (s *Service) UpdateMemberHead(ctx context.Context, festSlug, deptID, memberID, actorID string, isHead bool) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	if isHead {
		ok, hErr := s.repo.IsEligibleHead(ctx, fest.ID, memberID)
		if hErr != nil {
			return hErr
		}
		if !ok {
			return ErrInvalidMember
		}
	}
	if err := s.repo.UpdateMemberHead(ctx, deptID, memberID, isHead); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionDepartmentHeadUpdated, deptID,
		fmt.Sprintf("Set member %s department head=%v in department %s", memberID, isHead, deptID),
		map[string]any{"member_id": memberID, "is_head": isHead},
	)
	return nil
}

func (s *Service) RemoveMember(ctx context.Context, festSlug, deptID, memberID, actorID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	if err := s.repo.RemoveMember(ctx, deptID, memberID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionDepartmentMemberRemoved, deptID,
		fmt.Sprintf("Removed member %s from department %s", memberID, deptID),
		map[string]any{"member_id": memberID},
	)
	return nil
}

func (s *Service) Analytics(ctx context.Context, festSlug, userID string) ([]DepartmentAnalytics, error) {
	fest, access, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsRead)
	if err != nil {
		return nil, err
	}
	if !access.HasPermission(fests.PermFestTasksRead) {
		return nil, fests.ErrForbidden
	}
	return s.repo.GetAnalytics(ctx, fest.ID)
}
