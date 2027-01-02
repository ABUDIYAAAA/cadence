package events

import "time"

const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusCompleted = "completed"
	StatusCancelled = "cancelled"
	StatusArchived  = "archived"

	VisibilityPublic     = "public"
	VisibilityRestricted = "restricted"

	ParticipationSolo = "solo"
	ParticipationTeam = "team"

	BannerStatusNone       = "none"
	BannerStatusProcessing = "processing"
	BannerStatusReady      = "ready"
	BannerStatusFailed     = "failed"

	WaitlistPromoteManual   = "manual"
	WaitlistPromoteAutoFIFO = "auto_fifo"

	RegStatusPendingApproval = "pending_approval"
	RegStatusConfirmed       = "confirmed"
	RegStatusWaitlisted      = "waitlisted"
	RegStatusCancelled       = "cancelled"
	RegStatusRejected        = "rejected"
	RegStatusNoShow          = "no_show"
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
	FirstPrize           *string
	SecondPrize          *string
	ThirdPrize           *string
	TimelinePublic       bool
	Status               string
	Visibility           string
	ParticipationMode    string
	CanFormTeams         bool
	MinTeamSize          int
	MaxTeamSize          int
	TeamsRequireApproval bool
	AllowMultipleTeams   bool
	CreatedBy            string
	CancelledAt          *time.Time
	CancelledBy          *string
	CancellationReason   *string
	CompletedAt            *time.Time
	CompletedBy            *string
	EligibilityRules       string
	DepartmentID           *string
	PublishRequestedBy     *string
	PublishRequestedAt     *time.Time
	PublishApprovedBy      *string
	PublishApprovedAt      *time.Time
	PublishRejectionReason *string
	Preferences            EventPreferences
	POCs                 []POC
	Sponsors             []LinkedSponsor
	Links                []EventLink
	Files                []EventFile
	AllowedUsers         []AllowedUser
	AllowedRoles         []AllowedRole
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type EventLink struct {
	ID        string
	EventID   string
	Name      string
	URL       string
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
}

type EventFile struct {
	ID          string
	EventID     string
	Name        string
	FileURL     string
	FileKey     string
	ContentType string
	SizeBytes   int64
	UploadedBy  *string
	CreatedAt   time.Time
}

type TimelineItem struct {
	ID          string
	EventID     string
	Title       string
	Description string
	Venue       string
	StartTime   time.Time
	EndTime     *time.Time
	SortOrder   int
	CreatedAt   time.Time
	UpdatedAt   time.Time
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
	ID                 string
	EventID            string
	Name               string
	JoinCode           string
	LeaderID           string
	LeaderEmail        string
	IsLocked           bool
	RegistrationStatus *string
	Members            []TeamMember
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

type TeamMember struct {
	UserID   string
	Email    string
	Name     string
	IsLeader bool
	Pending  bool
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
	Attended        bool
	AttendedAt      *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}
