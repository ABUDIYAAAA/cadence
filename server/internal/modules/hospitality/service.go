package hospitality

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/pnl"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// BudgetPnLMergerFunc merges an approved guest budget item into the central P&L sheet inside the caller's transaction.
type BudgetPnLMergerFunc func(ctx context.Context, tx pgx.Tx, festID, entryType, title string, amount float64, reason string, proofURL *string, actorID string) (string, error)

// ApprovalNotifier notifies fest owner & organisers when a guest budget item enters pending_approval.
type ApprovalNotifier func(ctx context.Context, fest *fests.Fest, guestID, itemID, title string, amount float64, requestedBy string)

// MemberSnapshot is the narrow member record injected from fests (avoiding raw SQL against fest_members).
type MemberSnapshot struct {
	MemberID    string
	UserID      *string
	Name        string
	Email       string
	IsOrganiser bool
}

// MemberResolver resolves a fest member and whether they hold an organiser/volunteer role.
type MemberResolver func(ctx context.Context, festID, memberID string) (*MemberSnapshot, error)

type Service struct {
	repo             *Repository
	festsSvc               *fests.Service
	auditor                pkgAudit.Recorder
	budgetPnLMerger        BudgetPnLMergerFunc
	approvalNotifier       ApprovalNotifier
	budgetReviewedNotifier BudgetReviewedNotifier
	memberResolver         MemberResolver
}

// BudgetReviewedNotifier is invoked when a hospitality budget item is approved, rejected, or sent back for revision.
type BudgetReviewedNotifier func(ctx context.Context, fest *fests.Fest, item *BudgetItem, guestID, decision, comment, reviewerID string)

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

func (s *Service) WithMemberResolver(fn MemberResolver) *Service {
	s.memberResolver = fn
	return s
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	if s.repo != nil {
		s.repo.WithAuditor(rec)
	}
	return s
}

func (s *Service) WithBudgetPnLMerger(fn BudgetPnLMergerFunc) *Service {
	s.budgetPnLMerger = fn
	return s
}

func (s *Service) WithApprovalNotifier(fn ApprovalNotifier) *Service {
	s.approvalNotifier = fn
	return s
}

func (s *Service) WithBudgetReviewedNotifier(fn BudgetReviewedNotifier) *Service {
	s.budgetReviewedNotifier = fn
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetID, desc string, details map[string]any) {
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, pkgAudit.TargetHospitalityGuest, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "hospitality",
		EntityID: targetID,
		Details:  details,
	})
}

func (s *Service) authorizeGuestAccess(ctx context.Context, festSlug, guestID, userID string) (*fests.Fest, *fests.MemberAccess, *Guest, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, nil, mapFestErr(err)
	}
	if access == nil || !fests.CanViewFest(fest, access) {
		return nil, nil, nil, ErrForbidden
	}
	guest, err := s.repo.GetGuestByID(ctx, fest.ID, guestID)
	if err != nil {
		return nil, nil, nil, err
	}
	if access.HasPermission(fests.PermFestHospitalityManage) {
		return fest, access, guest, nil
	}
	isPOC, err := s.repo.IsGuestPOC(ctx, guest.ID, userID)
	if err != nil {
		return nil, nil, nil, err
	}
	if !isPOC {
		return nil, nil, nil, ErrForbidden
	}
	return fest, access, guest, nil
}

// --- Guests ---

func (s *Service) ListGuests(ctx context.Context, festSlug, userID string) ([]Guest, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil || !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	if access.HasPermission(fests.PermFestHospitalityManage) {
		return s.repo.ListGuests(ctx, fest.ID, "")
	}
	if access.HasPermission(fests.PermFestHospitalityCoord) || access.IsOrganiser {
		return s.repo.ListGuests(ctx, fest.ID, userID)
	}
	return nil, ErrForbidden
}

func (s *Service) GetGuest(ctx context.Context, festSlug, guestID, userID string) (*Guest, error) {
	_, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	return guest, err
}

func (s *Service) CreateGuest(ctx context.Context, festSlug, userID string, req CreateGuestRequest) (*Guest, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestHospitalityManage)
	if err != nil {
		return nil, mapFestErr(err)
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 160 {
		return nil, ErrInvalidGuestName
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = GuestStatusExpected
	}
	if !isValidGuestStatus(status) {
		return nil, ErrInvalidGuestStatus
	}
	if req.ArrivingAt != nil && req.DepartingAt != nil && req.DepartingAt.Before(*req.ArrivingAt) {
		return nil, ErrInvalidTimelineTime
	}
	var eventID *string
	if req.EventID != nil && strings.TrimSpace(*req.EventID) != "" {
		eid := strings.TrimSpace(*req.EventID)
		if _, err := uuid.Parse(eid); err != nil {
			return nil, errors.New("invalid event_id")
		}
		ok, err := s.repo.EventBelongsToFest(ctx, fest.ID, eid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("event not found in fest")
		}
		eventID = &eid
	}
	createdBy := userID
	guest, err := s.repo.CreateGuest(ctx, Guest{
		FestID:        fest.ID,
		EventID:       eventID,
		Name:          name,
		RoleTitle:     strings.TrimSpace(req.RoleTitle),
		Organization:  strings.TrimSpace(req.Organization),
		Phone:         strings.TrimSpace(req.Phone),
		Email:         strings.TrimSpace(req.Email),
		ArrivingAt:    req.ArrivingAt,
		DepartingAt:   req.DepartingAt,
		TravelMode:    strings.TrimSpace(req.TravelMode),
		TravelDetails: strings.TrimSpace(req.TravelDetails),
		Accommodation: strings.TrimSpace(req.Accommodation),
		Notes:         strings.TrimSpace(req.Notes),
		Status:        status,
		CreatedBy:     &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityGuestCreated, guest.ID,
			fmt.Sprintf("Created hospitality guest %q", guest.Name),
			map[string]any{"name": guest.Name, "status": guest.Status},
		)
	}
	return guest, err
}

func (s *Service) UpdateGuest(ctx context.Context, festSlug, guestID, userID string, req UpdateGuestRequest) (*Guest, error) {
	fest, _, existing, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 160 {
			return nil, ErrInvalidGuestName
		}
		existing.Name = n
	}
	if req.EventID != nil {
		eid := strings.TrimSpace(*req.EventID)
		if eid == "" {
			existing.EventID = nil
		} else {
			if _, err := uuid.Parse(eid); err != nil {
				return nil, errors.New("invalid event_id")
			}
			ok, err := s.repo.EventBelongsToFest(ctx, fest.ID, eid)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("event not found in fest")
			}
			existing.EventID = &eid
		}
	}
	if req.RoleTitle != nil {
		existing.RoleTitle = strings.TrimSpace(*req.RoleTitle)
	}
	if req.Organization != nil {
		existing.Organization = strings.TrimSpace(*req.Organization)
	}
	if req.Phone != nil {
		existing.Phone = strings.TrimSpace(*req.Phone)
	}
	if req.Email != nil {
		existing.Email = strings.TrimSpace(*req.Email)
	}
	if req.ArrivingAt != nil {
		existing.ArrivingAt = req.ArrivingAt
	}
	if req.DepartingAt != nil {
		existing.DepartingAt = req.DepartingAt
	}
	if existing.ArrivingAt != nil && existing.DepartingAt != nil && existing.DepartingAt.Before(*existing.ArrivingAt) {
		return nil, ErrInvalidTimelineTime
	}
	if req.TravelMode != nil {
		existing.TravelMode = strings.TrimSpace(*req.TravelMode)
	}
	if req.TravelDetails != nil {
		existing.TravelDetails = strings.TrimSpace(*req.TravelDetails)
	}
	if req.Accommodation != nil {
		existing.Accommodation = strings.TrimSpace(*req.Accommodation)
	}
	if req.Notes != nil {
		existing.Notes = strings.TrimSpace(*req.Notes)
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if !isValidGuestStatus(st) {
			return nil, ErrInvalidGuestStatus
		}
		existing.Status = st
	}
	updated, err := s.repo.UpdateGuest(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityGuestUpdated, updated.ID,
			fmt.Sprintf("Updated hospitality guest %q (status=%s)", updated.Name, updated.Status),
			map[string]any{"name": updated.Name, "status": updated.Status},
		)
	}
	return updated, err
}

func (s *Service) DeleteGuest(ctx context.Context, festSlug, guestID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestHospitalityManage)
	if err != nil {
		return mapFestErr(err)
	}
	if err := s.repo.DeleteGuest(ctx, fest.ID, guestID); err != nil {
		return err
	}
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityGuestDeleted, guestID,
			fmt.Sprintf("Deleted hospitality guest %s", guestID), nil,
		)
	}
	return nil
}

// --- POCs ---

func (s *Service) AssignPOC(ctx context.Context, festSlug, guestID, actorID string, req AssignPOCRequest) (*GuestPOC, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestHospitalityManage)
	if err != nil {
		return nil, mapFestErr(err)
	}
	guest, err := s.repo.GetGuestByID(ctx, fest.ID, guestID)
	if err != nil {
		return nil, err
	}
	var member *eligibleMemberInfo
	if s.memberResolver != nil {
		snap, mErr := s.memberResolver(ctx, fest.ID, strings.TrimSpace(req.MemberID))
		if mErr != nil || snap == nil || !snap.IsOrganiser {
			return nil, ErrPOCNotEligible
		}
		member = &eligibleMemberInfo{
			MemberID: snap.MemberID,
			UserID:   snap.UserID,
			Name:     snap.Name,
			Email:    snap.Email,
		}
	} else {
		var mErr error
		member, mErr = s.repo.ResolveEligiblePOC(ctx, fest.ID, strings.TrimSpace(req.MemberID))
		if mErr != nil {
			return nil, mErr
		}
	}
	email := strings.TrimSpace(req.Email)
	if email == "" {
		email = member.Email
	}
	assignedBy := actorID
	poc, err := s.repo.CreatePOC(ctx, GuestPOC{
		FestID:     fest.ID,
		GuestID:    guest.ID,
		MemberID:   member.MemberID,
		UserID:     member.UserID,
		Phone:      strings.TrimSpace(req.Phone),
		WhatsApp:   strings.TrimSpace(req.WhatsApp),
		AltPhone:   strings.TrimSpace(req.AltPhone),
		Email:      email,
		ShiftNotes: strings.TrimSpace(req.ShiftNotes),
		IsPrimary:  req.IsPrimary,
		AssignedBy: &assignedBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionHospitalityPOCAssigned, guest.ID,
			fmt.Sprintf("Assigned POC %q to guest %q", poc.MemberName, guest.Name),
			map[string]any{"poc_id": poc.ID, "member_id": poc.MemberID, "is_primary": poc.IsPrimary},
		)
	}
	return poc, err
}

func (s *Service) UpdatePOC(ctx context.Context, festSlug, guestID, pocID, actorID string, req UpdatePOCRequest) (*GuestPOC, error) {
	fest, access, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, actorID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetPOCByID(ctx, guest.ID, pocID)
	if err != nil {
		return nil, err
	}
	isManager := access.HasPermission(fests.PermFestHospitalityManage)
	if !isManager {
		if existing.UserID == nil || *existing.UserID != actorID {
			return nil, ErrForbidden
		}
		if req.IsPrimary != nil && *req.IsPrimary != existing.IsPrimary {
			return nil, ErrForbidden
		}
	}
	if req.Phone != nil {
		existing.Phone = strings.TrimSpace(*req.Phone)
	}
	if req.WhatsApp != nil {
		existing.WhatsApp = strings.TrimSpace(*req.WhatsApp)
	}
	if req.AltPhone != nil {
		existing.AltPhone = strings.TrimSpace(*req.AltPhone)
	}
	if req.Email != nil {
		existing.Email = strings.TrimSpace(*req.Email)
	}
	if req.ShiftNotes != nil {
		existing.ShiftNotes = strings.TrimSpace(*req.ShiftNotes)
	}
	if isManager && req.IsPrimary != nil {
		existing.IsPrimary = *req.IsPrimary
	}
	updated, err := s.repo.UpdatePOC(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionHospitalityPOCUpdated, guest.ID,
			fmt.Sprintf("Updated POC contact details for %q on guest %q", updated.MemberName, guest.Name),
			map[string]any{"poc_id": updated.ID, "is_primary": updated.IsPrimary},
		)
	}
	return updated, err
}

func (s *Service) RemovePOC(ctx context.Context, festSlug, guestID, pocID, actorID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestHospitalityManage)
	if err != nil {
		return mapFestErr(err)
	}
	if _, err := s.repo.GetGuestByID(ctx, fest.ID, guestID); err != nil {
		return err
	}
	if err := s.repo.DeletePOC(ctx, guestID, pocID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionHospitalityPOCRemoved, guestID,
		fmt.Sprintf("Removed POC %s from guest %s", pocID, guestID),
		map[string]any{"poc_id": pocID},
	)
	return nil
}

// --- Guest Timeline ---

func (s *Service) ListTimeline(ctx context.Context, festSlug, guestID, userID string) ([]TimelineItem, error) {
	_, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListTimeline(ctx, guest.ID)
}

func (s *Service) CreateTimelineItem(ctx context.Context, festSlug, guestID, userID string, req CreateTimelineItemRequest) (*TimelineItem, error) {
	fest, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(req.Title)
	if len(title) < 2 || len(title) > 200 {
		return nil, ErrInvalidTimelineTitle
	}
	if req.ScheduledAt.IsZero() || (req.EndAt != nil && req.EndAt.Before(req.ScheduledAt)) {
		return nil, ErrInvalidTimelineTime
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = TimelineStatusPlanned
	}
	if !isValidTimelineStatus(status) {
		return nil, ErrInvalidTimelineStatus
	}
	createdBy := userID
	item, err := s.repo.CreateTimelineItem(ctx, TimelineItem{
		FestID:      fest.ID,
		GuestID:     guest.ID,
		Title:       title,
		Description: strings.TrimSpace(req.Description),
		Location:    strings.TrimSpace(req.Location),
		ScheduledAt: req.ScheduledAt.UTC(),
		EndAt:       req.EndAt,
		Status:      status,
		SortOrder:   req.SortOrder,
		CreatedBy:   &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityTimelineCreated, guest.ID,
			fmt.Sprintf("Added timeline stop %q for guest %q", item.Title, guest.Name),
			map[string]any{"item_id": item.ID, "location": item.Location, "scheduled_at": item.ScheduledAt},
		)
	}
	return item, err
}

func (s *Service) UpdateTimelineItem(ctx context.Context, festSlug, guestID, itemID, userID string, req UpdateTimelineItemRequest) (*TimelineItem, error) {
	fest, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetTimelineItemByID(ctx, guest.ID, itemID)
	if err != nil {
		return nil, err
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if len(t) < 2 || len(t) > 200 {
			return nil, ErrInvalidTimelineTitle
		}
		existing.Title = t
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.Location != nil {
		existing.Location = strings.TrimSpace(*req.Location)
	}
	if req.ScheduledAt != nil {
		existing.ScheduledAt = req.ScheduledAt.UTC()
	}
	if req.EndAt != nil {
		existing.EndAt = req.EndAt
	}
	if existing.EndAt != nil && existing.EndAt.Before(existing.ScheduledAt) {
		return nil, ErrInvalidTimelineTime
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if !isValidTimelineStatus(st) {
			return nil, ErrInvalidTimelineStatus
		}
		existing.Status = st
	}
	if req.SortOrder != nil {
		existing.SortOrder = *req.SortOrder
	}
	updated, err := s.repo.UpdateTimelineItem(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityTimelineUpdated, guest.ID,
			fmt.Sprintf("Updated timeline stop %q for guest %q", updated.Title, guest.Name),
			map[string]any{"item_id": updated.ID, "status": updated.Status},
		)
	}
	return updated, err
}

func (s *Service) DeleteTimelineItem(ctx context.Context, festSlug, guestID, itemID, userID string) error {
	fest, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteTimelineItem(ctx, guest.ID, itemID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityTimelineDeleted, guest.ID,
		fmt.Sprintf("Deleted timeline stop %s for guest %q", itemID, guest.Name),
		map[string]any{"item_id": itemID},
	)
	return nil
}

// --- Guest Budget Items ---

func (s *Service) ListGuestBudgetItems(ctx context.Context, festSlug, guestID, userID string) ([]BudgetItem, error) {
	_, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListGuestBudgetItems(ctx, guest.ID)
}

func (s *Service) ListPendingBudgetItems(ctx context.Context, festSlug, userID string) ([]BudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return s.repo.ListPendingBudgetItems(ctx, fest.ID)
}

func (s *Service) CreateBudgetItem(ctx context.Context, festSlug, guestID, userID string, req CreateBudgetItemRequest) (*BudgetItem, error) {
	fest, access, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	title, entryType, err := pnl.ValidateBudgetItemInput(req.Title, req.EntryType, req.Amount)
	if err != nil {
		if err == pnl.ErrInvalidTitle {
			return nil, ErrInvalidBudgetTitle
		}
		if err == pnl.ErrInvalidEntryType {
			return nil, ErrInvalidBudgetEntryType
		}
		return nil, ErrInvalidBudgetAmount
	}

	proofURL, err := pnl.ValidateOptionalProofURL(req.ProofURL)
	if err != nil {
		return nil, err
	}

	initStatus, revBy, revAt, shouldMerge := pnl.ResolveInitialBudgetStatus(access.HasPermission(fests.PermFestPnLCreate), userID, time.Now().UTC())
	b := BudgetItem{
		FestID:     fest.ID,
		GuestID:    guest.ID,
		Title:      title,
		EntryType:  entryType,
		Amount:     req.Amount,
		Reason:     strings.TrimSpace(req.Reason),
		ProofURL:   proofURL,
		Status:     initStatus,
		CreatedBy:  &userID,
		ReviewedBy: revBy,
		ReviewedAt: revAt,
	}

	var mergeFn BudgetPnLMergerFunc
	if shouldMerge {
		mergeFn = s.budgetPnLMerger
	}
	created, err := s.repo.CreateBudgetItem(ctx, b, mergeFn)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityBudgetCreated, guest.ID,
		fmt.Sprintf("Created budget item %q (%.2f, status=%s) for guest %q", created.Title, created.Amount, created.Status, guest.Name),
		map[string]any{"item_id": created.ID, "amount": created.Amount, "status": created.Status},
	)
	if created.Status == BudgetStatusPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, guest.ID, created.ID, created.Title, created.Amount, userID)
	}
	return created, nil
}

func (s *Service) UpdateBudgetItem(ctx context.Context, festSlug, guestID, itemID, userID string, req UpdateBudgetItemRequest) (*BudgetItem, error) {
	fest, access, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetBudgetItemByID(ctx, guest.ID, itemID)
	if err != nil {
		return nil, err
	}
	isCreator := existing.CreatedBy != nil && *existing.CreatedBy == userID
	if !isCreator && !access.HasPermission(fests.PermFestHospitalityManage) && !access.HasPermission(fests.PermFestPnLUpdate) {
		return nil, ErrForbidden
	}
	if existing.Status == BudgetStatusApproved {
		return nil, ErrBudgetAlreadyApproved
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if len(t) < 2 || len(t) > 200 {
			return nil, ErrInvalidBudgetTitle
		}
		existing.Title = t
	}
	if req.EntryType != nil {
		et := strings.ToLower(strings.TrimSpace(*req.EntryType))
		if et != BudgetTypeExpense && et != BudgetTypeIncome {
			return nil, ErrInvalidBudgetEntryType
		}
		existing.EntryType = et
	}
	if req.Amount != nil {
		if *req.Amount < 0 {
			return nil, ErrInvalidBudgetAmount
		}
		existing.Amount = *req.Amount
	}
	if req.Reason != nil {
		existing.Reason = strings.TrimSpace(*req.Reason)
	}
	if req.ProofURL != nil {
		proofURL, err := pnl.ValidateOptionalProofURL(req.ProofURL)
		if err != nil {
			return nil, err
		}
		existing.ProofURL = proofURL
	}
	existing.Status = BudgetStatusPendingApproval
	updated, err := s.repo.UpdateBudgetItem(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityBudgetUpdated, guest.ID,
			fmt.Sprintf("Updated/resubmitted budget item %q (%.2f) for guest %q", updated.Title, updated.Amount, guest.Name),
			map[string]any{"item_id": updated.ID, "amount": updated.Amount},
		)
		if s.approvalNotifier != nil {
			s.approvalNotifier(ctx, fest, guest.ID, updated.ID, updated.Title, updated.Amount, userID)
		}
	}
	return updated, err
}

func (s *Service) DeleteBudgetItem(ctx context.Context, festSlug, guestID, itemID, userID string) error {
	fest, access, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return err
	}
	existing, err := s.repo.GetBudgetItemByID(ctx, guest.ID, itemID)
	if err != nil {
		return err
	}
	isCreator := existing.CreatedBy != nil && *existing.CreatedBy == userID
	if !isCreator && !access.HasPermission(fests.PermFestHospitalityManage) && !access.HasPermission(fests.PermFestPnLUpdate) {
		return ErrForbidden
	}
	if existing.Status == BudgetStatusApproved {
		return ErrBudgetAlreadyApproved
	}
	if err := s.repo.DeleteBudgetItem(ctx, guest.ID, itemID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionHospitalityBudgetDeleted, guest.ID,
		fmt.Sprintf("Deleted budget item %s for guest %q", itemID, guest.Name),
		map[string]any{"item_id": itemID},
	)
	return nil
}

func (s *Service) ReviewBudgetItem(ctx context.Context, festSlug, guestID, itemID, reviewerID, decision, comment string) (*BudgetItem, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, reviewerID, fests.PermFestPnLUpdate)
	if err != nil {
		return nil, mapFestErr(err)
	}
	updated, err := s.repo.ReviewBudgetItemTx(ctx, fest.ID, guestID, itemID, reviewerID, decision, comment, s.budgetPnLMerger)
	if err == nil {
		s.recordAudit(ctx, fest.ID, reviewerID, pkgAudit.ActionHospitalityBudgetReviewed, guestID,
			fmt.Sprintf("Reviewed guest budget item %q -> %s", updated.Title, decision),
			map[string]any{"item_id": updated.ID, "status": decision, "pnl_entry_id": updated.PnLEntryID},
		)
		if s.budgetReviewedNotifier != nil && updated != nil && updated.CreatedBy != nil && *updated.CreatedBy != "" {
			s.budgetReviewedNotifier(ctx, fest, updated, guestID, decision, comment, reviewerID)
		}
	}
	return updated, err
}

// GenerateTasksResult reports operational tasks created from a guest's arrival/departure and timeline.
type GenerateTasksResult struct {
	CreatedCount int      `json:"created_count"`
	TaskIDs      []string `json:"task_ids"`
}

func (s *Service) GenerateTasksFromGuest(ctx context.Context, festSlug, guestID, userID string) (*GenerateTasksResult, error) {
	fest, _, guest, err := s.authorizeGuestAccess(ctx, festSlug, guestID, userID)
	if err != nil {
		return nil, err
	}
	ids, err := s.repo.GenerateTasksFromGuest(ctx, fest.ID, guest, userID)
	if err != nil {
		return nil, err
	}
	return &GenerateTasksResult{
		CreatedCount: len(ids),
		TaskIDs:      ids,
	}, nil
}

func isValidGuestStatus(s string) bool {
	return s == GuestStatusExpected || s == GuestStatusArrived || s == GuestStatusDeparted || s == GuestStatusCancelled
}

func isValidTimelineStatus(s string) bool {
	return s == TimelineStatusPlanned || s == TimelineStatusInProgress || s == TimelineStatusCompleted || s == TimelineStatusCancelled
}

func mapFestErr(err error) error {
	if err == fests.ErrForbidden {
		return ErrForbidden
	}
	return err
}
