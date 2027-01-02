package audit

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Metadata is a sealed interface; only strongly-typed audit metadata structs implement it.
type Metadata interface {
	auditMetadata()
	MetadataKind() string
}

// JudgingMetadata captures structured audit details for all judging mutations.
type JudgingMetadata struct {
	FestID    string         `json:"fest_id"`
	EventID   string         `json:"event_id,omitempty"`
	EventSlug string         `json:"event_slug,omitempty"`
	TrackID   string         `json:"track_id,omitempty"`
	RoundID   string         `json:"round_id,omitempty"`
	PanelID   string         `json:"panel_id,omitempty"`
	EntityID  string         `json:"entity_id,omitempty"`
	Scope     string         `json:"scope,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

func (JudgingMetadata) auditMetadata()       {}
func (JudgingMetadata) MetadataKind() string { return "judging" }

// ModuleMutationMetadata captures structured audit details for check-ins, chat, departments, and P&L mutations.
type ModuleMutationMetadata struct {
	FestID   string         `json:"fest_id"`
	Module   string         `json:"module"`
	EntityID string         `json:"entity_id,omitempty"`
	Details  map[string]any `json:"details,omitempty"`
}

func (ModuleMutationMetadata) auditMetadata()       {}
func (ModuleMutationMetadata) MetadataKind() string { return "module_mutation" }

// AuthLoginMetadata captures structured details for auth login events.
type AuthLoginMetadata struct {
	Provider string `json:"provider"`
	Reason   string `json:"reason,omitempty"`
}

func (AuthLoginMetadata) auditMetadata()       {}
func (AuthLoginMetadata) MetadataKind() string { return "auth_login" }

// PreferencesUpdatedMetadata captures structured details for preference updates.
type PreferencesUpdatedMetadata struct {
	Theme            *string `json:"theme,omitempty"`
	CurrentWorkspace *string `json:"current_workspace,omitempty"`
}

func (PreferencesUpdatedMetadata) auditMetadata()       {}
func (PreferencesUpdatedMetadata) MetadataKind() string { return "preferences_updated" }

// SessionRevokedMetadata captures structured details for single or bulk session revocations.
type SessionRevokedMetadata struct {
	SessionID      string `json:"session_id,omitempty"`
	RevokedCount   int64  `json:"revoked_count,omitempty"`
	IncludeCurrent bool   `json:"include_current,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

func (SessionRevokedMetadata) auditMetadata()       {}
func (SessionRevokedMetadata) MetadataKind() string { return "session_revoked" }

// SystemBackupMetadata captures structured details for scheduled database backup events.
type SystemBackupMetadata struct {
	Bucket string `json:"bucket,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (SystemBackupMetadata) auditMetadata()       {}
func (SystemBackupMetadata) MetadataKind() string { return "system_backup" }

// FestMetadata captures structured details for fest lifecycle events.
type FestMetadata struct {
	FestID string `json:"fest_id"`
	Slug   string `json:"slug"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
	JobID  string `json:"job_id,omitempty"`
}

func (FestMetadata) auditMetadata()       {}
func (FestMetadata) MetadataKind() string { return "fest" }

// FestMemberMetadata captures structured details for fest membership changes.
type FestMemberMetadata struct {
	FestID   string   `json:"fest_id"`
	Slug     string   `json:"slug"`
	Email    string   `json:"email"`
	Pending  bool     `json:"pending,omitempty"`
	GroupIDs []string `json:"group_ids,omitempty"`
}

func (FestMemberMetadata) auditMetadata()       {}
func (FestMemberMetadata) MetadataKind() string { return "fest_member" }

// FestBulkMembersMetadata captures summary counts for a bulk member import.
type FestBulkMembersMetadata struct {
	FestID       string `json:"fest_id"`
	Slug         string `json:"slug"`
	AddedCount   int    `json:"added_count"`
	SkippedCount int    `json:"skipped_count"`
	ErrorCount   int    `json:"error_count"`
}

func (FestBulkMembersMetadata) auditMetadata()       {}
func (FestBulkMembersMetadata) MetadataKind() string { return "fest_bulk_members" }

// FestOwnershipTransferMetadata captures structured details for fest ownership transfers.
type FestOwnershipTransferMetadata struct {
	FestID     string `json:"fest_id"`
	Slug       string `json:"slug"`
	FromUserID string `json:"from_user_id"`
	ToUserID   string `json:"to_user_id"`
	ToEmail    string `json:"to_email"`
}

func (FestOwnershipTransferMetadata) auditMetadata()       {}
func (FestOwnershipTransferMetadata) MetadataKind() string { return "fest_ownership_transfer" }

// FestRoleMetadata captures structured details for custom fest role CRUD events.
type FestRoleMetadata struct {
	FestID      string   `json:"fest_id"`
	Slug        string   `json:"slug"`
	RoleID      string   `json:"role_id"`
	Name        string   `json:"name"`
	IsOrganiser bool     `json:"is_organiser"`
	Permissions []string `json:"permissions,omitempty"`
}

func (FestRoleMetadata) auditMetadata()       {}
func (FestRoleMetadata) MetadataKind() string { return "fest_role" }

// FestPreferencesMetadata captures structured details for fest preference updates.
type FestPreferencesMetadata struct {
	FestID                         string `json:"fest_id"`
	Slug                           string `json:"slug"`
	ShowInDraftToNonOrganisers     bool   `json:"show_in_draft_to_non_organisers"`
	ShowInArchivedToNonOrganisers  bool   `json:"show_in_archived_to_non_organisers"`
}

func (FestPreferencesMetadata) auditMetadata()       {}
func (FestPreferencesMetadata) MetadataKind() string { return "fest_preferences" }

// FestSponsorMetadata captures structured details for fest sponsor CRUD and logo uploads.
type FestSponsorMetadata struct {
	FestID    string `json:"fest_id"`
	Slug      string `json:"slug"`
	SponsorID string `json:"sponsor_id"`
	Name      string `json:"name,omitempty"`
	Title     string `json:"title,omitempty"`
	JobID     string `json:"job_id,omitempty"`
}

func (FestSponsorMetadata) auditMetadata()       {}
func (FestSponsorMetadata) MetadataKind() string { return "fest_sponsor" }

// FestEventMetadata captures structured details for event CRUD, banner uploads, files, timeline, and event organiser changes.
type FestEventMetadata struct {
	FestID    string `json:"fest_id"`
	Slug      string `json:"slug"`
	EventID   string `json:"event_id"`
	EventSlug string `json:"event_slug,omitempty"`
	Name      string `json:"name,omitempty"`
	Status    string `json:"status,omitempty"`
	JobID     string `json:"job_id,omitempty"`
	FileID    string `json:"file_id,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
	MemberID  string `json:"member_id,omitempty"`
	Email     string `json:"email,omitempty"`
}

func (FestEventMetadata) auditMetadata()       {}
func (FestEventMetadata) MetadataKind() string { return "fest_event" }

// FestTeamMetadata captures structured details for event team lifecycle and review actions.
type FestTeamMetadata struct {
	FestID       string `json:"fest_id"`
	Slug         string `json:"slug"`
	EventID      string `json:"event_id"`
	EventSlug    string `json:"event_slug,omitempty"`
	TeamID       string `json:"team_id"`
	TeamName     string `json:"team_name,omitempty"`
	Status       string `json:"status,omitempty"`
	TargetUserID string `json:"target_user_id,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

func (FestTeamMetadata) auditMetadata()       {}
func (FestTeamMetadata) MetadataKind() string { return "fest_team" }

// FestEventPreferencesMetadata captures structured details for per-event preference updates.
type FestEventPreferencesMetadata struct {
	FestID                string `json:"fest_id"`
	Slug                  string `json:"slug"`
	EventID               string `json:"event_id"`
	EventSlug             string `json:"event_slug,omitempty"`
	WaitlistPromotionMode string `json:"waitlist_promotion_mode"`
	AllowReregister       bool   `json:"allow_reregister"`
	DisbandTeamOnCancel   bool   `json:"disband_team_on_cancel"`
}

func (FestEventPreferencesMetadata) auditMetadata()       {}
func (FestEventPreferencesMetadata) MetadataKind() string { return "fest_event_preferences" }

// FestRegistrationMetadata captures structured details for event registration lifecycle events.
type FestRegistrationMetadata struct {
	FestID         string `json:"fest_id"`
	Slug           string `json:"slug"`
	EventID        string `json:"event_id"`
	EventSlug      string `json:"event_slug,omitempty"`
	RegistrationID string `json:"registration_id"`
	TeamID         string `json:"team_id,omitempty"`
	UserID         string `json:"user_id,omitempty"`
	Status         string `json:"status,omitempty"`
	Reason         string `json:"reason,omitempty"`
	AutoPromoted   bool   `json:"auto_promoted,omitempty"`
}

func (FestRegistrationMetadata) auditMetadata()       {}
func (FestRegistrationMetadata) MetadataKind() string { return "fest_registration" }

// FestTaskMetadata captures structured details for fest-wide task lifecycle events.
type FestTaskMetadata struct {
	FestID      string `json:"fest_id"`
	Slug        string `json:"slug"`
	TaskID      string `json:"task_id"`
	Title       string `json:"title,omitempty"`
	Status      string `json:"status,omitempty"`
	SubtaskID   string `json:"subtask_id,omitempty"`
	IsCompleted *bool  `json:"is_completed,omitempty"`
	CommentID   string `json:"comment_id,omitempty"`
	LinkedType  string `json:"linked_type,omitempty"`
	LinkedID    string `json:"linked_id,omitempty"`
}

func (FestTaskMetadata) auditMetadata()       {}
func (FestTaskMetadata) MetadataKind() string { return "fest_task" }

// NewEvent constructs a strongly-typed Event with compile-time checked Metadata.
func NewEvent[M Metadata](action Action, targetType TargetType, targetID string, description string, meta M) (Event, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return Event{}, fmt.Errorf("marshal audit metadata (%s): %w", meta.MetadataKind(), err)
	}
	var tid *string
	if targetID != "" {
		t := targetID
		tid = &t
	}
	return Event{
		ID:          uuid.NewString(),
		Action:      action,
		TargetType:  targetType,
		TargetID:    tid,
		Description: description,
		Metadata:    raw,
		CreatedAt:   time.Now().UTC(),
	}, nil
}

// NewSimpleEvent constructs a strongly-typed Event without metadata.
func NewSimpleEvent(action Action, targetType TargetType, targetID string, description string) Event {
	var tid *string
	if targetID != "" {
		t := targetID
		tid = &t
	}
	return Event{
		ID:          uuid.NewString(),
		Action:      action,
		TargetType:  targetType,
		TargetID:    tid,
		Description: description,
		CreatedAt:   time.Now().UTC(),
	}
}

// DecodeMetadata unmarshals an event's JSON metadata into its concrete strongly-typed Metadata struct.
// GenericModuleMetadata decodes unstructured module audit metadata payloads.
type GenericModuleMetadata map[string]any

func (GenericModuleMetadata) MetadataKind() string { return "module_generic" }
func (GenericModuleMetadata) auditMetadata()       {}

func DecodeMetadata(event Event) (Metadata, error) {
	if len(event.Metadata) == 0 {
		return nil, nil
	}
	switch event.Action {
	case ActionAuthLoginSuccess, ActionAuthLoginFailure:
		var m AuthLoginMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode AuthLoginMetadata: %w", err)
		}
		return m, nil
	case ActionAuthPreferencesSet:
		var m PreferencesUpdatedMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode PreferencesUpdatedMetadata: %w", err)
		}
		return m, nil
	case ActionAuthSessionRevoked, ActionAuthSessionsRevoked, ActionAuthRefreshReuse:
		var m SessionRevokedMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode SessionRevokedMetadata: %w", err)
		}
		return m, nil
	case ActionSystemBackupFailed, ActionSystemBackupRecovered:
		var m SystemBackupMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode SystemBackupMetadata: %w", err)
		}
		return m, nil
	case ActionFestCreate, ActionFestUpdate, ActionFestDelete, ActionFestLogoQueued, ActionFestAutoArchived:
		var m FestMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestMetadata: %w", err)
		}
		return m, nil
	case ActionFestMemberAdded, ActionFestMemberUpdated, ActionFestMemberRemove:
		var m FestMemberMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestMemberMetadata: %w", err)
		}
		return m, nil
	case ActionFestMembersBulkAdd:
		var m FestBulkMembersMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestBulkMembersMetadata: %w", err)
		}
		return m, nil
	case ActionFestOwnerTransfer:
		var m FestOwnershipTransferMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestOwnershipTransferMetadata: %w", err)
		}
		return m, nil
	case ActionFestRoleCreated, ActionFestRoleUpdated, ActionFestRoleDeleted:
		var m FestRoleMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestRoleMetadata: %w", err)
		}
		return m, nil
	case ActionFestPreferencesSet:
		var m FestPreferencesMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestPreferencesMetadata: %w", err)
		}
		return m, nil
	case ActionFestSponsorCreated, ActionFestSponsorUpdated, ActionFestSponsorDeleted, ActionFestSponsorLogoQueued:
		var m FestSponsorMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestSponsorMetadata: %w", err)
		}
		return m, nil
	case ActionFestEventCreated, ActionFestEventUpdated, ActionFestEventDeleted,
		ActionFestEventCancelled, ActionFestEventCompleted,
		ActionFestEventBannerQueued, ActionFestEventFileUploaded, ActionFestEventFileDeleted,
		ActionFestEventTimelineChanged, ActionFestEventOrganiserAdded, ActionFestEventOrganiserRemoved,
		ActionFestTeamsImported, ActionFestRegsImported:
		var m FestEventMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestEventMetadata: %w", err)
		}
		return m, nil
	case ActionFestTeamCreated, ActionFestTeamMemberJoined, ActionFestTeamMemberLeft,
		ActionFestTeamMemberKicked, ActionFestTeamLeaderTransfer, ActionFestTeamReviewed, ActionFestTeamDisbanded:
		var m FestTeamMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestTeamMetadata: %w", err)
		}
		return m, nil
	case ActionFestEventPrefsUpdated:
		var m FestEventPreferencesMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestEventPreferencesMetadata: %w", err)
		}
		return m, nil
	case ActionFestRegCreated, ActionFestRegCancelled, ActionFestRegPromoted, ActionFestRegReviewed:
		var m FestRegistrationMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestRegistrationMetadata: %w", err)
		}
		return m, nil
	case ActionFestTaskCreated, ActionFestTaskUpdated, ActionFestTaskDeleted,
		ActionFestTaskToggled, ActionFestSubtaskToggled, ActionFestTaskCommentAdded:
		var m FestTaskMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode FestTaskMetadata: %w", err)
		}
		return m, nil
	case ActionCheckinGateCreated, ActionCheckinGateUpdated, ActionCheckinGateDeleted,
		ActionCheckinGateCodeRegenerated, ActionCheckinTicketScanned, ActionCheckinSelfCheckedIn,
		ActionChatChannelCreated, ActionChatChannelUpdated, ActionChatRulesReplaced,
		ActionChatMemberUpserted, ActionChatMemberRemoved, ActionChatMessageDeleted, ActionChatMessagePinned,
		ActionDepartmentCreated, ActionDepartmentUpdated, ActionDepartmentDeleted,
		ActionDepartmentMemberUpsert, ActionDepartmentHeadUpdated, ActionDepartmentMemberRemoved,
		ActionPnLEntryCreated, ActionPnLEntryUpdated, ActionPnLEntryDeleted,
		ActionHospitalityGuestCreated, ActionHospitalityGuestUpdated, ActionHospitalityGuestDeleted,
		ActionHospitalityPOCAssigned, ActionHospitalityPOCUpdated, ActionHospitalityPOCRemoved,
		ActionHospitalityTimelineCreated, ActionHospitalityTimelineUpdated, ActionHospitalityTimelineDeleted,
		ActionHospitalityBudgetCreated, ActionHospitalityBudgetUpdated, ActionHospitalityBudgetDeleted, ActionHospitalityBudgetReviewed,
		ActionCanvasFlowFormCreated, ActionCanvasFlowFormUpdated, ActionCanvasFlowFormDeleted,
		ActionTaskBudgetCreated, ActionTaskBudgetUpdated, ActionTaskBudgetDeleted, ActionTaskBudgetReviewed,
		ActionFestEventPublishRequested, ActionFestEventPublishApproved, ActionFestEventPublishRejected:
		var m GenericModuleMetadata
		if err := json.Unmarshal(event.Metadata, &m); err != nil {
			return nil, fmt.Errorf("decode module metadata: %w", err)
		}
		return m, nil
	default:
		return nil, fmt.Errorf("audit: no typed metadata schema for action %q", event.Action)
	}
}
