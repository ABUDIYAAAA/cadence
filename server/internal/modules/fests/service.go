package fests

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/storage"
	"github.com/google/uuid"
)

const MaxBulkAddMembers = 500

var (
	ErrForbidden          = errors.New("insufficient permissions for this fest")
	ErrInvalidFestName    = errors.New("fest name must be between 2 and 200 characters")
	ErrInvalidDates       = errors.New("end_date must be on or after start_date")
	ErrInvalidEmail       = errors.New("valid email address is required")
	ErrInvalidName        = errors.New("display name is required")
	ErrMediaNotConfigured = errors.New("media storage is not configured")
	ErrInvalidImageType   = errors.New("logo must be a JPEG, PNG, or WebP image")
	ErrImageTooLarge      = errors.New("logo exceeds maximum size of 10 MB")
	ErrBatchTooLarge       = errors.New("bulk add supports at most 500 members per request")
	ErrEmptyRoles          = errors.New("at least one role_id is required")
	ErrInvalidRoleName     = errors.New("role name must be between 2 and 80 characters")
	ErrInvalidSponsorName  = errors.New("sponsor name must be between 2 and 160 characters")
	ErrInvalidSponsorTitle = errors.New("sponsor title must be between 2 and 120 characters")
)

// ApprovalNotifier is invoked when an item (such as a fest announcement) enters pending_approval.
type ApprovalNotifier func(ctx context.Context, fest *Fest, kind, entityID, title, requestedBy string)

type Service struct {
	repo                 *Repository
	store                storage.ObjectStore
	announcementNotifier AnnouncementNotifier
	approvalNotifier     ApprovalNotifier
	onMemberRemoved       func(ctx context.Context, festID, userID string)
	onMemberAccessChanged func(ctx context.Context, festID, userID string)
}

// WithMemberRemovedHook registers a callback invoked after a bound user is removed from a fest
// (used to revoke live WebSocket subscriptions and invalidate cached chat permissions).
func (s *Service) WithMemberRemovedHook(fn func(ctx context.Context, festID, userID string)) *Service {
	s.onMemberRemoved = fn
	return s
}

// WithMemberAccessChangedHook registers a callback invoked after a bound member's fest role changes
// (used to invalidate cached chat permissions).
func (s *Service) WithMemberAccessChangedHook(fn func(ctx context.Context, festID, userID string)) *Service {
	s.onMemberAccessChanged = fn
	return s
}

func NewService(repo *Repository, store storage.ObjectStore) *Service {
	return &Service{
		repo:  repo,
		store: store,
	}
}

// WithAnnouncementNotifier wires a callback invoked when a fest-level announcement is published
// so matching fest members receive notifications without fests importing notifications.
func (s *Service) WithAnnouncementNotifier(fn AnnouncementNotifier) *Service {
	s.announcementNotifier = fn
	return s
}

// WithApprovalNotifier wires a callback invoked when a fest item enters the approval queue.
func (s *Service) WithApprovalNotifier(fn ApprovalNotifier) *Service {
	s.approvalNotifier = fn
	return s
}

// ListOwnerAndOrganiserUserIDs returns the user IDs of the fest owner and all fest-level organisers.
func (s *Service) ListOwnerAndOrganiserUserIDs(ctx context.Context, festID string) ([]string, error) {
	return s.repo.ListOwnerAndOrganiserUserIDs(ctx, festID)
}

// CheckSlug validates format and checks availability, returning a UUID-chunked suggestion if taken.
func (s *Service) CheckSlug(ctx context.Context, rawSlug string) (*CheckSlugResponse, error) {
	slug := NormalizeSlug(rawSlug)
	if err := ValidateSlug(slug); err != nil {
		reason := err.Error()
		return &CheckSlugResponse{
			Slug:      slug,
			Valid:     false,
			Available: false,
			Reason:    &reason,
		}, nil
	}

	exists, err := s.repo.SlugExists(ctx, slug)
	if err != nil {
		return nil, err
	}
	resp := &CheckSlugResponse{
		Slug:      slug,
		Valid:     true,
		Available: !exists,
	}
	if exists {
		reason := ErrSlugTaken.Error()
		resp.Reason = &reason
		if sug, err := s.findAvailableSlug(ctx, slug, uuid.NewString()); err == nil {
			resp.Suggestion = &sug
		}
	}
	return resp, nil
}

// CreateFest validates inputs, resolves/auto-generates a unique slug, and creates the draft fest.
func (s *Service) CreateFest(ctx context.Context, ownerID, ownerEmail string, req CreateFestRequest) (*Fest, error) {
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 200 {
		return nil, ErrInvalidFestName
	}
	if req.StartDate != nil && req.EndDate != nil && req.EndDate.Before(*req.StartDate) {
		return nil, ErrInvalidDates
	}

	festID := uuid.NewString()
	if req.Slug != nil && strings.TrimSpace(*req.Slug) != "" {
		slug := NormalizeSlug(*req.Slug)
		if err := ValidateSlug(slug); err != nil {
			return nil, err
		}
		return s.repo.CreateFest(ctx, festID, slug, name, ownerID, ownerEmail, req.StartDate, req.EndDate)
	}

	// Auto-generated slug: insert optimistically and step through progressive UUID chunks on collision
	// so concurrent requests with the same fest name never spuriously fail with 409 Conflict.
	base := Slugify(name)
	candidates := []string{
		base,
		AppendUUIDChunk(base, festID, 4),
		AppendUUIDChunk(base, festID, 8),
		AppendUUIDChunk(base, festID, 12),
		AppendUUIDChunk(base, festID, 16),
		AppendUUIDChunk(base, uuid.NewString(), 12),
	}
	var lastErr error
	for _, candidate := range candidates {
		fest, err := s.repo.CreateFest(ctx, festID, candidate, name, ownerID, ownerEmail, req.StartDate, req.EndDate)
		if err == nil {
			return fest, nil
		}
		if !errors.Is(err, ErrSlugTaken) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (s *Service) findAvailableSlug(ctx context.Context, base, festID string) (string, error) {
	exists, err := s.repo.SlugExists(ctx, base)
	if err != nil {
		return "", err
	}
	if !exists {
		return base, nil
	}
	for _, chunkLen := range []int{4, 8, 12, 16, 32} {
		candidate := AppendUUIDChunk(base, festID, chunkLen)
		taken, err := s.repo.SlugExists(ctx, candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
	return AppendUUIDChunk(base, uuid.NewString(), 12), nil
}

// ListMyFests returns all fests the caller is a member of.
func (s *Service) ListMyFests(ctx context.Context, userID string) ([]MyFestItem, error) {
	return s.repo.ListMyFests(ctx, userID)
}

// GetFestPublicBySlug loads minimal fest identity without membership/status visibility gating.
// Used strictly by publicly shareable CanvasFlow form links (including post-event feedback on archived fests).
func (s *Service) GetFestPublicBySlug(ctx context.Context, slug string) (*Fest, error) {
	return s.repo.GetFestBySlug(ctx, NormalizeSlug(slug))
}

// GetFest returns fest details if the caller has fest.read (or is owner).
func (s *Service) GetFest(ctx context.Context, slug, userID string) (*Fest, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestRead)
	if err != nil {
		return nil, err
	}
	return fest, nil
}

// UpdateFest updates fest name, slug, and/or dates if the caller holds fest.update.
func (s *Service) UpdateFest(ctx context.Context, slug, userID string, req UpdateFestRequest) (*Fest, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestUpdate)
	if err != nil {
		return nil, err
	}

	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 2 || len(trimmed) > 200 {
			return nil, ErrInvalidFestName
		}
		name = &trimmed
	}

	var newSlug *string
	if req.Slug != nil {
		normalized := NormalizeSlug(*req.Slug)
		if err := ValidateSlug(normalized); err != nil {
			return nil, err
		}
		newSlug = &normalized
	}

	effStart := fest.StartDate
	if req.HasStart {
		effStart = req.StartDate
	}
	effEnd := fest.EndDate
	if req.HasEnd {
		effEnd = req.EndDate
	}
	if effStart != nil && effEnd != nil && effEnd.Before(*effStart) {
		return nil, ErrInvalidDates
	}

	return s.repo.UpdateFest(ctx, fest.ID, name, newSlug, req.HasStart, req.StartDate, req.HasEnd, req.EndDate, req.Preferences)
}

// GetPreferences returns a fest's preferences (requires fest.read).
func (s *Service) GetPreferences(ctx context.Context, slug, userID string) (*FestPreferences, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestRead)
	if err != nil {
		return nil, err
	}
	p := fest.Preferences
	return &p, nil
}

// UpdatePreferences updates a fest's preferences (requires fest.update).
func (s *Service) UpdatePreferences(ctx context.Context, slug, userID string, req UpdateFestPreferencesRequest) (*FestPreferences, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestUpdate)
	if err != nil {
		return nil, err
	}
	return s.repo.UpdatePreferences(ctx, fest, req.ShowInDraftToNonOrganisers, req.ShowInArchivedToNonOrganisers)
}

func (s *Service) transitionFestStatusOwnerOnly(ctx context.Context, slug, userID, fromStatus, toStatus string) (*Fest, error) {
	fest, err := s.repo.GetFestBySlug(ctx, NormalizeSlug(slug))
	if err != nil {
		return nil, err
	}
	if fest.OwnerID != userID {
		return nil, ErrForbidden
	}
	return s.repo.TransitionFestStatus(ctx, fest.ID, fromStatus, toStatus, userID)
}

// ActivateFest transitions a draft fest to active (owner-only; enforces max 2 active fests).
func (s *Service) ActivateFest(ctx context.Context, slug, userID string) (*Fest, error) {
	return s.transitionFestStatusOwnerOnly(ctx, slug, userID, StatusDraft, StatusActive)
}

// ArchiveFest transitions an active fest to archived (owner-only).
func (s *Service) ArchiveFest(ctx context.Context, slug, userID string) (*Fest, error) {
	return s.transitionFestStatusOwnerOnly(ctx, slug, userID, StatusActive, StatusArchived)
}

// RestoreFest transitions an archived fest back to active (owner-only; enforces max 2 active fests).
func (s *Service) RestoreFest(ctx context.Context, slug, userID string) (*Fest, error) {
	return s.transitionFestStatusOwnerOnly(ctx, slug, userID, StatusArchived, StatusActive)
}

// DeleteFest deletes a fest if the caller holds fest.delete.
func (s *Service) DeleteFest(ctx context.Context, slug, userID string) error {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestDelete)
	if err != nil {
		return err
	}
	memberUserIDs, err := s.repo.deleteFestWithMembers(ctx, fest)
	if err != nil {
		return err
	}
	if s.onMemberRemoved != nil {
		for _, uid := range memberUserIDs {
			s.onMemberRemoved(ctx, fest.ID, uid)
		}
	}
	return nil
}

// QueueLogoUpload validates the raw image (<= 10 MB, JPEG/PNG/WebP), stages it in R2 tmp/,
// and enqueues an outbox job for the media worker to convert to WebP.
func (s *Service) QueueLogoUpload(ctx context.Context, slug, userID string, rawBytes []byte) (*LogoUploadResponse, error) {
	if s.store == nil {
		return nil, ErrMediaNotConfigured
	}
	fest, _, err := s.authorize(ctx, slug, userID, PermFestLogoUpload)
	if err != nil {
		return nil, err
	}

	jobID := uuid.NewString()
	rawKey := fmt.Sprintf("tmp/fests/%s/%s", fest.ID, jobID)
	if err := media.ValidateAndStageImage(ctx, s.store, rawKey, rawBytes); err != nil {
		return nil, err
	}

	prevKey := ""
	if fest.LogoKey != nil {
		prevKey = *fest.LogoKey
	}
	job := media.FestLogoJob{
		JobID:           jobID,
		FestID:          fest.ID,
		RawKey:          rawKey,
		PreviousLogoKey: prevKey,
	}
	if err := s.repo.EnqueueLogoJob(ctx, fest, job); err != nil {
		_ = s.store.Delete(ctx, rawKey)
		return nil, err
	}

	return &LogoUploadResponse{
		JobID:  jobID,
		Status: LogoStatusProcessing,
	}, nil
}

// ListGroups returns all permission groups (roles) for a fest.
func (s *Service) ListGroups(ctx context.Context, slug, userID string) ([]PermissionGroup, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestRolesRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListGroups(ctx, fest.ID)
}

// ListPermissions returns all available permission keys that can be assigned to fest roles.
func (s *Service) ListPermissions(ctx context.Context, slug, userID string) ([]Permission, error) {
	if _, _, err := s.authorize(ctx, slug, userID, PermFestRolesRead); err != nil {
		return nil, err
	}
	return s.repo.ListPermissions(ctx)
}

// CreateRole creates a custom role inside a fest (requires fest.roles.create; non-owners cannot escalate).
func (s *Service) CreateRole(ctx context.Context, slug, userID string, req CreateRoleRequest) (*PermissionGroup, error) {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestRolesCreate)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 80 {
		return nil, ErrInvalidRoleName
	}
	if !access.IsOwner {
		if req.IsOrganiser && !access.IsOrganiser {
			return nil, ErrPrivilegeEscalation
		}
		for _, pk := range req.Permissions {
			if trimmed := strings.TrimSpace(pk); trimmed != "" && !access.HasPermission(trimmed) {
				return nil, ErrPrivilegeEscalation
			}
		}
	}
	return s.repo.CreateRole(ctx, fest, name, req.IsOrganiser, req.Permissions)
}

// UpdateRole updates a non-owner role inside a fest (requires fest.roles.update; non-owners cannot escalate).
func (s *Service) UpdateRole(ctx context.Context, slug, roleID, userID string, req UpdateRoleRequest) (*PermissionGroup, error) {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestRolesUpdate)
	if err != nil {
		return nil, err
	}
	var name *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 2 || len(trimmed) > 80 {
			return nil, ErrInvalidRoleName
		}
		name = &trimmed
	}
	if !access.IsOwner {
		if req.IsOrganiser != nil && *req.IsOrganiser && !access.IsOrganiser {
			return nil, ErrPrivilegeEscalation
		}
		if req.HasPermissions {
			for _, pk := range req.Permissions {
				if trimmed := strings.TrimSpace(pk); trimmed != "" && !access.HasPermission(trimmed) {
					return nil, ErrPrivilegeEscalation
				}
			}
		}
	}
	updated, err := s.repo.UpdateRole(ctx, fest, access, roleID, name, req.IsOrganiser, req.HasPermissions, req.Permissions)
	if err != nil {
		return nil, err
	}
	if s.onMemberAccessChanged != nil {
		if uids, uErr := s.repo.ListRoleMemberUserIDs(ctx, fest.ID, []string{roleID}); uErr == nil {
			for _, uid := range uids {
				s.onMemberAccessChanged(ctx, fest.ID, uid)
			}
		}
	}
	return updated, nil
}

// DeleteRole deletes a non-owner role from a fest (requires fest.roles.delete; non-owners cannot delete higher roles).
func (s *Service) DeleteRole(ctx context.Context, slug, roleID, userID string) error {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestRolesDelete)
	if err != nil {
		return err
	}
	var affectedUserIDs []string
	if s.onMemberAccessChanged != nil {
		affectedUserIDs, _ = s.repo.ListRoleMemberUserIDs(ctx, fest.ID, []string{roleID})
	}
	if err := s.repo.DeleteRole(ctx, fest, access, roleID); err != nil {
		return err
	}
	if s.onMemberAccessChanged != nil {
		for _, uid := range affectedUserIDs {
			s.onMemberAccessChanged(ctx, fest.ID, uid)
		}
	}
	return nil
}

// ListAuditLogs returns paginated, filtered audit logs scoped to a fest (requires fest.audit.read).
func (s *Service) ListAuditLogs(ctx context.Context, slug, userID string, filter AuditLogFilter) ([]AuditLogEntry, int64, int, int, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestAuditRead)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 100 {
		filter.Limit = 100
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	entries, total, err := s.repo.ListAuditLogs(ctx, fest.ID, filter)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	return entries, total, filter.Limit, filter.Offset, nil
}

// ListMembers returns paginated members (including lazy pending invites) for a fest.
func (s *Service) ListMembers(ctx context.Context, slug, userID string, limit, offset int) ([]Member, int, int, error) {
	fest, _, err := s.authorize(ctx, slug, userID, PermFestMembersRead)
	if err != nil {
		return nil, 0, 0, err
	}
	limit, offset = clampPage(limit, offset)
	members, err := s.repo.ListMembers(ctx, fest.ID, limit, offset)
	return members, limit, offset, err
}

// AddMember adds a user by email (binding immediately or creating a pending invite).
func (s *Service) AddMember(ctx context.Context, slug, userID string, req AddMemberRequest) (*Member, error) {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestMembersAdd)
	if err != nil {
		return nil, err
	}

	parsed, err := mail.ParseAddress(strings.TrimSpace(req.Email))
	if err != nil || parsed.Address == "" {
		return nil, ErrInvalidEmail
	}
	if req.Name == nil {
		return nil, ErrInvalidName
	}
	trimmedName := strings.TrimSpace(*req.Name)
	if trimmedName == "" {
		return nil, ErrInvalidName
	}
	if len(trimmedName) > 255 {
		trimmedName = trimmedName[:255]
	}
	invitedName := &trimmedName
	roleIDs, err := resolveSingleRoleIDs(req.RoleID, req.RoleIDs, req.GroupIDs)
	if err != nil {
		return nil, err
	}
	return s.repo.AddMemberByEmail(ctx, fest, parsed.Address, invitedName, roleIDs, access)
}

// UpdateMemberRoles replaces a non-owner member's assigned role (single role per member).
func (s *Service) UpdateMemberRoles(ctx context.Context, slug, memberID, userID string, req UpdateMemberRolesRequest) (*Member, error) {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestMembersUpdate)
	if err != nil {
		return nil, err
	}
	roleIDs, err := resolveSingleRoleIDs(req.RoleID, req.RoleIDs, req.GroupIDs)
	if err != nil {
		return nil, err
	}
	if len(roleIDs) == 0 {
		return nil, ErrEmptyRoles
	}
	member, err := s.repo.UpdateMemberGroups(ctx, fest, memberID, roleIDs, access)
	if err != nil {
		return nil, err
	}
	if s.onMemberAccessChanged != nil && member != nil && member.UserID != nil && *member.UserID != "" {
		s.onMemberAccessChanged(ctx, fest.ID, *member.UserID)
	}
	return member, nil
}

// BulkAddMembers validates and bulk-adds members (emails, names, role_id) with per-row results.
func (s *Service) BulkAddMembers(ctx context.Context, slug, userID string, req BulkAddMembersRequest) (*BulkAddResult, error) {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestMembersAdd)
	if err != nil {
		return nil, err
	}
	if len(req.Members) > MaxBulkAddMembers {
		return nil, ErrBatchTooLarge
	}

	validRows := make([]BulkAddRow, 0, len(req.Members))
	var preErrors []BulkAddMemberError
	for i, item := range req.Members {
		parsed, err := mail.ParseAddress(strings.TrimSpace(item.Email))
		if err != nil || parsed.Address == "" {
			preErrors = append(preErrors, BulkAddMemberError{
				Index:  i,
				Email:  item.Email,
				Reason: ErrInvalidEmail.Error(),
			})
			continue
		}
		trimmedName := strings.TrimSpace(item.Name)
		if trimmedName == "" {
			preErrors = append(preErrors, BulkAddMemberError{
				Index:  i,
				Email:  item.Email,
				Reason: ErrInvalidName.Error(),
			})
			continue
		}
		if len(trimmedName) > 255 {
			trimmedName = trimmedName[:255]
		}
		invitedName := &trimmedName
		roleIDs, err := resolveSingleRoleIDs(item.RoleID, item.RoleIDs, item.GroupIDs)
		if err != nil {
			preErrors = append(preErrors, BulkAddMemberError{
				Index:  i,
				Email:  item.Email,
				Reason: err.Error(),
			})
			continue
		}
		validRows = append(validRows, BulkAddRow{
			Index:       i,
			Email:       strings.ToLower(strings.TrimSpace(parsed.Address)),
			InvitedName: invitedName,
			GroupIDs:    roleIDs,
		})
	}

	return s.repo.BulkAddMembers(ctx, fest, validRows, preErrors, access)
}

func resolveSingleRoleIDs(single *string, roleIDs, groupIDs []string) ([]string, error) {
	collected := make([]string, 0, 2)
	if single != nil {
		if trimmed := strings.TrimSpace(*single); trimmed != "" {
			collected = append(collected, trimmed)
		}
	}
	for _, id := range roleIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			collected = append(collected, trimmed)
		}
	}
	for _, id := range groupIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			collected = append(collected, trimmed)
		}
	}
	unique := dedupeStrings(collected)
	if len(unique) > 1 {
		return nil, ErrMultipleRolesNotAllowed
	}
	return unique, nil
}

// TransferOwnership transfers fest ownership from the current owner to a bound fest member.
func (s *Service) TransferOwnership(ctx context.Context, slug, currentOwnerID, targetMemberID string) (*Fest, error) {
	fest, err := s.repo.GetFestBySlug(ctx, NormalizeSlug(slug))
	if err != nil {
		return nil, err
	}
	if fest.OwnerID != currentOwnerID {
		return nil, ErrOnlyOwnerCanTransfer
	}
	updated, err := s.repo.TransferOwnership(ctx, fest.ID, currentOwnerID, targetMemberID)
	if err != nil {
		return nil, err
	}
	if s.onMemberAccessChanged != nil {
		s.onMemberAccessChanged(ctx, fest.ID, currentOwnerID)
		if updated != nil && updated.OwnerID != "" && updated.OwnerID != currentOwnerID {
			s.onMemberAccessChanged(ctx, fest.ID, updated.OwnerID)
		}
	}
	return updated, nil
}

// RemoveMember removes a non-owner member from a fest.
func (s *Service) RemoveMember(ctx context.Context, slug, memberID, userID string) error {
	fest, access, err := s.authorize(ctx, slug, userID, PermFestMembersRemove)
	if err != nil {
		return err
	}
	removedUserID, err := s.repo.RemoveMember(ctx, fest, memberID, access)
	if err != nil {
		return err
	}
	if s.onMemberRemoved != nil && removedUserID != nil && *removedUserID != "" {
		s.onMemberRemoved(ctx, fest.ID, *removedUserID)
	}
	return nil
}

// ClaimPendingMemberships binds pending email invites to userID on Kael sign-in.
func (s *Service) ClaimPendingMemberships(ctx context.Context, userID, email string) error {
	_, err := s.repo.ClaimPendingMemberships(ctx, userID, email)
	return err
}

// ValidateAssignableRole verifies that roleID belongs to festID, is not owner, and is dominated by caller.
func (s *Service) ValidateAssignableRole(ctx context.Context, festID, roleID string, caller *MemberAccess) error {
	return s.repo.ValidateAssignableRole(ctx, festID, roleID, caller)
}

// Authorize resolves a fest by slug and verifies that userID holds requiredPerm
// (also enforcing draft/archived visibility preferences for non-organisers).
func (s *Service) Authorize(ctx context.Context, slug, userID, requiredPerm string) (*Fest, *MemberAccess, error) {
	return s.authorize(ctx, slug, userID, requiredPerm)
}

// GetFestWithAccess resolves a fest by slug and loads userID's membership access (nil if not a member).
func (s *Service) GetFestWithAccess(ctx context.Context, slug, userID string) (*Fest, *MemberAccess, error) {
	fest, err := s.repo.GetFestBySlug(ctx, NormalizeSlug(slug))
	if err != nil {
		return nil, nil, err
	}
	if userID == "" {
		return fest, nil, nil
	}
	access, err := s.repo.GetMemberAccess(ctx, fest, userID)
	if err != nil {
		return nil, nil, err
	}
	return fest, access, nil
}

func (s *Service) authorize(ctx context.Context, slug, userID, requiredPerm string) (*Fest, *MemberAccess, error) {
	fest, err := s.repo.GetFestBySlug(ctx, NormalizeSlug(slug))
	if err != nil {
		return nil, nil, err
	}
	access, err := s.repo.GetMemberAccess(ctx, fest, userID)
	if err != nil {
		return nil, nil, err
	}
	if access == nil || !access.HasPermission(requiredPerm) || !CanViewFest(fest, access) {
		return nil, nil, ErrForbidden
	}
	return fest, access, nil
}
