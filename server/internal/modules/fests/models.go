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
	PermFestMembersManage = "fest.members.manage"
	PermFestGroupsManage  = "fest.groups.manage"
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
	Key         string
	Description string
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
