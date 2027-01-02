package fests

import "time"

const (
	StatusDraft    = "draft"
	StatusActive   = "active"
	StatusArchived = "archived"

	LogoStatusNone       = "none"
	LogoStatusProcessing = "processing"
	LogoStatusReady      = "ready"
	LogoStatusFailed     = "failed"

	SystemGroupOwner       = "owner"
	SystemGroupOrganiser   = "organiser"
	SystemGroupVolunteer   = "volunteer"
	SystemGroupJudge       = "judge"
	SystemGroupParticipant = "participant"

	PermFestRead          = "fest.read"
	PermFestUpdate        = "fest.update"
	PermFestDelete        = "fest.delete"
	PermFestLogoUpload    = "fest.logo.upload"
	PermFestMembersRead   = "fest.members.read"
	PermFestMembersAdd    = "fest.members.add"
	PermFestMembersUpdate = "fest.members.update"
	PermFestMembersRemove = "fest.members.remove"
	PermFestRolesRead     = "fest.roles.read"
	PermFestRolesCreate   = "fest.roles.create"
	PermFestRolesUpdate   = "fest.roles.update"
	PermFestRolesDelete    = "fest.roles.delete"
	PermFestAuditRead      = "fest.audit.read"
	PermFestSponsorsRead   = "fest.sponsors.read"
	PermFestSponsorsCreate = "fest.sponsors.create"
	PermFestSponsorsUpdate = "fest.sponsors.update"
	PermFestSponsorsDelete = "fest.sponsors.delete"
	PermFestEventsRead     = "fest.events.read"
	PermFestEventsCreate   = "fest.events.create"
	PermFestEventsUpdate   = "fest.events.update"
	PermFestEventsDelete   = "fest.events.delete"
	PermFestTeamsRead          = "fest.teams.read"
	PermFestTeamsManage        = "fest.teams.manage"
	PermFestRegistrationsRead   = "fest.registrations.read"
	PermFestRegistrationsManage = "fest.registrations.manage"
	PermFestTasksRead           = "fest.tasks.read"
	PermFestTasksCreate         = "fest.tasks.create"
	PermFestTasksUpdate         = "fest.tasks.update"
	PermFestTasksDelete         = "fest.tasks.delete"
	PermFestPnLRead             = "fest.pnl.read"
	PermFestPnLCreate           = "fest.pnl.create"
	PermFestPnLUpdate           = "fest.pnl.update"
	PermFestPnLDelete           = "fest.pnl.delete"
	PermFestChatManage          = "fest.chat.manage"
	PermFestFormsRead           = "fest.forms.read"
	PermFestFormsManage         = "fest.forms.manage"
	PermFestDepartmentsRead     = "fest.departments.read"
	PermFestDepartmentsManage   = "fest.departments.manage"
	PermFestCheckinsManage      = "fest.checkins.manage"
	PermFestCheckinsScan        = "fest.checkins.scan"
	PermFestJudgingManage       = "fest.judging.manage"
	PermFestJudgingCoordinate   = "fest.judging.coordinate"
	PermFestJudgingScore        = "fest.judging.score"
	PermFestHospitalityManage   = "fest.hospitality.manage"
	PermFestHospitalityCoord    = "fest.hospitality.coordinate"
)

// FestPreferences holds per-fest visibility and behavior settings.
type FestPreferences struct {
	FestID                        string
	ShowInDraftToNonOrganisers    bool
	ShowInArchivedToNonOrganisers bool
	UpdatedAt                     time.Time
}

// Fest represents a fest row in the fests table.
type Fest struct {
	ID          string
	Slug        string
	Name        string
	LogoURL     *string
	LogoKey     *string
	LogoStatus  string
	StartDate   *time.Time
	EndDate     *time.Time
	Status      string
	OwnerID     string
	Preferences FestPreferences
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Permission represents an entry in the global permission catalog.
type Permission struct {
	Key           string
	Description   string
	Category      string
	CategoryLabel string
	SortOrder     int
}

// PermissionGroup represents a fest-scoped permission group (role).
type PermissionGroup struct {
	ID          string
	FestID      string
	Name        string
	IsSystem    bool
	IsOrganiser bool
	Permissions []string
	CreatedAt   time.Time
}

// Member represents a user (or lazy pending email invite) belonging to a fest.
type Member struct {
	ID        string
	FestID    string
	UserID    *string
	Email     string
	Name      *string
	Pending   bool
	Groups    []PermissionGroup
	CreatedAt time.Time
}

// MemberAccess summarizes a caller's effective RBAC permissions within a fest.
type MemberAccess struct {
	MemberID    string
	IsOwner     bool
	IsOrganiser bool
	Groups      []string
	Permissions map[string]bool
}

// HasPermission reports whether the caller holds perm within this fest.
func (a *MemberAccess) HasPermission(perm string) bool {
	if a == nil {
		return false
	}
	if a.IsOwner {
		return true
	}
	return a.Permissions[perm]
}

// CanViewFest is the single source of truth for whether a member can view a fest
// given its status (draft/active/archived) and visibility preferences.
func CanViewFest(fest *Fest, access *MemberAccess) bool {
	if fest == nil || access == nil {
		return false
	}
	if access.IsOwner {
		return true
	}
	switch fest.Status {
	case StatusDraft:
		// Draft fests are visible to all organising-flag users (volunteers and up).
		return access.IsOrganiser || fest.Preferences.ShowInDraftToNonOrganisers
	case StatusArchived:
		// Archived fests are visible to fest-level organisers and up, or to everyone when opted in via preferences.
		return access.HasPermission(PermFestUpdate) || access.HasPermission(PermFestEventsUpdate) || fest.Preferences.ShowInArchivedToNonOrganisers
	default:
		// Published/active fests are visible to all added fest members.
		return true
	}
}

// MyFestItem pairs a fest with the caller's effective role and permissions.
type MyFestItem struct {
	Fest        Fest
	IsOwner     bool
	IsOrganiser bool
	Groups      []string
	Permissions []string
}

// AuditLogEntry represents a single persisted audit log row scoped to a fest.
type AuditLogEntry struct {
	ID          string
	FestID      string
	ActorID     *string
	ActorEmail  *string
	Action      string
	TargetType  string
	TargetID    *string
	Description string
	Metadata    []byte
	DeviceID    *string
	UserAgent   *string
	IPAddress   *string
	CreatedAt   time.Time
}

// AuditLogFilter controls pagination and filtering for fest-scoped audit logs.
type AuditLogFilter struct {
	Action       string
	ActionPrefix string
	ActorID      string
	TargetType string
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}

// Sponsor represents a fest-scoped sponsor linkable to events.
type Sponsor struct {
	ID         string
	FestID     string
	Name       string
	Title      string
	WebsiteURL *string
	LogoURL    *string
	LogoKey    *string
	LogoStatus string
	SortOrder  int
	CreatedAt  time.Time
	UpdatedAt  time.Time
}
