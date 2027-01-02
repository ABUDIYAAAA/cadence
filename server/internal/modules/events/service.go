package events

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/storage"
	"github.com/google/uuid"
)

var (
	ErrForbidden              = errors.New("insufficient permissions for this event")
	ErrInvalidEventName       = errors.New("event name must be between 2 and 200 characters")
	ErrInvalidEventTimes      = errors.New("event start_time and end_time are required and end_time must be on or after start_time")
	ErrOutsideFestDates       = errors.New("event timings must fall within the parent fest's start and end dates")
	ErrInvalidStatus          = errors.New("status must be draft, published, or archived")
	ErrInvalidVisibility      = errors.New("visibility must be public or restricted")
	ErrInvalidParticipation   = errors.New("participation_mode must be solo or team")
	ErrInvalidTeamSizes       = errors.New("min_team_size must be >= 1 and max_team_size >= min_team_size")
	ErrSoloCannotFormTeams    = errors.New("solo events cannot enable team formation")
	ErrInvalidAllowedEmail    = errors.New("all allowed_emails must be valid email addresses")
	ErrMediaNotConfigured     = errors.New("media storage is not configured")
	ErrInvalidImageType       = errors.New("banner must be a JPEG, PNG, or WebP image")
	ErrImageTooLarge          = errors.New("banner exceeds maximum size of 10 MB")
	ErrInvalidTeamName        = errors.New("team name must be between 2 and 120 characters")
	ErrTeamsDisabled          = errors.New("team formation is not enabled for this event")
	ErrEventNotPublished      = errors.New("teams can only be created or joined for published events")
	ErrInvalidReviewStatus    = errors.New("review status must be approved, rejected, or waitlisted")
	ErrInvalidRegWindow       = errors.New("reg_end must be on or after reg_start and on or before event end_time")
	ErrInvalidMaxCapacity     = errors.New("max_capacity must be >= 1")
	ErrInvalidWaitlistMode    = errors.New("waitlist_promotion_mode must be manual or auto_fifo")
)

// RegistrationStatusNotifier is wired in bootstrap to notify solo/team participants
// when their registration is approved, promoted, waitlisted, or rejected.
type RegistrationStatusNotifier func(ctx context.Context, fest *fests.Fest, ev *Event, reg *Registration, status string, reason *string, targetUserIDs []string)

// EventAccessNotifier is wired in bootstrap to notify users added to an event's allowlist
// (including hidden/restricted events).
type EventAccessNotifier func(ctx context.Context, fest *fests.Fest, ev *Event, addedUserIDs []string)

// ApprovalNotifier is wired in bootstrap to notify the fest owner and organisers when an
// event publish request or event announcement enters pending_approval.
type ApprovalNotifier func(ctx context.Context, fest *fests.Fest, ev *Event, kind, entityID, title, requestedBy string)

type Service struct {
	repo                 *Repository
	festsSvc             *fests.Service
	store                storage.ObjectStore
	tasksProvider         FestTasksProvider
	judgingRoundsProvider FestJudgingRoundsProvider
	hospitalityProvider   FestHospitalityProvider
	checkinGatesProvider  FestCheckinGatesProvider
	announcementNotifier  AnnouncementNotifier
	regStatusNotifier    RegistrationStatusNotifier
	eventAccessNotifier  EventAccessNotifier
	approvalNotifier     ApprovalNotifier
	onAccessChanged      func(ctx context.Context, eventID, userID string)
	onChannelArchived    func(ctx context.Context, channelID string)
}

// WithAccessChangedHook registers a callback invoked when a user's event registration
// or organiser status changes (used to invalidate cached chat permissions).
func (s *Service) WithAccessChangedHook(fn func(ctx context.Context, eventID, userID string)) *Service {
	s.onAccessChanged = fn
	return s
}

// WithChannelArchivedHook registers a callback invoked when event chat channels are frozen
// during event cancellation or completion so active WebSocket subscriptions are revoked.
func (s *Service) WithChannelArchivedHook(fn func(ctx context.Context, channelID string)) *Service {
	s.onChannelArchived = fn
	return s
}

func NewService(repo *Repository, festsSvc *fests.Service, store storage.ObjectStore) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
		store:    store,
	}
}

// WithFestTasksProvider injects a narrow read callback so the fest-level unified timeline
// includes tasks without events importing the tasks package.
func (s *Service) WithFestTasksProvider(fn FestTasksProvider) *Service {
	s.tasksProvider = fn
	return s
}

// WithFestJudgingRoundsProvider injects a narrow read callback so the fest-level unified timeline
// includes judging rounds (and participates in venue conflict detection) without importing judging.
func (s *Service) WithFestJudgingRoundsProvider(fn FestJudgingRoundsProvider) *Service {
	s.judgingRoundsProvider = fn
	return s
}

// WithFestHospitalityProvider injects a narrow read callback so the fest-level unified timeline
// includes hospitality guest itinerary items and arrival/departure markers without importing hospitality.
func (s *Service) WithFestHospitalityProvider(fn FestHospitalityProvider) *Service {
	s.hospitalityProvider = fn
	return s
}

// WithFestCheckinGatesProvider injects a narrow read callback so the fest-level unified timeline
// includes check-in gate open/close windows without importing checkins.
func (s *Service) WithFestCheckinGatesProvider(fn FestCheckinGatesProvider) *Service {
	s.checkinGatesProvider = fn
	return s
}

// WithAnnouncementNotifier wires a callback invoked when an event announcement is published
// so all confirmed participants receive a notification without events importing notifications.
func (s *Service) WithAnnouncementNotifier(fn AnnouncementNotifier) *Service {
	s.announcementNotifier = fn
	return s
}

// WithRegistrationStatusNotifier wires a callback invoked when a registration (solo or team)
// is approved, promoted from the waitlist, waitlisted, or rejected.
func (s *Service) WithRegistrationStatusNotifier(fn RegistrationStatusNotifier) *Service {
	s.regStatusNotifier = fn
	return s
}

// WithEventAccessNotifier wires a callback invoked when users are added to an event's allowlist.
func (s *Service) WithEventAccessNotifier(fn EventAccessNotifier) *Service {
	s.eventAccessNotifier = fn
	return s
}

// WithApprovalNotifier wires a callback invoked when an event item enters the approval queue.
func (s *Service) WithApprovalNotifier(fn ApprovalNotifier) *Service {
	s.approvalNotifier = fn
	return s
}

func (s *Service) CreateEvent(ctx context.Context, festSlug, userID string, req CreateEventRequest) (*Event, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsCreate)
	if err != nil {
		return nil, mapFestErr(err)
	}

	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 200 {
		return nil, ErrInvalidEventName
	}
	if err := validateEventTimes(fest, req.StartTime, req.EndTime); err != nil {
		return nil, err
	}
	if err := validateRegConfig(req.RegStart, req.RegEnd, req.EndTime, req.MaxCapacity, req.Preferences); err != nil {
		return nil, err
	}

	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = StatusDraft
	}
	if status != StatusDraft && status != StatusPublished && status != StatusArchived {
		return nil, ErrInvalidStatus
	}

	visibility := strings.ToLower(strings.TrimSpace(req.Visibility))
	if visibility == "" {
		visibility = VisibilityPublic
	}
	if visibility != VisibilityPublic && visibility != VisibilityRestricted {
		return nil, ErrInvalidVisibility
	}

	mode := strings.ToLower(strings.TrimSpace(req.ParticipationMode))
	if mode == "" {
		mode = ParticipationSolo
	}
	if mode != ParticipationSolo && mode != ParticipationTeam {
		return nil, ErrInvalidParticipation
	}

	canFormTeams := false
	if req.CanFormTeams != nil {
		canFormTeams = *req.CanFormTeams
	} else if mode == ParticipationTeam {
		canFormTeams = true
	}
	if mode == ParticipationSolo && canFormTeams {
		return nil, ErrSoloCannotFormTeams
	}

	minSize := 1
	maxSize := 1
	if mode == ParticipationTeam {
		if req.MinTeamSize != nil {
			minSize = *req.MinTeamSize
		}
		if req.MaxTeamSize != nil {
			maxSize = *req.MaxTeamSize
		} else {
			maxSize = max(minSize, 4)
		}
	}
	if minSize < 1 || maxSize < minSize {
		return nil, ErrInvalidTeamSizes
	}

	allowedEmails, err := validateEmails(req.AllowedEmails)
	if err != nil {
		return nil, err
	}

	var departmentID *string
	if req.DepartmentID != nil && strings.TrimSpace(*req.DepartmentID) != "" {
		did := strings.TrimSpace(*req.DepartmentID)
		ok, err := s.repo.ValidateDepartmentInFest(ctx, fest.ID, did)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("department not found in fest")
		}
		departmentID = &did
	}

	eventID := uuid.NewString()
	ev := Event{
		ID:                   eventID,
		FestID:               fest.ID,
		Name:                 name,
		Description:          req.Description,
		EligibilityRules:     strings.TrimSpace(req.EligibilityRules),
		DepartmentID:         departmentID,
		Venue:                strings.TrimSpace(req.Venue),
		StartTime:            req.StartTime,
		EndTime:              req.EndTime,
		RegStart:             req.RegStart,
		RegEnd:               req.RegEnd,
		MaxCapacity:          req.MaxCapacity,
		WaitlistEnabled:      req.WaitlistEnabled,
		FirstPrize:           normalizeOptionalPrize(req.FirstPrize),
		SecondPrize:          normalizeOptionalPrize(req.SecondPrize),
		ThirdPrize:           normalizeOptionalPrize(req.ThirdPrize),
		TimelinePublic:       req.TimelinePublic,
		Status:               status,
		Visibility:           visibility,
		ParticipationMode:    mode,
		CanFormTeams:         canFormTeams,
		MinTeamSize:          minSize,
		MaxTeamSize:          maxSize,
		TeamsRequireApproval: req.TeamsRequireApproval,
		AllowMultipleTeams:   req.AllowMultipleTeams,
		CreatedBy:            userID,
	}

	if req.Slug != nil && strings.TrimSpace(*req.Slug) != "" {
		slug := fests.NormalizeSlug(*req.Slug)
		if err := fests.ValidateSlug(slug); err != nil {
			return nil, err
		}
		ev.Slug = slug
		created, err := s.repo.CreateEvent(ctx, fest, ev, req.Preferences, req.POCMemberIDs, req.SponsorIDs, allowedEmails, req.AllowedRoleIDs)
		if err != nil {
			return nil, err
		}
		if req.CreateChatChannel {
			_ = s.repo.EnsureEventChatChannel(ctx, fest.ID, created.ID, created.Slug, created.Name, userID)
		}
		return created, nil
	}

	base := fests.Slugify(name)
	candidates := []string{
		base,
		fests.AppendUUIDChunk(base, eventID, 4),
		fests.AppendUUIDChunk(base, eventID, 8),
		fests.AppendUUIDChunk(base, eventID, 12),
		fests.AppendUUIDChunk(base, uuid.NewString(), 12),
	}
	var lastErr error
	for _, cand := range candidates {
		ev.Slug = cand
		created, err := s.repo.CreateEvent(ctx, fest, ev, req.Preferences, req.POCMemberIDs, req.SponsorIDs, allowedEmails, req.AllowedRoleIDs)
		if err == nil {
			if req.CreateChatChannel {
				_ = s.repo.EnsureEventChatChannel(ctx, fest.ID, created.ID, created.Slug, created.Name, userID)
			}
			return created, nil
		}
		if !errors.Is(err, ErrEventSlugTaken) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

func (s *Service) ListEvents(ctx context.Context, festSlug, userID, userEmail, statusFilter string, limit, offset int) ([]Event, int, int, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, 0, 0, mapFestErr(err)
	}
	if access == nil || !fests.CanViewFest(fest, access) {
		return nil, 0, 0, ErrForbidden
	}
	canReadAll := access.HasPermission(fests.PermFestEventsRead)
	limit, offset = clampPage(limit, offset)
	items, err := s.repo.ListEvents(ctx, fest.ID, strings.ToLower(strings.TrimSpace(statusFilter)), canReadAll, userID, userEmail, limit, offset)
	return items, limit, offset, err
}

func (s *Service) GetEvent(ctx context.Context, festSlug, eventSlug, userID, userEmail string) (*Event, error) {
	fest, access, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	_ = fest
	_ = access
	return ev, nil
}

func (s *Service) UpdateEvent(ctx context.Context, festSlug, eventSlug, userID string, req UpdateEventRequest) (*Event, error) {
	fest, existing, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}

	_, _, festPermErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsUpdate)
	hasFestEventsUpdate := festPermErr == nil

	// Event-only organisers cannot edit published, completed, cancelled, or archived events without fest.events.update
	// (prevents post-approval tampering with visibility/content/capacity and unilateral unarchiving).
	if !hasFestEventsUpdate && (existing.Status == StatusPublished || existing.Status == StatusCompleted || existing.Status == StatusCancelled || existing.Status == StatusArchived) {
		return nil, ErrForbidden
	}

	updated := *existing
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 2 || len(trimmed) > 200 {
			return nil, ErrInvalidEventName
		}
		updated.Name = trimmed
	}
	if req.Slug != nil {
		norm := fests.NormalizeSlug(*req.Slug)
		if err := fests.ValidateSlug(norm); err != nil {
			return nil, err
		}
		updated.Slug = norm
	}
	if req.Description != nil {
		updated.Description = *req.Description
	}
	if req.EligibilityRules != nil {
		updated.EligibilityRules = strings.TrimSpace(*req.EligibilityRules)
	}
	if req.HasDepartment {
		if req.DepartmentID == nil || strings.TrimSpace(*req.DepartmentID) == "" {
			updated.DepartmentID = nil
		} else {
			did := strings.TrimSpace(*req.DepartmentID)
			ok, err := s.repo.ValidateDepartmentInFest(ctx, fest.ID, did)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("department not found in fest")
			}
			updated.DepartmentID = &did
		}
	}
	if req.Venue != nil {
		updated.Venue = strings.TrimSpace(*req.Venue)
	}
	if req.StartTime != nil {
		updated.StartTime = *req.StartTime
	}
	if req.EndTime != nil {
		updated.EndTime = *req.EndTime
	}
	if err := validateEventTimes(fest, updated.StartTime, updated.EndTime); err != nil {
		return nil, err
	}
	if req.HasRegStart {
		updated.RegStart = req.RegStart
	}
	if req.HasRegEnd {
		updated.RegEnd = req.RegEnd
	}
	if req.HasMaxCapacity {
		updated.MaxCapacity = req.MaxCapacity
	}
	if req.WaitlistEnabled != nil {
		updated.WaitlistEnabled = *req.WaitlistEnabled
	}
	if req.HasFirstPrize {
		updated.FirstPrize = normalizeOptionalPrize(req.FirstPrize)
	}
	if req.HasSecondPrize {
		updated.SecondPrize = normalizeOptionalPrize(req.SecondPrize)
	}
	if req.HasThirdPrize {
		updated.ThirdPrize = normalizeOptionalPrize(req.ThirdPrize)
	}
	if req.TimelinePublic != nil {
		updated.TimelinePublic = *req.TimelinePublic
	}
	if err := validateRegConfig(updated.RegStart, updated.RegEnd, updated.EndTime, updated.MaxCapacity, req.Preferences); err != nil {
		return nil, err
	}
	var enteredPendingApproval bool
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if st == StatusCancelled || st == StatusCompleted {
			// Cancel and complete must use dedicated owner-only endpoints so cross-module propagation runs.
			if st != existing.Status {
				return nil, ErrInvalidEventTransition
			}
		} else if st != StatusDraft && st != StatusPendingApproval && st != StatusPublished && st != StatusArchived {
			return nil, ErrInvalidStatus
		}
		if (existing.Status == StatusCancelled || existing.Status == StatusCompleted ||
			existing.CancelledAt != nil || existing.CompletedAt != nil) &&
			st != existing.Status && st != StatusArchived {
			// Cancelled and completed events cannot be reopened (even via archived); they may only transition to archived (V2-HIGH-07).
			return nil, ErrInvalidEventTransition
		}
		if !hasFestEventsUpdate {
			// Event-only organisers cannot archive, unarchive, or change status away from approved/live.
			// Requests to publish a draft are routed to pending_approval.
			if st == StatusPublished {
				st = StatusPendingApproval
			}
			if st != existing.Status && !(existing.Status == StatusDraft && st == StatusPendingApproval) {
				return nil, ErrForbidden
			}
		}
		if existing.Status == StatusDraft && st == StatusPendingApproval {
			enteredPendingApproval = true
		}
		updated.Status = st
	}
	if req.Visibility != nil {
		vis := strings.ToLower(strings.TrimSpace(*req.Visibility))
		if vis != VisibilityPublic && vis != VisibilityRestricted {
			return nil, ErrInvalidVisibility
		}
		updated.Visibility = vis
	}
	if req.ParticipationMode != nil {
		pm := strings.ToLower(strings.TrimSpace(*req.ParticipationMode))
		if pm != ParticipationSolo && pm != ParticipationTeam {
			return nil, ErrInvalidParticipation
		}
		updated.ParticipationMode = pm
		if pm == ParticipationSolo {
			updated.CanFormTeams = false
			updated.MinTeamSize = 1
			updated.MaxTeamSize = 1
		}
	}
	if req.CanFormTeams != nil {
		updated.CanFormTeams = *req.CanFormTeams
	}
	if updated.ParticipationMode == ParticipationSolo && updated.CanFormTeams {
		return nil, ErrSoloCannotFormTeams
	}
	if req.MinTeamSize != nil {
		updated.MinTeamSize = *req.MinTeamSize
	}
	if req.MaxTeamSize != nil {
		updated.MaxTeamSize = *req.MaxTeamSize
	}
	if updated.MinTeamSize < 1 || updated.MaxTeamSize < updated.MinTeamSize {
		return nil, ErrInvalidTeamSizes
	}
	if existing.ParticipationMode != updated.ParticipationMode ||
		existing.MinTeamSize != updated.MinTeamSize ||
		existing.MaxTeamSize != updated.MaxTeamSize {
		if err := s.repo.ValidateEventTeamConfigChange(ctx, existing.ID, existing.ParticipationMode, updated.ParticipationMode, updated.MinTeamSize, updated.MaxTeamSize); err != nil {
			return nil, err
		}
	}
	if req.TeamsRequireApproval != nil {
		updated.TeamsRequireApproval = *req.TeamsRequireApproval
	}
	if req.AllowMultipleTeams != nil {
		updated.AllowMultipleTeams = *req.AllowMultipleTeams
	}

	var allowedEmails []string
	if req.HasAllowedEmails {
		allowedEmails, err = validateEmails(req.AllowedEmails)
		if err != nil {
			return nil, err
		}
	}

	saved, archivedChannelIDs, err := s.repo.UpdateEvent(
		ctx, fest, updated, req.Preferences,
		req.HasPOCs, req.POCMemberIDs,
		req.HasSponsors, req.SponsorIDs,
		req.HasAllowedEmails, allowedEmails,
		req.HasAllowedRoles, req.AllowedRoleIDs,
	)
	if err != nil {
		return nil, err
	}
	if s.onChannelArchived != nil {
		for _, chID := range archivedChannelIDs {
			s.onChannelArchived(ctx, chID)
		}
	}
	if enteredPendingApproval && s.approvalNotifier != nil {
		s.approvalNotifier(ctx, fest, saved, "event_publish", saved.ID, saved.Name, userID)
	}
	return saved, nil
}

func (s *Service) DeleteEvent(ctx context.Context, festSlug, eventSlug, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestEventsDelete)
	if err != nil {
		return mapFestErr(err)
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), false)
	if err != nil {
		return err
	}
	affectedUserIDs, deletedChannelIDs, err := s.repo.DeleteEvent(ctx, fest, ev)
	if err != nil {
		return err
	}
	if s.onChannelArchived != nil {
		for _, chID := range deletedChannelIDs {
			s.onChannelArchived(ctx, chID)
		}
	}
	if s.onAccessChanged != nil {
		for _, uid := range affectedUserIDs {
			s.onAccessChanged(ctx, ev.ID, uid)
		}
	}
	return nil
}

func (s *Service) QueueBannerUpload(ctx context.Context, festSlug, eventSlug, userID string, rawBytes []byte) (*BannerUploadResponse, error) {
	if s.store == nil {
		return nil, ErrMediaNotConfigured
	}
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}

	jobID := uuid.NewString()
	rawKey := fmt.Sprintf("tmp/fests/%s/events/%s/%s", fest.ID, ev.ID, jobID)
	if err := media.ValidateAndStageImage(ctx, s.store, rawKey, rawBytes); err != nil {
		return nil, err
	}

	prevKey := ""
	if ev.BannerKey != nil {
		prevKey = *ev.BannerKey
	}
	job := media.FestLogoJob{
		JobID:           jobID,
		Kind:            media.KindEventBanner,
		FestID:          fest.ID,
		EntityID:        ev.ID,
		RawKey:          rawKey,
		PreviousLogoKey: prevKey,
	}
	if err := s.repo.EnqueueBannerJob(ctx, fest, ev, job); err != nil {
		_ = s.store.Delete(ctx, rawKey)
		return nil, err
	}
	return &BannerUploadResponse{JobID: jobID, Status: BannerStatusProcessing}, nil
}

func (s *Service) ClaimPendingAllowlist(ctx context.Context, userID, email string) error {
	_, err := s.repo.ClaimPendingAllowlist(ctx, userID, email)
	return err
}

func (s *Service) resolveEventForViewer(ctx context.Context, festSlug, eventSlug, userID, userEmail string) (*fests.Fest, *fests.MemberAccess, *Event, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, nil, ErrForbidden
	}

	canReadAll := access.HasPermission(fests.PermFestEventsRead) && fests.CanViewFest(fest, access)
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, fests.NormalizeSlug(eventSlug), canReadAll)
	if err != nil {
		return nil, nil, nil, err
	}
	if canReadAll {
		return fest, access, ev, nil
	}

	// Event organisers always have full visibility into their own event (including draft/archived/restricted & allowlist).
	if isEvOrg, err := s.repo.IsEventOrganiser(ctx, fest.ID, ev.ID, userID); err != nil {
		return nil, nil, nil, err
	} else if isEvOrg {
		fullEv, err := s.repo.GetEventBySlug(ctx, fest.ID, ev.Slug, true)
		if err != nil {
			return nil, nil, nil, err
		}
		return fest, access, fullEv, nil
	}

	if !fests.CanViewFest(fest, access) {
		return nil, nil, nil, ErrForbidden
	}
	if ev.Status != StatusPublished {
		return nil, nil, nil, ErrEventNotFound
	}
	if ev.Visibility == VisibilityRestricted {
		allowed, err := s.repo.IsUserAllowedForRestrictedEvent(ctx, fest.ID, ev.ID, userID, userEmail)
		if err != nil {
			return nil, nil, nil, err
		}
		if !allowed {
			return nil, nil, nil, ErrForbidden
		}
	}
	return fest, access, ev, nil
}

// CanUserViewEvent reports whether userID is authorized to view eventID under the
// same rules as HTTP event reads (fest visibility, event status, organiser bypass,
// and restricted event allowlist/role access).
func (s *Service) CanUserViewEvent(ctx context.Context, eventID, userID string) (bool, error) {
	festSlug, eventSlug, userEmail, found, err := s.repo.GetEventViewerLookup(ctx, eventID, userID)
	if err != nil {
		return false, err
	}
	if !found {
		return false, nil
	}
	_, _, _, err = s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		if errors.Is(err, ErrForbidden) || errors.Is(err, ErrEventNotFound) || errors.Is(err, fests.ErrFestNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func validateRegConfig(regStart, regEnd *time.Time, eventEnd time.Time, maxCap *int, prefs *EventPreferencesRequest) error {
	if maxCap != nil && *maxCap < 1 {
		return ErrInvalidMaxCapacity
	}
	if regStart != nil && regEnd != nil && regEnd.Before(*regStart) {
		return ErrInvalidRegWindow
	}
	if regEnd != nil && regEnd.After(eventEnd) {
		return ErrInvalidRegWindow
	}
	if prefs != nil && prefs.WaitlistPromotionMode != nil {
		m := strings.ToLower(strings.TrimSpace(*prefs.WaitlistPromotionMode))
		if m != WaitlistPromoteManual && m != WaitlistPromoteAutoFIFO {
			return ErrInvalidWaitlistMode
		}
		*prefs.WaitlistPromotionMode = m
	}
	return nil
}

func validateEventTimes(fest *fests.Fest, start, end time.Time) error {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return ErrInvalidEventTimes
	}
	if fest.StartDate != nil && start.Before(*fest.StartDate) {
		return ErrOutsideFestDates
	}
	if fest.EndDate != nil && end.After(*fest.EndDate) {
		return ErrOutsideFestDates
	}
	return nil
}

func validateEmails(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	for _, em := range raw {
		trimmed := strings.TrimSpace(em)
		if trimmed == "" {
			continue
		}
		parsed, err := mail.ParseAddress(trimmed)
		if err != nil || parsed.Address == "" {
			return nil, ErrInvalidAllowedEmail
		}
		out = append(out, strings.ToLower(strings.TrimSpace(parsed.Address)))
	}
	return dedupeStrings(out), nil
}

func mapFestErr(err error) error {
	if errors.Is(err, fests.ErrForbidden) {
		return ErrForbidden
	}
	return err
}
