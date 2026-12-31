package departments

import (
	"context"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
)

type Service struct {
	repo     *Repository
	festsSvc *fests.Service
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{repo: repo, festsSvc: festsSvc}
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
	createdBy := userID
	return s.repo.Create(ctx, Department{
		FestID:      fest.ID,
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(req.Description),
		Color:       strings.TrimSpace(req.Color),
		CreatedBy:   &createdBy,
	})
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
		existing.Color = strings.TrimSpace(*req.Color)
	}
	return s.repo.Update(ctx, *existing)
}

func (s *Service) Delete(ctx context.Context, festSlug, deptID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	return s.repo.Delete(ctx, fest.ID, deptID)
}

func (s *Service) UpsertMember(ctx context.Context, festSlug, deptID, actorID string, req UpsertMemberRequest) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	return s.repo.UpsertMember(ctx, fest.ID, deptID, req.MemberID, req.IsHead, actorID)
}

func (s *Service) UpdateMemberHead(ctx context.Context, festSlug, deptID, memberID, actorID string, isHead bool) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	return s.repo.UpdateMemberHead(ctx, deptID, memberID, isHead)
}

func (s *Service) RemoveMember(ctx context.Context, festSlug, deptID, memberID, actorID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestDepartmentsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetByID(ctx, fest.ID, deptID); err != nil {
		return err
	}
	return s.repo.RemoveMember(ctx, deptID, memberID)
}

func (s *Service) Analytics(ctx context.Context, festSlug, userID string) ([]DepartmentAnalytics, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestDepartmentsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.GetAnalytics(ctx, fest.ID)
}
