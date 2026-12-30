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
	PermFestRolesDelete   = "fest.roles.delete"
	PermFestAuditRead     = "fest.audit.read"
)

// Fest represents a fest row in the fests table.
type Fest struct {
	ID         string
	Slug       string
	Name       string
	LogoURL    *string
	LogoKey    *string
	LogoStatus string
	StartDate  *time.Time
	EndDate    *time.Time
	Status     string
	OwnerID    string
	CreatedAt  time.Time
	UpdatedAt  time.Time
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
	Action     string
	ActorID    string
	TargetType string
	From       *time.Time
	To         *time.Time
	Limit      int
	Offset     int
}
