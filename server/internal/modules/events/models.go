package events

import "time"

const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusArchived  = "archived"

	VisibilityPublic     = "public"
	VisibilityRestricted = "restricted"

	ParticipationSolo = "solo"
	ParticipationTeam = "team"

	BannerStatusNone       = "none"
	BannerStatusProcessing = "processing"
	BannerStatusReady      = "ready"
	BannerStatusFailed     = "failed"

	TeamStatusPending  = "pending"
	TeamStatusApproved = "approved"
	TeamStatusRejected = "rejected"

	WaitlistPromoteManual   = "manual"
	WaitlistPromoteAutoFIFO = "auto_fifo"

	RegStatusPendingApproval = "pending_approval"
	RegStatusConfirmed       = "confirmed"
	RegStatusWaitlisted      = "waitlisted"
	RegStatusCancelled       = "cancelled"
	RegStatusRejected        = "rejected"
)

type EventPreferences struct {
	EventID               string
	WaitlistPromotionMode string
	AllowReregister       bool
	DisbandTeamOnCancel   bool
	UpdatedAt             time.Time
}

type Event struct {
	ID                   string
	FestID               string
	Slug                 string
	Name                 string
	Description          string
	Venue                string
	StartTime            time.Time
	EndTime              time.Time
	RegStart             *time.Time
	RegEnd               *time.Time
	MaxCapacity          *int
	WaitlistEnabled      bool
	BannerURL            *string
	BannerKey            *string
	BannerStatus         string
	Status               string
	Visibility           string
	ParticipationMode    string
	CanFormTeams         bool
	MinTeamSize          int
	MaxTeamSize          int
	TeamsRequireApproval bool
	AllowMultipleTeams   bool
	CreatedBy            string
	Preferences          EventPreferences
	POCs                 []POC
	Sponsors             []LinkedSponsor
	AllowedUsers         []AllowedUser
	AllowedRoles         []AllowedRole
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type POC struct {
	MemberID string
	UserID   *string
	Email    string
	Name     *string
}

type LinkedSponsor struct {
	ID         string
	Name       string
	Title      string
	WebsiteURL *string
	LogoURL    *string
	LogoStatus string
	SortOrder  int
}

type AllowedUser struct {
	ID      string
	UserID  *string
	Email   string
	Pending bool
}

type AllowedRole struct {
	ID   string
	Name string
}

type Team struct {
	ID              string
	EventID         string
	Name            string
	JoinCode        string
	LeaderID        string
	Status          string
	RejectionReason *string
	ReviewedBy      *string
	ReviewedAt      *time.Time
	Members         []TeamMember
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type TeamMember struct {
	UserID   string
	Email    string
	Name     string
	IsLeader bool
	JoinedAt time.Time
}

type Registration struct {
	ID              string
	EventID         string
	UserID          *string
	UserEmail       *string
	UserName        *string
	TeamID          *string
	TeamName        *string
	RegisteredBy    string
	Status          string
	RejectionReason *string
	ReviewedBy      *string
	ReviewedAt      *time.Time
	CancelledAt     *time.Time
	CancelledBy     *string
	PromotedAt      *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
