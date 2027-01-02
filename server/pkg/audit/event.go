package audit

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Database column length bounds matching migrations/000006_create_outbox_and_audit_logs.up.sql.
const (
	MaxActorEmailLen  = 255
	MaxActionLen      = 100
	MaxTargetTypeLen  = 50
	MaxTargetIDLen    = 255
	MaxIPAddressLen   = 45
	MaxDeviceIDLen    = 64
	MaxDescriptionLen = 2048
	MaxUserAgentLen   = 1024
)

// Action is a strongly-typed audit event action identifier.
type Action string

// TargetType is a strongly-typed audit target resource category.
type TargetType string

const (
	// Auth actions
	ActionAuthLoginSuccess    Action = "auth.login_success"
	ActionAuthLoginFailure    Action = "auth.login_failure"
	ActionAuthRefresh         Action = "auth.refresh"
	ActionAuthRefreshReuse    Action = "auth.refresh_reuse_detected"
	ActionAuthLogout          Action = "auth.logout"
	ActionAuthPreferencesSet  Action = "auth.preferences_updated"
	ActionAuthSessionRevoked  Action = "auth.session_revoked"
	ActionAuthSessionsRevoked Action = "auth.sessions_revoked"

	// Fest actions
	ActionFestCreate         Action = "fest.create"
	ActionFestUpdate         Action = "fest.update"
	ActionFestDelete         Action = "fest.delete"
	ActionFestAutoArchived   Action = "fest.auto_archived"
	ActionFestLogoQueued     Action = "fest.logo_queued"
	ActionFestMemberAdded    Action = "fest.member_added"
	ActionFestMemberUpdated  Action = "fest.member_updated"
	ActionFestMemberRemove   Action = "fest.member_removed"
	ActionFestMembersBulkAdd Action = "fest.members_bulk_added"
	ActionFestOwnerTransfer  Action = "fest.ownership_transferred"
	ActionFestRoleCreated        Action = "fest.role_created"
	ActionFestRoleUpdated        Action = "fest.role_updated"
	ActionFestRoleDeleted        Action = "fest.role_deleted"
	ActionFestPreferencesSet     Action = "fest.preferences_updated"
	ActionFestSponsorCreated     Action = "fest.sponsor_created"
	ActionFestSponsorUpdated     Action = "fest.sponsor_updated"
	ActionFestSponsorDeleted     Action = "fest.sponsor_deleted"
	ActionFestSponsorLogoQueued  Action = "fest.sponsor_logo_queued"
	ActionFestEventCreated          Action = "fest.event_created"
	ActionFestEventUpdated          Action = "fest.event_updated"
	ActionFestEventDeleted          Action = "fest.event_deleted"
	ActionFestEventCancelled        Action = "fest.event_cancelled"
	ActionFestEventCompleted        Action = "fest.event_completed"
	ActionFestEventBannerQueued     Action = "fest.event_banner_queued"
	ActionFestEventFileUploaded     Action = "fest.event_file_uploaded"
	ActionFestEventFileDeleted      Action = "fest.event_file_deleted"
	ActionFestEventTimelineChanged  Action = "fest.event_timeline_changed"
	ActionFestEventOrganiserAdded   Action = "fest.event_organiser_added"
	ActionFestEventOrganiserRemoved Action = "fest.event_organiser_removed"
	ActionFestTeamCreated        Action = "fest.team_created"
	ActionFestTeamMemberJoined   Action = "fest.team_member_joined"
	ActionFestTeamMemberLeft     Action = "fest.team_member_left"
	ActionFestTeamMemberKicked   Action = "fest.team_member_kicked"
	ActionFestTeamLeaderTransfer Action = "fest.team_leader_transferred"
	ActionFestTeamReviewed       Action = "fest.team_reviewed"
	ActionFestTeamDisbanded      Action = "fest.team_disbanded"
	ActionFestTeamsImported      Action = "fest.teams_imported"
	ActionFestEventPrefsUpdated  Action = "fest.event_preferences_updated"
	ActionFestRegCreated         Action = "fest.registration_created"
	ActionFestRegCancelled       Action = "fest.registration_cancelled"
	ActionFestRegPromoted        Action = "fest.registration_promoted"
	ActionFestRegReviewed        Action = "fest.registration_reviewed"
	ActionFestRegsImported       Action = "fest.registrations_imported"
	ActionFestTaskCreated        Action = "fest.task_created"
	ActionFestTaskUpdated        Action = "fest.task_updated"
	ActionFestTaskDeleted        Action = "fest.task_deleted"
	ActionFestTaskToggled        Action = "fest.task_toggled"
	ActionFestSubtaskToggled     Action = "fest.task_subtask_toggled"
	ActionFestTaskCommentAdded   Action = "fest.task_comment_added"

	// Judging actions (every mutation audited for fest owners/organisers)
	ActionJudgingTrackCreated         Action = "judging.track_created"
	ActionJudgingTrackUpdated         Action = "judging.track_updated"
	ActionJudgingTrackDeleted         Action = "judging.track_deleted"
	ActionJudgingTrackEntriesAssigned Action = "judging.track_entries_assigned"
	ActionJudgingTrackEntryRemoved    Action = "judging.track_entry_removed"
	ActionJudgingTrackImported        Action = "judging.track_imported"
	ActionJudgingTrackFormSynced      Action = "judging.track_form_synced"
	ActionJudgingRoundCreated         Action = "judging.round_created"
	ActionJudgingRoundUpdated         Action = "judging.round_updated"
	ActionJudgingRoundDeleted         Action = "judging.round_deleted"
	ActionJudgingEntriesAdvanced      Action = "judging.entries_advanced"
	ActionJudgingPanelCreated         Action = "judging.panel_created"
	ActionJudgingPanelUpdated         Action = "judging.panel_updated"
	ActionJudgingPanelDeleted         Action = "judging.panel_deleted"
	ActionJudgingPanelsCopied         Action = "judging.panels_copied"
	ActionJudgingPanelJudgesAssigned  Action = "judging.panel_judges_assigned"
	ActionJudgingPanelJudgeRemoved    Action = "judging.panel_judge_removed"
	ActionJudgingPanelEntriesAssigned Action = "judging.panel_entries_assigned"
	ActionJudgingPanelEntryRemoved    Action = "judging.panel_entry_removed"
	ActionJudgingAutoDistributed      Action = "judging.auto_distributed"
	ActionJudgingQueueReordered       Action = "judging.queue_reordered"
	ActionJudgingQueueStatusUpdated   Action = "judging.queue_status_updated"
	ActionJudgingRubricUpserted       Action = "judging.rubric_upserted"
	ActionJudgingRubricCopied         Action = "judging.rubric_copied"
	ActionJudgingScoreStarted         Action = "judging.score_started"
	ActionJudgingScoreSubmitted       Action = "judging.score_submitted"
	ActionJudgingScoresCSVUploaded    Action = "judging.scores_csv_uploaded"
	ActionJudgingScoresLocked         Action = "judging.scores_locked"
	ActionJudgingScoresUnlocked       Action = "judging.scores_unlocked"
	ActionJudgingPublicTokenRotated   Action = "judging.public_token_rotated"

	// Check-ins actions
	ActionCheckinGateCreated         Action = "checkins.gate_created"
	ActionCheckinGateUpdated         Action = "checkins.gate_updated"
	ActionCheckinGateDeleted         Action = "checkins.gate_deleted"
	ActionCheckinGateCodeRegenerated Action = "checkins.gate_code_regenerated"
	ActionCheckinTicketScanned       Action = "checkins.ticket_scanned"
	ActionCheckinSelfCheckedIn       Action = "checkins.self_checked_in"
	ActionCheckinRecordReversed      Action = "checkins.record_reversed"

	// Chat actions (channel administration & moderation)
	ActionChatChannelCreated Action = "chat.channel_created"
	ActionChatChannelUpdated Action = "chat.channel_updated"
	ActionChatRulesReplaced  Action = "chat.rules_replaced"
	ActionChatMemberUpserted Action = "chat.member_upserted"
	ActionChatMemberRemoved  Action = "chat.member_removed"
	ActionChatMessageDeleted Action = "chat.message_deleted"
	ActionChatMessagePinned  Action = "chat.message_pinned"

	// Departments actions
	ActionDepartmentCreated       Action = "departments.created"
	ActionDepartmentUpdated       Action = "departments.updated"
	ActionDepartmentDeleted       Action = "departments.deleted"
	ActionDepartmentMemberUpsert  Action = "departments.member_upserted"
	ActionDepartmentHeadUpdated   Action = "departments.head_updated"
	ActionDepartmentMemberRemoved Action = "departments.member_removed"

	// P&L actions (sensitive financial mutations)
	ActionPnLEntryCreated Action = "pnl.entry_created"
	ActionPnLEntryUpdated Action = "pnl.entry_updated"
	ActionPnLEntryDeleted Action = "pnl.entry_deleted"

	// Hospitality actions
	ActionHospitalityGuestCreated    Action = "hospitality.guest_created"
	ActionHospitalityGuestUpdated    Action = "hospitality.guest_updated"
	ActionHospitalityGuestDeleted    Action = "hospitality.guest_deleted"
	ActionHospitalityPOCAssigned     Action = "hospitality.poc_assigned"
	ActionHospitalityPOCUpdated      Action = "hospitality.poc_updated"
	ActionHospitalityPOCRemoved      Action = "hospitality.poc_removed"
	ActionHospitalityTimelineCreated Action = "hospitality.timeline_created"
	ActionHospitalityTimelineUpdated Action = "hospitality.timeline_updated"
	ActionHospitalityTimelineDeleted Action = "hospitality.timeline_deleted"
	ActionHospitalityBudgetCreated   Action = "hospitality.budget_created"
	ActionHospitalityBudgetUpdated   Action = "hospitality.budget_updated"
	ActionHospitalityBudgetDeleted   Action = "hospitality.budget_deleted"
	ActionHospitalityBudgetReviewed  Action = "hospitality.budget_reviewed"

	// CanvasFlow form lifecycle audit actions
	ActionCanvasFlowFormCreated            Action = "canvasflow.form_created"
	ActionCanvasFlowFormUpdated            Action = "canvasflow.form_updated"
	ActionCanvasFlowFormDeleted            Action = "canvasflow.form_deleted"
	ActionCanvasFlowConnectionDisconnected Action = "canvasflow.connection_disconnected"

	// Task budget item workflow audit actions
	ActionTaskBudgetCreated  Action = "tasks.budget_created"
	ActionTaskBudgetUpdated  Action = "tasks.budget_updated"
	ActionTaskBudgetDeleted  Action = "tasks.budget_deleted"
	ActionTaskBudgetReviewed Action = "tasks.budget_reviewed"

	// Event publish approval workflow audit actions
	ActionFestEventPublishRequested Action = "fest.event_publish_requested"
	ActionFestEventPublishApproved  Action = "fest.event_publish_approved"
	ActionFestEventPublishRejected  Action = "fest.event_publish_rejected"

	// System actions (no human actor)
	ActionSystemBackupFailed    Action = "system.backup_failed"
	ActionSystemBackupRecovered Action = "system.backup_recovered"
)

const (
	TargetUser        TargetType = "user"
	TargetSession     TargetType = "session"
	TargetPreferences TargetType = "preferences"
	TargetFest            TargetType = "fest"
	TargetFestMember      TargetType = "fest_member"
	TargetFestRole        TargetType = "fest_role"
	TargetFestPreferences TargetType = "fest_preferences"
	TargetFestSponsor     TargetType = "fest_sponsor"
	TargetFestEvent        TargetType = "fest_event"
	TargetFestEventPrefs   TargetType = "fest_event_preferences"
	TargetFestTeam         TargetType = "fest_team"
	TargetFestRegistration TargetType = "fest_registration"
	TargetFestTask         TargetType = "fest_task"
	TargetJudgingTrack     TargetType = "judging_track"
	TargetJudgingRound     TargetType = "judging_round"
	TargetJudgingPanel     TargetType = "judging_panel"
	TargetJudgingRubric    TargetType = "judging_rubric"
	TargetJudgingScorecard TargetType = "judging_scorecard"
	TargetJudgingLock      TargetType = "judging_lock"
	TargetCheckinGate      TargetType = "checkin_gate"
	TargetCheckinRecord    TargetType = "checkin_record"
	TargetChatChannel      TargetType = "chat_channel"
	TargetChatMessage      TargetType = "chat_message"
	TargetDepartment       TargetType = "department"
	TargetPnLEntry         TargetType = "pnl_entry"
	TargetHospitalityGuest TargetType = "hospitality_guest"
	TargetSystem           TargetType = "system"
)

var (
	ErrMissingAction     = errors.New("audit: action is required")
	ErrMissingTargetType = errors.New("audit: target_type is required")
)

// Actor identifies the principal responsible for an audit event.
type Actor struct {
	ID    *string `json:"id,omitempty"`
	Email string  `json:"email,omitempty"`
}

// Event is the canonical strongly-typed audit log envelope persisted via the outbox into audit_logs.
type Event struct {
	ID          string          `json:"id"`
	FestID      *string         `json:"fest_id,omitempty"`
	Actor       Actor           `json:"actor"`
	Action      Action          `json:"action"`
	TargetType  TargetType      `json:"target_type"`
	TargetID    *string         `json:"target_id,omitempty"`
	Description string          `json:"description"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	DeviceID    *string         `json:"device_id,omitempty"`
	UserAgent   *string         `json:"user_agent,omitempty"`
	IPAddress   *string         `json:"ip_address,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// RequestMeta carries request-scoped attribution extracted from HTTP middleware.
type RequestMeta struct {
	ActorID    *string
	ActorEmail string
	DeviceID   string
	UserAgent  string
	IPAddress  string
}

type requestMetaKey struct{}

// WithRequestMeta attaches RequestMeta to ctx.
func WithRequestMeta(ctx context.Context, meta RequestMeta) context.Context {
	return context.WithValue(ctx, requestMetaKey{}, meta)
}

// EnrichDeviceID adds or updates DeviceID on the RequestMeta stored in ctx.
func EnrichDeviceID(ctx context.Context, deviceID string) context.Context {
	if deviceID == "" || deviceID == "anonymous" {
		return ctx
	}
	meta, _ := RequestMetaFromContext(ctx)
	meta.DeviceID = truncate(strings.TrimSpace(deviceID), MaxDeviceIDLen)
	return WithRequestMeta(ctx, meta)
}

// EnrichActor adds or updates ActorID and ActorEmail on the RequestMeta stored in ctx.
func EnrichActor(ctx context.Context, actorID, actorEmail string) context.Context {
	meta, _ := RequestMetaFromContext(ctx)
	if id := strings.TrimSpace(actorID); id != "" {
		meta.ActorID = &id
	}
	if email := strings.TrimSpace(actorEmail); email != "" {
		meta.ActorEmail = truncate(email, MaxActorEmailLen)
	}
	return WithRequestMeta(ctx, meta)
}

// RequestMetaFromContext retrieves RequestMeta from ctx, if present.
func RequestMetaFromContext(ctx context.Context) (RequestMeta, bool) {
	if ctx == nil {
		return RequestMeta{}, false
	}
	meta, ok := ctx.Value(requestMetaKey{}).(RequestMeta)
	return meta, ok
}

// RequestMetaMiddleware captures IP address and User-Agent on incoming HTTP requests.
func RequestMetaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		meta := RequestMeta{
			UserAgent: truncate(strings.TrimSpace(r.UserAgent()), MaxUserAgentLen),
			IPAddress: truncate(extractIP(r.RemoteAddr), MaxIPAddressLen),
		}
		next.ServeHTTP(w, r.WithContext(WithRequestMeta(r.Context(), meta)))
	})
}

// Normalize validates required fields, assigns ID/CreatedAt defaults, enriches missing
// request attribution from ctx, and truncates strings to database column limits.
func (e *Event) Normalize(ctx context.Context) error {
	if strings.TrimSpace(string(e.Action)) == "" {
		return ErrMissingAction
	}
	if strings.TrimSpace(string(e.TargetType)) == "" {
		return ErrMissingTargetType
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}

	if meta, ok := RequestMetaFromContext(ctx); ok {
		if e.Actor.ID == nil && meta.ActorID != nil {
			id := *meta.ActorID
			e.Actor.ID = &id
		}
		if e.Actor.Email == "" && meta.ActorEmail != "" {
			e.Actor.Email = meta.ActorEmail
		}
		if e.DeviceID == nil && meta.DeviceID != "" {
			d := meta.DeviceID
			e.DeviceID = &d
		}
		if e.UserAgent == nil && meta.UserAgent != "" {
			ua := meta.UserAgent
			e.UserAgent = &ua
		}
		if e.IPAddress == nil && meta.IPAddress != "" {
			ip := meta.IPAddress
			e.IPAddress = &ip
		}
	}

	e.Actor.Email = truncate(strings.TrimSpace(e.Actor.Email), MaxActorEmailLen)
	e.Action = Action(truncate(strings.TrimSpace(string(e.Action)), MaxActionLen))
	e.TargetType = TargetType(truncate(strings.TrimSpace(string(e.TargetType)), MaxTargetTypeLen))
	e.Description = truncate(strings.TrimSpace(e.Description), MaxDescriptionLen)
	if e.TargetID != nil {
		t := truncate(strings.TrimSpace(*e.TargetID), MaxTargetIDLen)
		e.TargetID = &t
	}
	if e.DeviceID != nil {
		d := truncate(strings.TrimSpace(*e.DeviceID), MaxDeviceIDLen)
		e.DeviceID = &d
	}
	if e.UserAgent != nil {
		ua := truncate(strings.TrimSpace(*e.UserAgent), MaxUserAgentLen)
		e.UserAgent = &ua
	}
	if e.IPAddress != nil {
		ip := truncate(strings.TrimSpace(*e.IPAddress), MaxIPAddressLen)
		e.IPAddress = &ip
	}

	if len(e.Metadata) > 0 && !json.Valid(e.Metadata) {
		return errors.New("audit: metadata is not valid JSON")
	}
	if e.FestID == nil && len(e.Metadata) > 0 {
		var meta struct {
			FestID string `json:"fest_id"`
		}
		if err := json.Unmarshal(e.Metadata, &meta); err == nil {
			if _, err := uuid.Parse(meta.FestID); err == nil {
				fid := meta.FestID
				e.FestID = &fid
			}
		}
	}
	return nil
}

func extractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}

func truncate(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}
