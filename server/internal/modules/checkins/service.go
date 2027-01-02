package checkins

import (
	"context"
	"crypto/hmac"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/ratelimit"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// FestMemberIDReader resolves a user's fest_members.id via the fests owner seam.
type FestMemberIDReader func(ctx context.Context, festID, userID string) (string, error)

// EventTeamRosterReader resolves a user's team and full roster via the events owner seam.
type EventTeamRosterReader func(ctx context.Context, festID, eventID, userID string) (teamID, teamName string, memberUserIDs []string, found bool, err error)

// EventTeamsReader lists all teams and their member user IDs for a fest-scoped event via the events owner seam.
type EventTeamsReader func(ctx context.Context, festID, eventID string) ([]EventTeamRoster, error)

// EventOwnershipChecker reports whether eventID belongs to festID.
type EventOwnershipChecker func(ctx context.Context, festID, eventID string) (bool, error)

// EventTeamRoster is the narrow team + members snapshot used by check-in gate analytics.
type EventTeamRoster struct {
	TeamID        string
	TeamName      string
	MemberUserIDs []string
}

type Service struct {
	repo            *Repository
	festsSvc        *fests.Service
	signer          *TicketSigner
	auditor         pkgAudit.Recorder
	memberIDReader  FestMemberIDReader
	teamRosterFn    EventTeamRosterReader
	eventTeamsFn    EventTeamsReader
	eventBelongsFn  EventOwnershipChecker
	limiter         *ratelimit.Limiter
}

func NewService(repo *Repository, festsSvc *fests.Service, signer *TicketSigner) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
		signer:   signer,
	}
}

func (s *Service) WithMemberIDReader(fn FestMemberIDReader) *Service {
	s.memberIDReader = fn
	return s
}

func (s *Service) WithEventTeamReaders(findFn EventTeamRosterReader, listFn EventTeamsReader) *Service {
	s.teamRosterFn = findFn
	s.eventTeamsFn = listFn
	return s
}

func (s *Service) WithEventOwnershipChecker(fn EventOwnershipChecker) *Service {
	s.eventBelongsFn = fn
	return s
}

func (s *Service) WithRateLimiter(l *ratelimit.Limiter) *Service {
	s.limiter = l
	return s
}

func (s *Service) validateGateEventInFest(ctx context.Context, festID string, eventID *string) error {
	if eventID == nil || strings.TrimSpace(*eventID) == "" {
		return nil
	}
	if s.eventBelongsFn == nil {
		return ErrTeamEventRequired
	}
	ok, err := s.eventBelongsFn(ctx, festID, strings.TrimSpace(*eventID))
	if err != nil || !ok {
		return ErrForbidden
	}
	return nil
}

func (s *Service) ReverseRecord(ctx context.Context, festSlug, recordID, actorID, reason string) error {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, actorID)
	if err != nil {
		return err
	}
	if access == nil {
		return ErrForbidden
	}
	canManage := access.HasPermission(fests.PermFestCheckinsManage)
	canScan := access.HasPermission(fests.PermFestCheckinsScan)
	if !canManage && !canScan {
		return ErrForbidden
	}
	if err := s.repo.ReverseRecord(ctx, fest.ID, recordID, actorID, canManage, reason); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionCheckinRecordReversed, pkgAudit.TargetCheckinRecord, recordID,
		fmt.Sprintf("Reversed check-in record %s", recordID),
		map[string]any{"record_id": recordID, "reason": strings.TrimSpace(reason)},
	)
	return nil
}

func (s *Service) getMemberID(ctx context.Context, festID, userID string) (string, error) {
	if s.memberIDReader != nil {
		return s.memberIDReader(ctx, festID, userID)
	}
	return s.repo.GetMemberID(ctx, festID, userID)
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	if s.repo != nil {
		s.repo.WithAuditor(rec)
	}
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetType pkgAudit.TargetType, targetID, desc string, details map[string]any) {
	pkgAudit.Emit(ctx, s.auditor, festID, actorID, action, targetType, targetID, desc, pkgAudit.ModuleMutationMetadata{
		FestID:   festID,
		Module:   "checkins",
		EntityID: targetID,
		Details:  details,
	})
}

func (s *Service) GetMyTicket(ctx context.Context, festSlug, userID string) (*TicketResponse, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil || !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	memberID, err := s.getMemberID(ctx, fest.ID, userID)
	if err != nil {
		return nil, err
	}
	token, err := s.signer.Issue(fest.ID, userID, memberID)
	if err != nil {
		return nil, err
	}
	return &TicketResponse{
		FestID:   fest.ID,
		FestSlug: fest.Slug,
		UserID:   userID,
		MemberID: memberID,
		Ticket:   token,
	}, nil
}

// --- Gate Management ---

func (s *Service) ListGates(ctx context.Context, festSlug, userID string) ([]Gate, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsScan)
	if err != nil {
		return nil, err
	}
	return s.repo.ListGates(ctx, fest.ID)
}

func (s *Service) ListAvailableSelfCheckinGates(ctx context.Context, festSlug, userID string) ([]AvailableGate, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil || (!access.IsOwner && access.MemberID == "") {
		return nil, ErrForbidden
	}
	return s.repo.ListAvailableSelfCheckinGates(ctx, fest.ID, userID)
}

func (s *Service) CreateGate(ctx context.Context, festSlug, userID string, req CreateGateRequest) (*Gate, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidGateName
	}
	scanMode := strings.ToLower(strings.TrimSpace(req.ScanMode))
	if scanMode == "" {
		scanMode = ScanModeIndividual
	}
	if scanMode != ScanModeIndividual && scanMode != ScanModeTeamLeader {
		return nil, ErrInvalidScanMode
	}
	if scanMode == ScanModeTeamLeader && (req.EventID == nil || strings.TrimSpace(*req.EventID) == "") {
		return nil, ErrTeamEventRequired
	}
	codeMode := strings.ToLower(strings.TrimSpace(req.CodeMode))
	if codeMode == "" {
		codeMode = CodeModeStatic
	}
	if codeMode != CodeModeStatic && codeMode != CodeModeRotating {
		return nil, ErrInvalidCodeMode
	}
	rotationSecs := req.CodeRotationSeconds
	if rotationSecs < 30 || rotationSecs > 3600 {
		rotationSecs = 120
	}
	if req.RequiresGateID != nil && *req.RequiresGateID != "" {
		if _, err := s.repo.GetGateByID(ctx, fest.ID, *req.RequiresGateID); err != nil {
			return nil, err
		}
	}
	if err := s.validateGateEventInFest(ctx, fest.ID, req.EventID); err != nil {
		return nil, err
	}
	if err := s.repo.ValidateOptionalGateLinks(ctx, fest.ID, req.TimelineItemID, req.TaskID); err != nil {
		return nil, err
	}

	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}
	staticCode, err := GenerateStaticCode()
	if err != nil {
		return nil, err
	}
	rotatingSecret, err := GenerateRotatingSecret()
	if err != nil {
		return nil, err
	}
	if req.OpensAt != nil && req.ClosesAt != nil && !req.ClosesAt.After(*req.OpensAt) {
		return nil, ErrInvalidGateWindow
	}
	createdBy := userID

	gate, err := s.repo.CreateGate(ctx, Gate{
		FestID:              fest.ID,
		Name:                name,
		Description:         strings.TrimSpace(req.Description),
		ScanMode:            scanMode,
		RequiresGateID:      req.RequiresGateID,
		EventID:             req.EventID,
		TimelineItemID:      req.TimelineItemID,
		TaskID:              req.TaskID,
		AllowSelfCheckin:    req.AllowSelfCheckin,
		IsActive:            isActive,
		CodeMode:            codeMode,
		StaticCode:          &staticCode,
		RotatingSecret:      &rotatingSecret,
		CodeRotationSeconds: rotationSecs,
		OpensAt:             req.OpensAt,
		ClosesAt:            req.ClosesAt,
		CreatedBy:           &createdBy,
	})
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCheckinGateCreated, pkgAudit.TargetCheckinGate, gate.ID,
			fmt.Sprintf("Created check-in gate %q (mode=%s, self_checkin=%v)", gate.Name, gate.ScanMode, gate.AllowSelfCheckin),
			map[string]any{"name": gate.Name, "scan_mode": gate.ScanMode, "allow_self_checkin": gate.AllowSelfCheckin, "code_mode": gate.CodeMode},
		)
	}
	return gate, err
}

func (s *Service) UpdateGate(ctx context.Context, festSlug, gateID, userID string, req UpdateGateRequest) (*Gate, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, ErrInvalidGateName
		}
		existing.Name = n
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.ScanMode != nil {
		sm := strings.ToLower(strings.TrimSpace(*req.ScanMode))
		if sm != ScanModeIndividual && sm != ScanModeTeamLeader {
			return nil, ErrInvalidScanMode
		}
		existing.ScanMode = sm
	}
	if req.EventID != nil {
		if strings.TrimSpace(*req.EventID) == "" {
			existing.EventID = nil
		} else {
			existing.EventID = req.EventID
		}
	}
	if existing.ScanMode == ScanModeTeamLeader && (existing.EventID == nil || *existing.EventID == "") {
		return nil, ErrTeamEventRequired
	}
	if err := s.validateGateEventInFest(ctx, fest.ID, existing.EventID); err != nil {
		return nil, err
	}
	if req.RequiresGateID != nil {
		if strings.TrimSpace(*req.RequiresGateID) == "" {
			existing.RequiresGateID = nil
		} else {
			cycle, cErr := s.repo.HasPrerequisiteCycle(ctx, fest.ID, existing.ID, *req.RequiresGateID)
			if cErr != nil {
				return nil, cErr
			}
			if cycle {
				return nil, ErrPrerequisiteCycle
			}
			existing.RequiresGateID = req.RequiresGateID
		}
	}
	if req.TimelineItemID != nil {
		if strings.TrimSpace(*req.TimelineItemID) == "" {
			existing.TimelineItemID = nil
		} else {
			existing.TimelineItemID = req.TimelineItemID
		}
	}
	if req.TaskID != nil {
		if strings.TrimSpace(*req.TaskID) == "" {
			existing.TaskID = nil
		} else {
			existing.TaskID = req.TaskID
		}
	}
	if req.AllowSelfCheckin != nil {
		existing.AllowSelfCheckin = *req.AllowSelfCheckin
	}
	if req.IsActive != nil {
		existing.IsActive = *req.IsActive
	}
	if req.CodeMode != nil {
		cm := strings.ToLower(strings.TrimSpace(*req.CodeMode))
		if cm != CodeModeStatic && cm != CodeModeRotating {
			return nil, ErrInvalidCodeMode
		}
		existing.CodeMode = cm
	}
	if req.CodeRotationSeconds != nil && *req.CodeRotationSeconds >= 30 && *req.CodeRotationSeconds <= 3600 {
		existing.CodeRotationSeconds = *req.CodeRotationSeconds
	}
	if req.OpensAt != nil {
		existing.OpensAt = req.OpensAt
	}
	if req.ClosesAt != nil {
		existing.ClosesAt = req.ClosesAt
	}
	if existing.OpensAt != nil && existing.ClosesAt != nil && !existing.ClosesAt.After(*existing.OpensAt) {
		return nil, ErrInvalidGateWindow
	}
	if err := s.repo.ValidateOptionalGateLinks(ctx, fest.ID, existing.TimelineItemID, existing.TaskID); err != nil {
		return nil, err
	}
	updated, err := s.repo.UpdateGate(ctx, *existing)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCheckinGateUpdated, pkgAudit.TargetCheckinGate, updated.ID,
			fmt.Sprintf("Updated check-in gate %q (active=%v, self_checkin=%v)", updated.Name, updated.IsActive, updated.AllowSelfCheckin),
			map[string]any{"name": updated.Name, "is_active": updated.IsActive, "allow_self_checkin": updated.AllowSelfCheckin},
		)
	}
	return updated, err
}

func (s *Service) DeleteGate(ctx context.Context, festSlug, gateID, userID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteGate(ctx, fest.ID, gateID); err != nil {
		return err
	}
	if s.repo == nil || s.repo.auditor == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCheckinGateDeleted, pkgAudit.TargetCheckinGate, gateID,
			fmt.Sprintf("Deleted check-in gate %s", gateID), nil,
		)
	}
	return nil
}

func (s *Service) GetGateCode(ctx context.Context, festSlug, gateID, userID string) (*GateCodeResponse, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsScan)
	if err != nil {
		return nil, err
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	return buildGateCodeResponse(gate, time.Now().UTC()), nil
}

func (s *Service) RegenerateGateCode(ctx context.Context, festSlug, gateID, userID string) (*GateCodeResponse, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	staticCode, err := GenerateStaticCode()
	if err != nil {
		return nil, err
	}
	rotatingSecret, err := GenerateRotatingSecret()
	if err != nil {
		return nil, err
	}
	gate.StaticCode = &staticCode
	gate.RotatingSecret = &rotatingSecret

	updated, err := s.repo.UpdateGate(ctx, *gate)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCheckinGateCodeRegenerated, pkgAudit.TargetCheckinGate, updated.ID,
		fmt.Sprintf("Regenerated self check-in code for gate %q", updated.Name),
		map[string]any{"code_mode": updated.CodeMode},
	)
	return buildGateCodeResponse(updated, time.Now().UTC()), nil
}

func buildGateCodeResponse(gate *Gate, now time.Time) *GateCodeResponse {
	if gate.CodeMode == CodeModeRotating && gate.RotatingSecret != nil {
		code, exp := CurrentRotatingCode(*gate.RotatingSecret, gate.CodeRotationSeconds, now)
		return &GateCodeResponse{
			GateID:    gate.ID,
			CodeMode:  gate.CodeMode,
			Code:      code,
			ExpiresAt: &exp,
		}
	}
	code := ""
	if gate.StaticCode != nil {
		code = *gate.StaticCode
	}
	return &GateCodeResponse{
		GateID:   gate.ID,
		CodeMode: gate.CodeMode,
		Code:     code,
	}
}

// --- Scanning & Self Check-In ---

func (s *Service) ListGateStaff(ctx context.Context, festSlug, gateID, actorID string) ([]GateStaffMember, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, actorID)
	if err != nil {
		return nil, err
	}
	if access == nil || (!access.HasPermission(fests.PermFestCheckinsManage) && !access.HasPermission(fests.PermFestCheckinsScan)) {
		return nil, ErrForbidden
	}
	if _, err := s.repo.GetGateByID(ctx, fest.ID, gateID); err != nil {
		return nil, err
	}
	return s.repo.ListGateStaff(ctx, gateID)
}

func (s *Service) AssignGateStaff(ctx context.Context, festSlug, gateID, targetUserID, actorID string) ([]GateStaffMember, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetGateByID(ctx, fest.ID, gateID); err != nil {
		return nil, err
	}
	if _, err := s.getMemberID(ctx, fest.ID, targetUserID); err != nil {
		return nil, ErrForbidden
	}
	if err := s.repo.AssignGateStaff(ctx, gateID, targetUserID, actorID); err != nil {
		return nil, err
	}
	return s.repo.ListGateStaff(ctx, gateID)
}

func (s *Service) RemoveGateStaff(ctx context.Context, festSlug, gateID, targetUserID, actorID string) error {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, actorID, fests.PermFestCheckinsManage)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetGateByID(ctx, fest.ID, gateID); err != nil {
		return err
	}
	return s.repo.RemoveGateStaff(ctx, gateID, targetUserID)
}

func (s *Service) ScanTicket(ctx context.Context, festSlug, gateID, scannerUserID, rawTicket string) (*ScanResult, error) {
	fest, access, err := s.festsSvc.Authorize(ctx, festSlug, scannerUserID, fests.PermFestCheckinsScan)
	if err != nil {
		return nil, err
	}
	if access == nil || !access.HasPermission(fests.PermFestCheckinsManage) {
		allowed, aErr := s.repo.CanUserScanGate(ctx, gateID, scannerUserID)
		if aErr != nil {
			return nil, aErr
		}
		if !allowed {
			return nil, ErrForbidden
		}
	}
	payload, err := s.signer.Verify(rawTicket)
	if err != nil {
		return nil, err
	}
	if payload.FestID != fest.ID {
		return nil, ErrWrongFestTicket
	}
	// Enforce live fest membership and member_id binding so removed (or removed + re-invited)
	// users cannot reuse a previously captured QR pass.
	liveMemberID, mErr := s.getMemberID(ctx, fest.ID, payload.UserID)
	if mErr != nil || liveMemberID == "" {
		return nil, ErrForbidden
	}
	if payload.MemberID != "" && payload.MemberID != liveMemberID {
		return nil, ErrInvalidTicket
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	if err := checkGateOpen(gate, time.Now().UTC()); err != nil {
		return nil, err
	}
	if gate.EventID != nil && *gate.EventID != "" && gate.ScanMode != ScanModeTeamLeader {
		registered, regErr := s.repo.HasConfirmedEventRegistration(ctx, *gate.EventID, payload.UserID)
		if regErr != nil {
			return nil, regErr
		}
		if !registered {
			return nil, ErrForbidden
		}
	}
	if err := s.checkPrerequisite(ctx, gate, payload.UserID); err != nil {
		return nil, err
	}

	mCopy := liveMemberID
	memberIDPtr := &mCopy
	scannerPtr := scannerUserID

	if gate.ScanMode == ScanModeTeamLeader {
		if gate.EventID == nil || *gate.EventID == "" {
			return nil, ErrTeamEventRequired
		}
		var (
			teamID, teamName string
			memberUserIDs    []string
		)
		if s.teamRosterFn == nil {
			return nil, ErrNotInTeam
		}
		var found bool
		teamID, teamName, memberUserIDs, found, err = s.teamRosterFn(ctx, gate.FestID, *gate.EventID, payload.UserID)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, ErrNotInTeam
		}
		resolved := make([]TeamCheckinMember, 0, len(memberUserIDs))
		for _, uid := range memberUserIDs {
			mID, mErr := s.getMemberID(ctx, fest.ID, uid)
			if mErr != nil || mID == "" {
				continue
			}
			mCopy := mID
			resolved = append(resolved, TeamCheckinMember{UserID: uid, MemberID: &mCopy})
		}
		outcomes, err := s.repo.RecordTeamCheckinTx(ctx, fest.ID, gate, resolved, teamID, scannerUserID, MethodTeamLeader)
		if err != nil {
			return nil, err
		}
		res := &ScanResult{
			GateID:   gate.ID,
			GateName: gate.Name,
			ScanMode: gate.ScanMode,
			Method:   MethodTeamLeader,
			TeamID:   &teamID,
			TeamName: teamName,
			Members:  outcomes,
		}
		for _, outcome := range outcomes {
			if outcome.AlreadyCheckedIn {
				res.AlreadyCheckedIn++
			} else {
				res.NewlyCheckedIn++
			}
		}
		if res.NewlyCheckedIn > 0 {
			if gate.EventID != nil && *gate.EventID != "" {
				_ = s.repo.MarkEventRegistrationAttended(ctx, *gate.EventID, payload.UserID, &teamID)
			}
			s.recordAudit(ctx, fest.ID, scannerUserID, pkgAudit.ActionCheckinTicketScanned, pkgAudit.TargetCheckinRecord, gate.ID,
				fmt.Sprintf("Scanned team %q at gate %q (%d newly checked in)", teamName, gate.Name, res.NewlyCheckedIn),
				map[string]any{"gate_id": gate.ID, "team_id": teamID, "newly_checked_in": res.NewlyCheckedIn, "method": MethodTeamLeader},
			)
		}
		return res, nil
	}

	outcome, err := s.repo.RecordSingleCheckin(ctx, fest.ID, gate.ID, payload.UserID, memberIDPtr, nil, &scannerPtr, MethodScan)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{
		GateID:   gate.ID,
		GateName: gate.Name,
		ScanMode: gate.ScanMode,
		Method:   MethodScan,
		Members:  []ScanMemberOutcome{*outcome},
	}
	if outcome.AlreadyCheckedIn {
		res.AlreadyCheckedIn = 1
	} else {
		res.NewlyCheckedIn = 1
		if gate.EventID != nil && *gate.EventID != "" {
			_ = s.repo.MarkEventRegistrationAttended(ctx, *gate.EventID, payload.UserID, nil)
		}
		s.recordAudit(ctx, fest.ID, scannerUserID, pkgAudit.ActionCheckinTicketScanned, pkgAudit.TargetCheckinRecord, gate.ID,
			fmt.Sprintf("Scanned user %s at gate %q", payload.UserID, gate.Name),
			map[string]any{"gate_id": gate.ID, "target_user_id": payload.UserID, "method": MethodScan},
		)
	}
	return res, nil
}

func (s *Service) SelfCheckin(ctx context.Context, festSlug, userID, gateID, suppliedCode string) (*ScanResult, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil || (!access.IsOwner && access.MemberID == "") {
		return nil, ErrForbidden
	}
	if s.limiter != nil {
		key := fmt.Sprintf("checkin:self:%s:%s:%s", fest.ID, gateID, userID)
		if res := s.limiter.AllowOrLocal(ctx, key, 10, time.Minute); !res.Allowed {
			return nil, ErrTooManyAttempts
		}
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	if gate.EventID != nil && *gate.EventID != "" &&
		!access.HasPermission(fests.PermFestCheckinsScan) && !access.HasPermission(fests.PermFestCheckinsManage) {
		registered, regErr := s.repo.HasConfirmedEventRegistration(ctx, *gate.EventID, userID)
		if regErr != nil {
			return nil, regErr
		}
		if !registered {
			return nil, ErrForbidden
		}
	}
	if !gate.AllowSelfCheckin {
		return nil, ErrSelfCheckinOff
	}
	now := time.Now().UTC()
	if err := checkGateOpen(gate, now); err != nil {
		return nil, err
	}
	if !verifyGateCode(gate, suppliedCode, now) {
		return nil, ErrInvalidGateCode
	}
	if err := s.checkPrerequisite(ctx, gate, userID); err != nil {
		return nil, err
	}

	var memberIDPtr *string
	if mID, mErr := s.getMemberID(ctx, fest.ID, userID); mErr == nil {
		mCopy := mID
		memberIDPtr = &mCopy
	}
	outcome, err := s.repo.RecordSingleCheckin(ctx, fest.ID, gate.ID, userID, memberIDPtr, nil, nil, MethodSelfCode)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{
		GateID:   gate.ID,
		GateName: gate.Name,
		ScanMode: gate.ScanMode,
		Method:   MethodSelfCode,
		Members:  []ScanMemberOutcome{*outcome},
	}
	if outcome.AlreadyCheckedIn {
		res.AlreadyCheckedIn = 1
	} else {
		res.NewlyCheckedIn = 1
		if gate.EventID != nil && *gate.EventID != "" {
			_ = s.repo.MarkEventRegistrationAttended(ctx, *gate.EventID, userID, nil)
		}
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionCheckinSelfCheckedIn, pkgAudit.TargetCheckinRecord, gate.ID,
			fmt.Sprintf("User %s self checked in at gate %q", userID, gate.Name),
			map[string]any{"gate_id": gate.ID, "method": MethodSelfCode},
		)
	}
	return res, nil
}

func checkGateOpen(gate *Gate, now time.Time) error {
	if !gate.IsActive {
		return ErrGateInactive
	}
	if gate.OpensAt != nil && now.Before(*gate.OpensAt) {
		return ErrGateClosed
	}
	if gate.ClosesAt != nil && now.After(*gate.ClosesAt) {
		return ErrGateClosed
	}
	return nil
}

func verifyGateCode(gate *Gate, supplied string, now time.Time) bool {
	if gate.CodeMode == CodeModeRotating {
		if gate.RotatingSecret == nil {
			return false
		}
		return VerifyRotatingCode(*gate.RotatingSecret, gate.CodeRotationSeconds, supplied, now)
	}
	if gate.StaticCode == nil || *gate.StaticCode == "" {
		return false
	}
	got := strings.ToUpper(strings.TrimSpace(supplied))
	want := strings.ToUpper(strings.TrimSpace(*gate.StaticCode))
	return got != "" && hmac.Equal([]byte(got), []byte(want))
}

func (s *Service) checkPrerequisite(ctx context.Context, gate *Gate, userID string) error {
	if gate.RequiresGateID == nil || *gate.RequiresGateID == "" {
		return nil
	}
	ok, err := s.repo.HasCheckedIn(ctx, *gate.RequiresGateID, userID)
	if err != nil {
		return err
	}
	if !ok {
		return &PrerequisiteNotMetError{
			RequiredGateID:   *gate.RequiresGateID,
			RequiredGateName: gate.RequiresGateName,
		}
	}
	return nil
}

// --- Analytics & Records ---

func (s *Service) ListRecords(ctx context.Context, festSlug, gateID, userID, search string, limit, offset int) ([]Record, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsScan)
	if err != nil {
		return nil, err
	}
	return s.repo.ListRecords(ctx, fest.ID, gateID, search, limit, offset)
}

func (s *Service) FestAnalytics(ctx context.Context, festSlug, userID string) (*FestCheckinAnalytics, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	return s.repo.GetFestAnalytics(ctx, fest.ID)
}

func (s *Service) GateAnalytics(ctx context.Context, festSlug, gateID, userID string) (*GateAnalytics, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, err
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, err
	}
	if s.eventTeamsFn != nil && gate.EventID != nil && *gate.EventID != "" {
		rosters, rErr := s.eventTeamsFn(ctx, gate.FestID, *gate.EventID)
		if rErr != nil {
			return nil, rErr
		}
		return s.repo.GetGateAnalyticsWithRosters(ctx, gate, rosters)
	}
	return s.repo.GetGateAnalytics(ctx, gate)
}

func (s *Service) OpenGateCSVExport(ctx context.Context, festSlug, gateID, userID string) (*Gate, *ExportCursor, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, nil, err
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, nil, err
	}
	cur, err := s.repo.OpenRecordsExport(ctx, fest.ID, gateID)
	if err != nil {
		return nil, nil, err
	}
	return gate, cur, nil
}

func (s *Service) ExportGateCSVRecords(ctx context.Context, festSlug, gateID, userID string) (*Gate, []Record, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestCheckinsManage)
	if err != nil {
		return nil, nil, err
	}
	gate, err := s.repo.GetGateByID(ctx, fest.ID, gateID)
	if err != nil {
		return nil, nil, err
	}
	recs, err := s.repo.ListRecordsForExport(ctx, fest.ID, gateID)
	if err != nil {
		return nil, nil, err
	}
	return gate, recs, nil
}
