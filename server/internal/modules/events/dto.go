package events

import "time"

type EventPreferencesRequest struct {
	WaitlistPromotionMode *string `json:"waitlist_promotion_mode,omitempty"`
	AllowReregister       *bool   `json:"allow_reregister,omitempty"`
	DisbandTeamOnCancel   *bool   `json:"disband_team_on_cancel,omitempty"`
}

type EventPreferencesResponse struct {
	WaitlistPromotionMode string    `json:"waitlist_promotion_mode"`
	AllowReregister       bool      `json:"allow_reregister"`
	DisbandTeamOnCancel   bool      `json:"disband_team_on_cancel"`
	UpdatedAt             time.Time `json:"updated_at"`
}

type CreateEventRequest struct {
	Name                 string                   `json:"name"`
	Slug                 *string                  `json:"slug,omitempty"`
	Description          string                   `json:"description"`
	EligibilityRules     string                   `json:"eligibility_rules,omitempty"`
	DepartmentID         *string                  `json:"department_id,omitempty"`
	Venue                string                   `json:"venue"`
	StartTime            time.Time                `json:"start_time"`
	EndTime              time.Time                `json:"end_time"`
	RegStart             *time.Time               `json:"reg_start,omitempty"`
	RegEnd               *time.Time               `json:"reg_end,omitempty"`
	MaxCapacity          *int                     `json:"max_capacity,omitempty"`
	WaitlistEnabled      bool                     `json:"waitlist_enabled,omitempty"`
	FirstPrize           *string                  `json:"first_prize,omitempty"`
	SecondPrize          *string                  `json:"second_prize,omitempty"`
	ThirdPrize           *string                  `json:"third_prize,omitempty"`
	TimelinePublic       bool                     `json:"timeline_public,omitempty"`
	Status               string                   `json:"status,omitempty"`
	Visibility           string                   `json:"visibility,omitempty"`
	ParticipationMode    string                   `json:"participation_mode,omitempty"`
	CanFormTeams         *bool                    `json:"can_form_teams,omitempty"`
	MinTeamSize          *int                     `json:"min_team_size,omitempty"`
	MaxTeamSize          *int                     `json:"max_team_size,omitempty"`
	TeamsRequireApproval bool                     `json:"teams_require_approval,omitempty"`
	AllowMultipleTeams   bool                     `json:"allow_multiple_teams,omitempty"`
	Preferences          *EventPreferencesRequest `json:"preferences,omitempty"`
	POCMemberIDs         []string                 `json:"poc_member_ids,omitempty"`
	SponsorIDs           []string                 `json:"sponsor_ids,omitempty"`
	AllowedEmails        []string                 `json:"allowed_emails,omitempty"`
	AllowedRoleIDs       []string                 `json:"allowed_role_ids,omitempty"`
	CreateChatChannel    bool                     `json:"create_chat_channel,omitempty"`
}

type UpdateEventRequest struct {
	Name                 *string                  `json:"name,omitempty"`
	Slug                 *string                  `json:"slug,omitempty"`
	Description          *string                  `json:"description,omitempty"`
	EligibilityRules     *string                  `json:"eligibility_rules,omitempty"`
	DepartmentID         *string                  `json:"department_id,omitempty"`
	Venue                *string                  `json:"venue,omitempty"`
	StartTime            *time.Time               `json:"start_time,omitempty"`
	EndTime              *time.Time               `json:"end_time,omitempty"`
	RegStart             *time.Time               `json:"reg_start,omitempty"`
	RegEnd               *time.Time               `json:"reg_end,omitempty"`
	MaxCapacity          *int                     `json:"max_capacity,omitempty"`
	WaitlistEnabled      *bool                    `json:"waitlist_enabled,omitempty"`
	FirstPrize           *string                  `json:"first_prize,omitempty"`
	SecondPrize          *string                  `json:"second_prize,omitempty"`
	ThirdPrize           *string                  `json:"third_prize,omitempty"`
	TimelinePublic       *bool                    `json:"timeline_public,omitempty"`
	Status               *string                  `json:"status,omitempty"`
	Visibility           *string                  `json:"visibility,omitempty"`
	ParticipationMode    *string                  `json:"participation_mode,omitempty"`
	CanFormTeams         *bool                    `json:"can_form_teams,omitempty"`
	MinTeamSize          *int                     `json:"min_team_size,omitempty"`
	MaxTeamSize          *int                     `json:"max_team_size,omitempty"`
	TeamsRequireApproval *bool                    `json:"teams_require_approval,omitempty"`
	AllowMultipleTeams   *bool                    `json:"allow_multiple_teams,omitempty"`
	Preferences          *EventPreferencesRequest `json:"preferences,omitempty"`
	POCMemberIDs         []string                 `json:"poc_member_ids,omitempty"`
	SponsorIDs           []string                 `json:"sponsor_ids,omitempty"`
	AllowedEmails        []string                 `json:"allowed_emails,omitempty"`
	AllowedRoleIDs       []string                 `json:"allowed_role_ids,omitempty"`

	HasRegStart      bool `json:"-"`
	HasRegEnd        bool `json:"-"`
	HasMaxCapacity   bool `json:"-"`
	HasFirstPrize    bool `json:"-"`
	HasSecondPrize   bool `json:"-"`
	HasThirdPrize    bool `json:"-"`
	HasPOCs          bool `json:"-"`
	HasSponsors      bool `json:"-"`
	HasAllowedEmails bool `json:"-"`
	HasAllowedRoles  bool `json:"-"`
	HasDepartment    bool `json:"-"`
}

type POCResponse struct {
	MemberID string  `json:"member_id"`
	UserID   *string `json:"user_id,omitempty"`
	Email    string  `json:"email"`
	Name     *string `json:"name,omitempty"`
}

type LinkedSponsorResponse struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Title      string  `json:"title"`
	WebsiteURL *string `json:"website_url"`
	LogoURL    *string `json:"logo_url"`
	LogoStatus string  `json:"logo_status"`
	SortOrder  int     `json:"sort_order"`
}

type AllowedUserResponse struct {
	ID      string  `json:"id"`
	UserID  *string `json:"user_id,omitempty"`
	Email   string  `json:"email"`
	Pending bool    `json:"pending"`
}

type AllowedRoleResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type EventResponse struct {
	ID                   string                  `json:"id"`
	FestID               string                  `json:"fest_id"`
	Slug                 string                  `json:"slug"`
	Name                 string                  `json:"name"`
	Description          string                  `json:"description"`
	Venue                string                  `json:"venue"`
	StartTime            time.Time                `json:"start_time"`
	EndTime              time.Time                `json:"end_time"`
	RegStart             *time.Time               `json:"reg_start"`
	RegEnd               *time.Time               `json:"reg_end"`
	MaxCapacity          *int                     `json:"max_capacity"`
	WaitlistEnabled      bool                     `json:"waitlist_enabled"`
	BannerURL            *string                  `json:"banner_url"`
	BannerStatus         string                   `json:"banner_status"`
	FirstPrize           *string                  `json:"first_prize"`
	SecondPrize          *string                  `json:"second_prize"`
	ThirdPrize           *string                  `json:"third_prize"`
	TimelinePublic       bool                     `json:"timeline_public"`
	Status               string                   `json:"status"`
	Visibility           string                   `json:"visibility"`
	ParticipationMode    string                   `json:"participation_mode"`
	CanFormTeams         bool                     `json:"can_form_teams"`
	MinTeamSize          int                      `json:"min_team_size"`
	MaxTeamSize          int                      `json:"max_team_size"`
	TeamsRequireApproval bool                     `json:"teams_require_approval"`
	AllowMultipleTeams   bool                     `json:"allow_multiple_teams"`
	Preferences          EventPreferencesResponse `json:"preferences"`
	POCs                 []POCResponse            `json:"pocs"`
	Sponsors             []LinkedSponsorResponse  `json:"sponsors"`
	Links                []EventLinkResponse      `json:"links"`
	Files                []EventFileResponse      `json:"files"`
	AllowedUsers         []AllowedUserResponse    `json:"allowed_users,omitempty"`
	AllowedRoles         []AllowedRoleResponse    `json:"allowed_roles,omitempty"`
	CancelledAt          *time.Time               `json:"cancelled_at,omitempty"`
	CancelledBy          *string                  `json:"cancelled_by,omitempty"`
	CancellationReason   *string                  `json:"cancellation_reason,omitempty"`
	CompletedAt            *time.Time               `json:"completed_at,omitempty"`
	CompletedBy            *string                  `json:"completed_by,omitempty"`
	EligibilityRules       string                   `json:"eligibility_rules"`
	DepartmentID           *string                  `json:"department_id,omitempty"`
	PublishRequestedBy     *string                  `json:"publish_requested_by,omitempty"`
	PublishRequestedAt     *time.Time               `json:"publish_requested_at,omitempty"`
	PublishApprovedBy      *string                  `json:"publish_approved_by,omitempty"`
	PublishApprovedAt      *time.Time               `json:"publish_approved_at,omitempty"`
	PublishRejectionReason *string                  `json:"publish_rejection_reason,omitempty"`
	CreatedAt              time.Time                `json:"created_at"`
	UpdatedAt              time.Time                `json:"updated_at"`
}

type EventsResponse struct {
	Events []EventResponse `json:"events"`
	Limit  int             `json:"limit"`
	Offset int             `json:"offset"`
}

type BannerUploadResponse struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

// --- Team DTOs ---

type CreateTeamRequest struct {
	Name string `json:"name"`
}

type JoinTeamRequest struct {
	JoinCode string `json:"join_code"`
}

type TransferLeaderRequest struct {
	UserID string `json:"user_id"`
}

type TeamMemberResponse struct {
	UserID   string    `json:"user_id,omitempty"`
	Email    string    `json:"email"`
	Name     string    `json:"name"`
	IsLeader bool      `json:"is_leader"`
	Pending  bool      `json:"pending,omitempty"`
	JoinedAt time.Time `json:"joined_at"`
}

type TeamResponse struct {
	ID                 string               `json:"id"`
	EventID            string               `json:"event_id"`
	Name               string               `json:"name"`
	JoinCode           string               `json:"join_code"`
	LeaderID           string               `json:"leader_id,omitempty"`
	LeaderEmail        string               `json:"leader_email,omitempty"`
	IsLocked           bool                 `json:"is_locked"`
	RegistrationStatus *string              `json:"registration_status,omitempty"`
	Members            []TeamMemberResponse `json:"members"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

type TeamsResponse struct {
	Teams  []TeamResponse `json:"teams"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

// --- Registration DTOs ---

type ReviewRegistrationRequest struct {
	Status          string  `json:"status"`
	RejectionReason *string `json:"rejection_reason,omitempty"`
}

type RegistrationResponse struct {
	ID              string     `json:"id"`
	EventID         string     `json:"event_id"`
	UserID          *string    `json:"user_id,omitempty"`
	UserEmail       *string    `json:"user_email,omitempty"`
	UserName        *string    `json:"user_name,omitempty"`
	TeamID          *string    `json:"team_id,omitempty"`
	TeamName        *string    `json:"team_name,omitempty"`
	RegisteredBy    string     `json:"registered_by"`
	Status          string     `json:"status"`
	RejectionReason *string    `json:"rejection_reason,omitempty"`
	ReviewedBy      *string    `json:"reviewed_by,omitempty"`
	ReviewedAt      *time.Time `json:"reviewed_at,omitempty"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`
	CancelledBy     *string    `json:"cancelled_by,omitempty"`
	PromotedAt      *time.Time `json:"promoted_at,omitempty"`
	Attended        bool       `json:"attended"`
	AttendedAt      *time.Time `json:"attended_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type RegistrationsResponse struct {
	Registrations []RegistrationResponse `json:"registrations"`
	Limit         int                    `json:"limit"`
	Offset        int                    `json:"offset"`
}

type CancelRegistrationResponse struct {
	Registration       RegistrationResponse  `json:"registration"`
	AutoPromoted       *RegistrationResponse `json:"auto_promoted,omitempty"`
	TeamDisbanded      bool                  `json:"team_disbanded,omitempty"`
}

type CancelEventRequest struct {
	Reason *string `json:"reason,omitempty"`
}

type EventLifecycleResponse struct {
	Event                  EventResponse `json:"event"`
	CancelledRegistrations int           `json:"cancelled_registrations,omitempty"`
	DeactivatedGates       int           `json:"deactivated_gates"`
	ClosedRounds           int           `json:"closed_rounds"`
	DeactivatedForms       int           `json:"deactivated_forms"`
	ArchivedChannels       int           `json:"archived_channels"`
}
