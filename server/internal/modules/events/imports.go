package events

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

const (
	maxImportCSVBytes = 5 << 20 // 5 MiB
	maxImportRows     = 2000
)

var (
	ErrInvalidImportPayload = errors.New("invalid import payload or CSV format")
)

// --- DTOs ---

type MissingFestMember struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type ImportTeamMemberInput struct {
	Email    string `json:"email"`
	Name     string `json:"name,omitempty"`
	IsLeader bool   `json:"is_leader,omitempty"`
}

type ImportTeamInput struct {
	TeamName string                  `json:"team_name"`
	Members  []ImportTeamMemberInput `json:"members"`
}

type ImportTeamsRequest struct {
	AutoRegister     *bool             `json:"auto_register,omitempty"`
	ConfirmAddToFest bool              `json:"confirm_add_to_fest,omitempty"`
	Teams            []ImportTeamInput `json:"teams"`
}

type ImportTeamResult struct {
	TeamName       string `json:"team_name"`
	Status         string `json:"status"` // "created", "skipped", "error"
	TeamID         string `json:"team_id,omitempty"`
	JoinCode       string `json:"join_code,omitempty"`
	RegistrationID string `json:"registration_id,omitempty"`
	MemberCount    int    `json:"member_count,omitempty"`
	PendingCount   int    `json:"pending_count,omitempty"`
	Error          string `json:"error,omitempty"`
}

type ImportTeamsResponse struct {
	RequiresConfirmation bool                `json:"requires_confirmation,omitempty"`
	Warning              string              `json:"warning,omitempty"`
	MissingFestMembers   []MissingFestMember `json:"missing_fest_members,omitempty"`
	CreatedCount         int                 `json:"created_count"`
	SkippedCount         int                 `json:"skipped_count"`
	ErrorCount           int                 `json:"error_count"`
	Results              []ImportTeamResult  `json:"results"`
}

type ImportSoloParticipantInput struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type ImportSoloRegistrationsRequest struct {
	ConfirmAddToFest bool                         `json:"confirm_add_to_fest,omitempty"`
	Participants     []ImportSoloParticipantInput `json:"participants"`
}

type ImportSoloResult struct {
	Email          string `json:"email"`
	Status         string `json:"status"` // "created", "skipped", "error"
	RegistrationID string `json:"registration_id,omitempty"`
	Pending        bool   `json:"pending,omitempty"`
	Error          string `json:"error,omitempty"`
}

type ImportSoloRegistrationsResponse struct {
	RequiresConfirmation bool                `json:"requires_confirmation,omitempty"`
	Warning              string              `json:"warning,omitempty"`
	MissingFestMembers   []MissingFestMember `json:"missing_fest_members,omitempty"`
	CreatedCount         int                 `json:"created_count"`
	SkippedCount         int                 `json:"skipped_count"`
	ErrorCount           int                 `json:"error_count"`
	Results              []ImportSoloResult  `json:"results"`
}

// --- Repository ---

// findMissingFestMembers returns the subset of candidates whose normalized email is not yet in fest_members.
func (r *Repository) findMissingFestMembers(ctx context.Context, festID string, candidates []MissingFestMember) ([]MissingFestMember, error) {
	seen := make(map[string]MissingFestMember, len(candidates))
	order := make([]string, 0, len(candidates))
	for _, c := range candidates {
		email, err := normalizeImportEmail(c.Email)
		if err != nil {
			continue
		}
		if _, exists := seen[email]; !exists {
			seen[email] = MissingFestMember{Email: email, Name: strings.TrimSpace(c.Name)}
			order = append(order, email)
		} else if seen[email].Name == "" && strings.TrimSpace(c.Name) != "" {
			seen[email] = MissingFestMember{Email: email, Name: strings.TrimSpace(c.Name)}
		}
	}
	if len(order) == 0 {
		return nil, nil
	}

	rows, err := r.db.Query(ctx, `
		SELECT LOWER(COALESCE(u.email, fm.email))
		FROM fest_members fm
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.fest_id = $1
		  AND LOWER(COALESCE(u.email, fm.email)) = ANY($2::text[])
	`, festID, order)
	if err != nil {
		return nil, fmt.Errorf("check existing fest members: %w", err)
	}
	defer rows.Close()

	existing := make(map[string]struct{}, len(order))
	for rows.Next() {
		var em string
		if err := rows.Scan(&em); err != nil {
			return nil, fmt.Errorf("scan existing fest member email: %w", err)
		}
		existing[em] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	missing := make([]MissingFestMember, 0)
	for _, em := range order {
		if _, ok := existing[em]; !ok {
			missing = append(missing, seen[em])
		}
	}
	return missing, nil
}

func missingFestMembersWarning(count int) string {
	if count == 1 {
		return "1 user is not yet a member of this fest and will be added as a participant. Are you sure you want to continue?"
	}
	return fmt.Sprintf("%d users are not yet members of this fest and will be added as participants. Are you sure you want to continue?", count)
}

func (r *Repository) ImportTeams(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	callerID string,
	teams []ImportTeamInput,
	autoRegister bool,
	confirmAddToFest bool,
) (*ImportTeamsResponse, error) {
	if !confirmAddToFest {
		var candidates []MissingFestMember
		for _, t := range teams {
			for _, m := range t.Members {
				candidates = append(candidates, MissingFestMember{Email: m.Email, Name: m.Name})
			}
		}
		missing, err := r.findMissingFestMembers(ctx, fest.ID, candidates)
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 {
			return &ImportTeamsResponse{
				RequiresConfirmation: true,
				Warning:              missingFestMembersWarning(len(missing)),
				MissingFestMembers:   missing,
				Results:              []ImportTeamResult{},
			}, nil
		}
	}

	resp := &ImportTeamsResponse{
		Results: make([]ImportTeamResult, 0, len(teams)),
	}

	// Look up the fest's default participant role once for lazy fest member invites.
	var participantRoleID string
	_ = r.db.QueryRow(ctx, `
		SELECT id FROM fest_permission_groups
		WHERE fest_id = $1 AND is_system = TRUE AND name = 'participant'
		LIMIT 1
	`, fest.ID).Scan(&participantRoleID)

	for _, item := range teams {
		res := r.importSingleTeam(ctx, fest, ev, callerID, participantRoleID, item, autoRegister)
		switch res.Status {
		case "created":
			resp.CreatedCount++
		case "skipped":
			resp.SkippedCount++
		default:
			resp.ErrorCount++
		}
		resp.Results = append(resp.Results, res)
	}

	if r.auditor != nil && resp.CreatedCount > 0 {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestTeamsImported,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Imported %d teams into event %s (skipped=%d, errors=%d)", resp.CreatedCount, ev.Name, resp.SkippedCount, resp.ErrorCount),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      ev.Name,
				Status:    fmt.Sprintf("created=%d,skipped=%d,errors=%d", resp.CreatedCount, resp.SkippedCount, resp.ErrorCount),
			},
		)
		if err == nil {
			_ = r.auditor.Record(ctx, aev)
		}
	}

	return resp, nil
}

func (r *Repository) importSingleTeam(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	callerID, participantRoleID string,
	item ImportTeamInput,
	autoRegister bool,
) ImportTeamResult {
	teamName := strings.TrimSpace(item.TeamName)
	if len(teamName) < 2 || len(teamName) > 120 {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: ErrInvalidTeamName.Error()}
	}

	// Dedupe & validate members.
	seenEmails := make(map[string]struct{}, len(item.Members))
	members := make([]ImportTeamMemberInput, 0, len(item.Members))
	leaderIdx := -1
	for _, m := range item.Members {
		email, err := normalizeImportEmail(m.Email)
		if err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: fmt.Sprintf("invalid email %q", m.Email)}
		}
		if _, dup := seenEmails[email]; dup {
			continue
		}
		seenEmails[email] = struct{}{}
		if m.IsLeader && leaderIdx == -1 {
			leaderIdx = len(members)
		}
		members = append(members, ImportTeamMemberInput{
			Email:    email,
			Name:     strings.TrimSpace(m.Name),
			IsLeader: m.IsLeader,
		})
	}
	if len(members) == 0 {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: "team must have at least one member"}
	}
	if len(members) < ev.MinTeamSize || len(members) > ev.MaxTeamSize {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: ErrTeamSizeOutOfBounds.Error()}
	}
	if leaderIdx == -1 {
		leaderIdx = 0
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to start transaction"}
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock parent event FOR UPDATE (canonical lock order: events -> event_teams -> event_registrations)
	// so concurrent imports/registrations cannot overshoot max_capacity (SYS-HIGH-17).
	var (
		maxCapacity     *int
		waitlistEnabled bool
	)
	if err := tx.QueryRow(ctx, `SELECT max_capacity, waitlist_enabled FROM events WHERE id = $1 FOR UPDATE`, ev.ID).Scan(&maxCapacity, &waitlistEnabled); err != nil {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: "event not found"}
	}

	// Skip idempotently if a team with this name already exists in the event (before checking member conflicts).
	var existingTeamID string
	if err := tx.QueryRow(ctx, `SELECT id FROM event_teams WHERE event_id = $1 AND LOWER(name) = LOWER($2) LIMIT 1`, ev.ID, teamName).Scan(&existingTeamID); err == nil && existingTeamID != "" {
		return ImportTeamResult{TeamName: teamName, Status: "skipped", TeamID: existingTeamID, Error: ErrTeamNameTaken.Error()}
	}

	// Resolve existing users by email in one query.
	emails := make([]string, len(members))
	for i, m := range members {
		emails[i] = m.Email
	}
	userByEmail := make(map[string]string, len(emails))
	uRows, err := tx.Query(ctx, `SELECT id, LOWER(email) FROM users WHERE LOWER(email) = ANY($1::text[])`, emails)
	if err != nil {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to lookup users"}
	}
	for uRows.Next() {
		var uid, em string
		if err := uRows.Scan(&uid, &em); err != nil {
			uRows.Close()
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to scan users"}
		}
		userByEmail[em] = uid
	}
	uRows.Close()

	// Enforce allow_multiple_teams by email (covers both bound and pending members).
	if !ev.AllowMultipleTeams {
		var conflictEmail string
		err := tx.QueryRow(ctx, `
			SELECT LOWER(COALESCE(u.email, tm.email))
			FROM event_team_members tm
			LEFT JOIN users u ON u.id = tm.user_id
			WHERE tm.event_id = $1
			  AND LOWER(COALESCE(u.email, tm.email)) = ANY($2::text[])
			LIMIT 1
		`, ev.ID, emails).Scan(&conflictEmail)
		if err == nil && conflictEmail != "" {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: fmt.Sprintf("%s is already in another team for this event", conflictEmail)}
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to check existing team membership"}
		}
	}

	leaderEmail := members[leaderIdx].Email
	var leaderID *string
	if uid, ok := userByEmail[leaderEmail]; ok {
		uidCopy := uid
		leaderID = &uidCopy
	}

	var teamID, joinCode string
	for attempt := 0; attempt < 5; attempt++ {
		code, err := generateJoinCode(6)
		if err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to generate join code"}
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO event_teams (event_id, name, join_code, leader_id, leader_email)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, join_code
		`, ev.ID, teamName, code, leaderID, leaderEmail).Scan(&teamID, &joinCode)
		if err == nil {
			break
		}
		mapped := mapPgError(err, "import event team")
		if errors.Is(mapped, ErrTeamNameTaken) {
			return ImportTeamResult{TeamName: teamName, Status: "skipped", Error: ErrTeamNameTaken.Error()}
		}
		if errors.Is(mapped, ErrInvalidJoinCode) && attempt < 4 {
			continue
		}
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: mapped.Error()}
	}

	pendingCount := 0
	for _, m := range members {
		var uid *string
		if id, ok := userByEmail[m.Email]; ok {
			idCopy := id
			uid = &idCopy
		} else {
			pendingCount++
		}
		var invName *string
		if m.Name != "" {
			n := m.Name
			invName = &n
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO event_team_members (team_id, event_id, user_id, email, invited_name)
			VALUES ($1, $2, $3, $4, $5)
		`, teamID, ev.ID, uid, m.Email, invName); err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: fmt.Sprintf("insert member %s: %v", m.Email, err)}
		}

		// Auto-invite missing fest members as participant (never overwrites existing fest roles).
		if err := ensureFestParticipantTx(ctx, tx, fest.ID, participantRoleID, uid, m.Email, invName); err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: fmt.Sprintf("ensure fest member %s: %v", m.Email, err)}
		}
	}

	var regID string
	if autoRegister {
		regStatus, err := resolveImportRegistrationStatusTx(ctx, tx, ev.ID, maxCapacity, waitlistEnabled)
		if err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: err.Error()}
		}
		if err := tx.QueryRow(ctx, `
			INSERT INTO event_registrations (event_id, team_id, team_name_snapshot, registered_by, status)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id
		`, ev.ID, teamID, teamName, callerID, regStatus).Scan(&regID); err != nil {
			return ImportTeamResult{TeamName: teamName, Status: "error", Error: fmt.Sprintf("auto-register team: %v", err)}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return ImportTeamResult{TeamName: teamName, Status: "error", Error: "failed to commit team import"}
	}
	return ImportTeamResult{
		TeamName:       teamName,
		Status:         "created",
		TeamID:         teamID,
		JoinCode:       joinCode,
		RegistrationID: regID,
		MemberCount:    len(members),
		PendingCount:   pendingCount,
	}
}

func (r *Repository) ImportSoloRegistrations(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	callerID string,
	participants []ImportSoloParticipantInput,
	confirmAddToFest bool,
) (*ImportSoloRegistrationsResponse, error) {
	if !confirmAddToFest {
		candidates := make([]MissingFestMember, 0, len(participants))
		for _, p := range participants {
			candidates = append(candidates, MissingFestMember{Email: p.Email, Name: p.Name})
		}
		missing, err := r.findMissingFestMembers(ctx, fest.ID, candidates)
		if err != nil {
			return nil, err
		}
		if len(missing) > 0 {
			return &ImportSoloRegistrationsResponse{
				RequiresConfirmation: true,
				Warning:              missingFestMembersWarning(len(missing)),
				MissingFestMembers:   missing,
				Results:              []ImportSoloResult{},
			}, nil
		}
	}

	resp := &ImportSoloRegistrationsResponse{
		Results: make([]ImportSoloResult, 0, len(participants)),
	}

	var participantRoleID string
	_ = r.db.QueryRow(ctx, `
		SELECT id FROM fest_permission_groups
		WHERE fest_id = $1 AND is_system = TRUE AND name = 'participant'
		LIMIT 1
	`, fest.ID).Scan(&participantRoleID)

	seen := make(map[string]struct{}, len(participants))
	for _, p := range participants {
		email, err := normalizeImportEmail(p.Email)
		if err != nil {
			resp.ErrorCount++
			resp.Results = append(resp.Results, ImportSoloResult{
				Email:  p.Email,
				Status: "error",
				Error:  "invalid email address",
			})
			continue
		}
		if _, dup := seen[email]; dup {
			resp.SkippedCount++
			resp.Results = append(resp.Results, ImportSoloResult{
				Email:  email,
				Status: "skipped",
				Error:  "duplicate email in import batch",
			})
			continue
		}
		seen[email] = struct{}{}

		res := r.importSingleSoloRegistration(ctx, fest, ev, callerID, participantRoleID, email, strings.TrimSpace(p.Name))
		switch res.Status {
		case "created":
			resp.CreatedCount++
		case "skipped":
			resp.SkippedCount++
		default:
			resp.ErrorCount++
		}
		resp.Results = append(resp.Results, res)
	}

	if r.auditor != nil && resp.CreatedCount > 0 {
		aev, err := pkgAudit.NewEvent(
			pkgAudit.ActionFestRegsImported,
			pkgAudit.TargetFestEvent,
			ev.ID,
			fmt.Sprintf("Imported %d solo registrations into event %s (skipped=%d, errors=%d)", resp.CreatedCount, ev.Name, resp.SkippedCount, resp.ErrorCount),
			pkgAudit.FestEventMetadata{
				FestID:    fest.ID,
				Slug:      fest.Slug,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				Name:      ev.Name,
				Status:    fmt.Sprintf("created=%d,skipped=%d,errors=%d", resp.CreatedCount, resp.SkippedCount, resp.ErrorCount),
			},
		)
		if err == nil {
			_ = r.auditor.Record(ctx, aev)
		}
	}

	return resp, nil
}

func (r *Repository) importSingleSoloRegistration(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	callerID, participantRoleID, email, name string,
) ImportSoloResult {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: "failed to start transaction"}
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		maxCapacity     *int
		waitlistEnabled bool
	)
	if err := tx.QueryRow(ctx, `SELECT max_capacity, waitlist_enabled FROM events WHERE id = $1 FOR UPDATE`, ev.ID).Scan(&maxCapacity, &waitlistEnabled); err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: "event not found"}
	}

	var uid *string
	var existingUID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email) = $1 LIMIT 1`, email).Scan(&existingUID); err == nil {
		uid = &existingUID
	}

	// Check if already actively registered (either by user_id or participant_email).
	var alreadyActive bool
	if uid != nil {
		_ = tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM event_registrations
				WHERE event_id = $1
				  AND status IN ('pending_approval', 'confirmed', 'waitlisted')
				  AND (user_id = $2::uuid OR LOWER(participant_email) = $3)
			)
		`, ev.ID, *uid, email).Scan(&alreadyActive)
	} else {
		_ = tx.QueryRow(ctx, `
			SELECT EXISTS(
				SELECT 1 FROM event_registrations
				WHERE event_id = $1
				  AND status IN ('pending_approval', 'confirmed', 'waitlisted')
				  AND LOWER(participant_email) = $2
			)
		`, ev.ID, email).Scan(&alreadyActive)
	}
	if alreadyActive {
		return ImportSoloResult{Email: email, Status: "skipped", Error: ErrAlreadyRegistered.Error()}
	}

	var invName *string
	if name != "" {
		n := name
		invName = &n
	}
	if err := ensureFestParticipantTx(ctx, tx, fest.ID, participantRoleID, uid, email, invName); err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: fmt.Sprintf("ensure fest member: %v", err)}
	}

	regStatus, err := resolveImportRegistrationStatusTx(ctx, tx, ev.ID, maxCapacity, waitlistEnabled)
	if err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: err.Error()}
	}

	var regID string
	err = tx.QueryRow(ctx, `
		INSERT INTO event_registrations (event_id, user_id, participant_email, participant_name, registered_by, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`, ev.ID, uid, email, invName, callerID, regStatus).Scan(&regID)
	if err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: mapPgError(err, "import solo registration").Error()}
	}

	if err := tx.Commit(ctx); err != nil {
		return ImportSoloResult{Email: email, Status: "error", Error: "failed to commit registration import"}
	}
	return ImportSoloResult{
		Email:          email,
		Status:         "created",
		RegistrationID: regID,
		Pending:        uid == nil,
	}
}

// resolveImportRegistrationStatusTx returns 'confirmed' when capacity allows,
// 'waitlisted' when full and waitlist_enabled is true, or ErrEventFull otherwise.
// Caller must hold FOR UPDATE on the parent event row inside tx.
func resolveImportRegistrationStatusTx(ctx context.Context, tx pgx.Tx, eventID string, maxCapacity *int, waitlistEnabled bool) (string, error) {
	if maxCapacity == nil {
		return RegStatusConfirmed, nil
	}
	var confirmed int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::int FROM event_registrations
		WHERE event_id = $1::uuid AND status = 'confirmed'
	`, eventID).Scan(&confirmed); err != nil {
		return "", fmt.Errorf("count confirmed registrations: %w", err)
	}
	if confirmed < *maxCapacity {
		return RegStatusConfirmed, nil
	}
	if waitlistEnabled {
		return RegStatusWaitlisted, nil
	}
	return "", ErrEventFull
}

// ensureFestParticipantTx lazily adds email to fest_members with the default participant role if not already a member.
func ensureFestParticipantTx(ctx context.Context, tx pgx.Tx, festID, participantRoleID string, userID *string, email string, invitedName *string) error {
	var memberID string
	err := tx.QueryRow(ctx, `
		INSERT INTO fest_members (fest_id, user_id, email, invited_name)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT DO NOTHING
		RETURNING id
	`, festID, userID, email, invitedName).Scan(&memberID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // already a fest member; preserve their existing role
		}
		return err
	}
	if participantRoleID != "" && memberID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO fest_member_groups (member_id, group_id)
			VALUES ($1, $2)
			ON CONFLICT DO NOTHING
		`, memberID, participantRoleID); err != nil {
			return err
		}
	}
	return nil
}

// --- Service ---

// ImportTeams allows fest.teams.manage holders or Event Organisers to bulk-import teams (even on draft/hidden/restricted events).
func (s *Service) ImportTeams(ctx context.Context, festSlug, eventSlug, callerID string, teams []ImportTeamInput, autoRegister, confirmAddToFest bool) (*ImportTeamsResponse, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, callerID, fests.PermFestTeamsManage)
	if err != nil {
		return nil, err
	}
	if ev.ParticipationMode != ParticipationTeam {
		return nil, ErrTeamEventOnly
	}
	if len(teams) == 0 || len(teams) > maxImportRows {
		return nil, ErrInvalidImportPayload
	}
	if confirmAddToFest {
		if _, _, permErr := s.festsSvc.Authorize(ctx, festSlug, callerID, fests.PermFestMembersAdd); permErr != nil {
			return nil, ErrForbidden
		}
	}
	return s.repo.ImportTeams(ctx, fest, ev, callerID, teams, autoRegister, confirmAddToFest)
}

// ImportSoloRegistrations allows fest.registrations.manage holders or Event Organisers to bulk-import solo registrations (even on draft/hidden/restricted events).
func (s *Service) ImportSoloRegistrations(ctx context.Context, festSlug, eventSlug, callerID string, participants []ImportSoloParticipantInput, confirmAddToFest bool) (*ImportSoloRegistrationsResponse, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, callerID, fests.PermFestRegistrationsManage)
	if err != nil {
		return nil, err
	}
	if ev.ParticipationMode != ParticipationSolo {
		return nil, ErrSoloEventOnly
	}
	if len(participants) == 0 || len(participants) > maxImportRows {
		return nil, ErrInvalidImportPayload
	}
	if confirmAddToFest {
		if _, _, permErr := s.festsSvc.Authorize(ctx, festSlug, callerID, fests.PermFestMembersAdd); permErr != nil {
			return nil, ErrForbidden
		}
	}
	return s.repo.ImportSoloRegistrations(ctx, fest, ev, callerID, participants, confirmAddToFest)
}

// --- Handlers ---

func (h *Handler) HandleImportTeams(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	autoRegister := !strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("auto_register")), "false")
	confirmAddToFest := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("confirm_add_to_fest")), "true")
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	var teams []ImportTeamInput
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		rawCSV, autoRegForm, err := readCSVMultipart(w, r)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		if autoRegForm != "" {
			autoRegister = !strings.EqualFold(strings.TrimSpace(autoRegForm), "false")
		}
		if strings.EqualFold(strings.TrimSpace(r.FormValue("confirm_add_to_fest")), "true") {
			confirmAddToFest = true
		}
		teams, err = parseTeamsCSV(rawCSV)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
	case strings.HasPrefix(ct, "text/csv"), strings.HasPrefix(ct, "text/plain"):
		rawCSV, err := io.ReadAll(io.LimitReader(r.Body, maxImportCSVBytes+1))
		if err != nil || len(rawCSV) > maxImportCSVBytes {
			utils.ErrorJSON(w, http.StatusBadRequest, "failed to read CSV body (max 5 MB)")
			return
		}
		teams, err = parseTeamsCSV(rawCSV)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
	default:
		var req ImportTeamsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if req.AutoRegister != nil {
			autoRegister = *req.AutoRegister
		}
		if req.ConfirmAddToFest {
			confirmAddToFest = true
		}
		teams = req.Teams
	}

	resp, err := h.service.ImportTeams(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, teams, autoRegister, confirmAddToFest)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleImportSoloRegistrations(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	confirmAddToFest := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("confirm_add_to_fest")), "true")
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	var participants []ImportSoloParticipantInput

	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		rawCSV, _, err := readCSVMultipart(w, r)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.FormValue("confirm_add_to_fest")), "true") {
			confirmAddToFest = true
		}
		participants, err = parseSoloCSV(rawCSV)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
	case strings.HasPrefix(ct, "text/csv"), strings.HasPrefix(ct, "text/plain"):
		rawCSV, err := io.ReadAll(io.LimitReader(r.Body, maxImportCSVBytes+1))
		if err != nil || len(rawCSV) > maxImportCSVBytes {
			utils.ErrorJSON(w, http.StatusBadRequest, "failed to read CSV body (max 5 MB)")
			return
		}
		participants, err = parseSoloCSV(rawCSV)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
	default:
		var req ImportSoloRegistrationsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if req.ConfirmAddToFest {
			confirmAddToFest = true
		}
		participants = req.Participants
	}

	resp, err := h.service.ImportSoloRegistrations(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, participants, confirmAddToFest)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

// --- CSV Parsers ---

func readCSVMultipart(w http.ResponseWriter, r *http.Request) ([]byte, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportCSVBytes+1<<20)
	if err := r.ParseMultipartForm(maxImportCSVBytes); err != nil {
		return nil, "", errors.New("invalid multipart CSV upload (max 5 MB)")
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	f, _, err := r.FormFile("file")
	if err != nil {
		return nil, "", errors.New("file field is required")
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxImportCSVBytes+1))
	if err != nil || len(raw) > maxImportCSVBytes {
		return nil, "", errors.New("CSV file exceeds maximum size of 5 MB")
	}
	return raw, r.FormValue("auto_register"), nil
}

func parseTeamsCSV(raw []byte) ([]ImportTeamInput, error) {
	// Strip UTF-8 BOM if exported from Excel/Sheets.
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	cr := csv.NewReader(bytes.NewReader(raw))
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1

	headers, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: missing CSV header row", ErrInvalidImportPayload)
	}
	colIdx := mapCSVHeaders(headers)
	teamCol, okTeam := firstCol(colIdx, "team_name", "team", "team name")
	emailCol, okEmail := firstCol(colIdx, "email", "member_email", "member email")
	if !okTeam || !okEmail {
		return nil, fmt.Errorf("%w: CSV must include team_name and email columns", ErrInvalidImportPayload)
	}
	nameCol, _ := firstCol(colIdx, "name", "member_name", "member name", "full_name")
	roleCol, hasRole := firstCol(colIdx, "role", "is_leader", "leader")

	var order []string
	byTeam := make(map[string]*ImportTeamInput)
	rowCount := 0
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidImportPayload, err)
		}
		rowCount++
		if rowCount > maxImportRows {
			return nil, fmt.Errorf("%w: exceeds maximum of %d rows", ErrInvalidImportPayload, maxImportRows)
		}
		tName := strings.TrimSpace(getCSVCol(rec, teamCol))
		email := strings.TrimSpace(getCSVCol(rec, emailCol))
		if tName == "" && email == "" {
			continue
		}
		key := strings.ToLower(tName)
		group, exists := byTeam[key]
		if !exists {
			group = &ImportTeamInput{TeamName: tName}
			byTeam[key] = group
			order = append(order, key)
		}
		isLeader := false
		if hasRole {
			rv := strings.ToLower(strings.TrimSpace(getCSVCol(rec, roleCol)))
			isLeader = rv == "leader" || rv == "true" || rv == "1" || rv == "yes"
		}
		group.Members = append(group.Members, ImportTeamMemberInput{
			Email:    email,
			Name:     strings.TrimSpace(getCSVCol(rec, nameCol)),
			IsLeader: isLeader,
		})
	}

	out := make([]ImportTeamInput, 0, len(order))
	for _, k := range order {
		out = append(out, *byTeam[k])
	}
	return out, nil
}

func parseSoloCSV(raw []byte) ([]ImportSoloParticipantInput, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	cr := csv.NewReader(bytes.NewReader(raw))
	cr.TrimLeadingSpace = true
	cr.FieldsPerRecord = -1

	headers, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("%w: missing CSV header row", ErrInvalidImportPayload)
	}
	colIdx := mapCSVHeaders(headers)
	emailCol, okEmail := firstCol(colIdx, "email", "participant_email", "member_email")
	if !okEmail {
		return nil, fmt.Errorf("%w: CSV must include an email column", ErrInvalidImportPayload)
	}
	nameCol, _ := firstCol(colIdx, "name", "full_name", "participant_name")

	out := make([]ImportSoloParticipantInput, 0)
	rowCount := 0
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidImportPayload, err)
		}
		rowCount++
		if rowCount > maxImportRows {
			return nil, fmt.Errorf("%w: exceeds maximum of %d rows", ErrInvalidImportPayload, maxImportRows)
		}
		email := strings.TrimSpace(getCSVCol(rec, emailCol))
		if email == "" {
			continue
		}
		out = append(out, ImportSoloParticipantInput{
			Email: email,
			Name:  strings.TrimSpace(getCSVCol(rec, nameCol)),
		})
	}
	return out, nil
}

func mapCSVHeaders(headers []string) map[string]int {
	m := make(map[string]int, len(headers))
	for i, h := range headers {
		k := strings.ToLower(strings.TrimSpace(h))
		if k != "" {
			m[k] = i
		}
	}
	return m
}

func firstCol(m map[string]int, names ...string) (int, bool) {
	for _, n := range names {
		if idx, ok := m[n]; ok {
			return idx, true
		}
	}
	return -1, false
}

func getCSVCol(rec []string, idx int) string {
	if idx < 0 || idx >= len(rec) {
		return ""
	}
	return rec[idx]
}

func normalizeImportEmail(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty email")
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed.Address == "" {
		return "", errors.New("invalid email")
	}
	return strings.ToLower(strings.TrimSpace(parsed.Address)), nil
}
