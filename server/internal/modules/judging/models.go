package judging

import (
	"errors"
	"time"
)

const (
	RoundTypeSubmission = "submission"
	RoundTypeJudging    = "judging"
	RoundTypeHybrid     = "hybrid"

	RoundStatusDraft  = "draft"
	RoundStatusActive = "active"
	RoundStatusClosed = "closed"

	AssignedViaManual = "manual"
	AssignedViaForm   = "form"
	AssignedViaImport = "import"
	AssignedViaAuto   = "auto"
)

var (
	ErrForbidden            = errors.New("insufficient permissions for judging operation")
	ErrEventNotFound        = errors.New("event not found")
	ErrTrackNotFound        = errors.New("event track not found")
	ErrRoundNotFound        = errors.New("judging round not found")
	ErrPanelNotFound        = errors.New("judging panel not found")
	ErrEntryNotFound        = errors.New("entry not found")
	ErrFormNotFound         = errors.New("linked form not found in this fest")
	ErrInvalidTrackName     = errors.New("track name must be between 2 and 120 characters")
	ErrInvalidRoundName     = errors.New("round name must be between 2 and 120 characters")
	ErrInvalidPanelName     = errors.New("panel name must be between 2 and 120 characters")
	ErrInvalidRoundType     = errors.New("round_type must be submission, judging, or hybrid")
	ErrInvalidRoundStatus   = errors.New("status must be draft, active, or closed")
	ErrDuplicateTrackName   = errors.New("a track with this name already exists in this event")
	ErrDuplicatePanelName   = errors.New("a panel with this name already exists in this round")
	ErrNotJudgeRole         = errors.New("only fest members with the judge system role can be assigned to a panel")
	ErrCrossEventReference  = errors.New("referenced track, round, or form does not belong to this event")
	ErrInvalidSubject       = errors.New("each entry must specify either team_id or user_id matching the event participation mode")
	ErrEntryNotConfirmed    = errors.New("entry does not have a confirmed registration in this event")
	ErrNoPanelsToDistribute = errors.New("create at least one panel in this round before auto-distributing")
	ErrInvalidImportData    = errors.New("import payload is empty or invalid")
	ErrSameRoundCopy        = errors.New("source_round_id cannot be the same as the target round")
)

// EventInfo is the minimal event snapshot resolved by the judging repository.
type EventInfo struct {
	ID                string
	FestID            string
	Slug              string
	Name              string
	ParticipationMode string // "solo" | "team"
}

// EntrySubject identifies either a team (team event) or a user (solo event).
type EntrySubject struct {
	TeamID *string `json:"team_id,omitempty"`
	UserID *string `json:"user_id,omitempty"`
}

func (e EntrySubject) Key() string {
	if e.TeamID != nil && *e.TeamID != "" {
		return "team:" + *e.TeamID
	}
	if e.UserID != nil && *e.UserID != "" {
		return "user:" + *e.UserID
	}
	return ""
}

// EligibleEntry represents a confirmed team or solo participant eligible for tracks/panels.
type EligibleEntry struct {
	TeamID       *string `json:"team_id,omitempty"`
	TeamName     string  `json:"team_name,omitempty"`
	UserID       *string `json:"user_id,omitempty"`
	UserName     string  `json:"user_name,omitempty"`
	UserEmail    string  `json:"user_email,omitempty"`
	LeaderEmail  string  `json:"leader_email,omitempty"`
	MemberEmails []string `json:"-"`
}

func (e EligibleEntry) Subject() EntrySubject {
	return EntrySubject{TeamID: e.TeamID, UserID: e.UserID}
}

func (e EligibleEntry) Key() string {
	return e.Subject().Key()
}

// --- Domain Models ---

type Track struct {
	ID          string    `json:"id"`
	FestID      string    `json:"fest_id"`
	EventID     string    `json:"event_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	SortOrder   int       `json:"sort_order"`
	EntryCount  int       `json:"entry_count"`
	CreatedBy   *string   `json:"created_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type TrackEntry struct {
	ID          string    `json:"id"`
	TrackID     string    `json:"track_id"`
	TrackName   string    `json:"track_name,omitempty"`
	TeamID      *string   `json:"team_id,omitempty"`
	TeamName    string    `json:"team_name,omitempty"`
	UserID      *string   `json:"user_id,omitempty"`
	UserName    string    `json:"user_name,omitempty"`
	UserEmail   string    `json:"user_email,omitempty"`
	AssignedVia string    `json:"assigned_via"`
	AssignedBy  *string   `json:"assigned_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Round struct {
	ID                 string     `json:"id"`
	FestID             string     `json:"fest_id"`
	EventID            string     `json:"event_id"`
	TrackID            *string    `json:"track_id,omitempty"`
	TrackName          string     `json:"track_name,omitempty"`
	FormID             *string    `json:"form_id,omitempty"`
	FormTitle          string     `json:"form_title,omitempty"`
	PreviousRoundID    *string    `json:"previous_round_id,omitempty"`
	Name               string     `json:"name"`
	Description        string     `json:"description"`
	RoundType          string     `json:"round_type"`
	RoundOrder         int        `json:"round_order"`
	Status             string     `json:"status"`
	StartTime          *time.Time `json:"start_time,omitempty"`
	EndTime            *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline *time.Time `json:"submission_deadline,omitempty"`
	PanelCount         int        `json:"panel_count"`
	AssignedEntryCount int        `json:"assigned_entry_count"`
	CreatedBy          *string    `json:"created_by,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type PanelJudge struct {
	UserID     string    `json:"user_id"`
	Name       string    `json:"name"`
	Email      string    `json:"email"`
	AssignedBy *string   `json:"assigned_by,omitempty"`
	AssignedAt time.Time `json:"assigned_at"`
}

type Panel struct {
	ID          string       `json:"id"`
	FestID      string       `json:"fest_id"`
	EventID     string       `json:"event_id"`
	RoundID     string       `json:"round_id"`
	Name        string       `json:"name"`
	Venue       string       `json:"venue"`
	Description string       `json:"description"`
	SortOrder   int          `json:"sort_order"`
	Judges      []PanelJudge `json:"judges"`
	EntryCount  int          `json:"entry_count"`
	CreatedBy   *string      `json:"created_by,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

type PanelEntry struct {
	ID          string    `json:"id"`
	RoundID     string    `json:"round_id"`
	PanelID     string    `json:"panel_id"`
	PanelName   string    `json:"panel_name,omitempty"`
	TeamID      *string   `json:"team_id,omitempty"`
	TeamName    string    `json:"team_name,omitempty"`
	UserID      *string   `json:"user_id,omitempty"`
	UserName    string    `json:"user_name,omitempty"`
	UserEmail   string    `json:"user_email,omitempty"`
	AssignedVia string    `json:"assigned_via"`
	AssignedBy  *string   `json:"assigned_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// FestJudgeMember is returned for the panel judge picker (strictly judge system role).
type FestJudgeMember struct {
	MemberID string `json:"member_id"`
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
}

// JudgeAssignedPanel is the judge-facing view of a panel they are assigned to.
type JudgeAssignedPanel struct {
	EventID    string  `json:"event_id"`
	EventSlug  string  `json:"event_slug"`
	EventName  string  `json:"event_name"`
	TrackID    *string `json:"track_id,omitempty"`
	TrackName  string  `json:"track_name,omitempty"`
	RoundID    string  `json:"round_id"`
	RoundName  string  `json:"round_name"`
	RoundType  string  `json:"round_type"`
	RoundStatus string `json:"round_status"`
	PanelID    string  `json:"panel_id"`
	PanelName  string  `json:"panel_name"`
	Venue      string  `json:"venue"`
	EntryCount int     `json:"entry_count"`
}

// --- Requests & Responses ---

type CreateTrackRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	SortOrder   int    `json:"sort_order,omitempty"`
}

type UpdateTrackRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	SortOrder   *int    `json:"sort_order,omitempty"`
}

type AssignEntriesRequest struct {
	TeamIDs []string `json:"team_ids,omitempty"`
	UserIDs []string `json:"user_ids,omitempty"`
}

type UnmatchedImportRow struct {
	Row    int    `json:"row"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

type TrackImportResult struct {
	AssignedCount        int                  `json:"assigned_count"`
	MovedCount           int                  `json:"moved_count"`
	AlreadyAssignedCount int                  `json:"already_assigned_count"`
	Unmatched            []UnmatchedImportRow `json:"unmatched"`
}

type AssignTracksFromFormRequest struct {
	FormID          string            `json:"form_id"`
	TrackFieldID    string            `json:"track_field_id"`
	TeamNameFieldID string            `json:"team_name_field_id,omitempty"`
	EmailFieldID    string            `json:"email_field_id,omitempty"`
	ValueToTrackMap map[string]string `json:"value_to_track_map,omitempty"` // raw form value -> track_id
	OnlyShortlisted bool              `json:"only_shortlisted,omitempty"`
}

type CreateRoundRequest struct {
	Name               string     `json:"name"`
	Description        string     `json:"description,omitempty"`
	RoundType          string     `json:"round_type,omitempty"`
	TrackID            *string    `json:"track_id,omitempty"`
	FormID             *string    `json:"form_id,omitempty"`
	PreviousRoundID    *string    `json:"previous_round_id,omitempty"`
	RoundOrder         int        `json:"round_order,omitempty"`
	Status             string     `json:"status,omitempty"`
	StartTime          *time.Time `json:"start_time,omitempty"`
	EndTime            *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline *time.Time `json:"submission_deadline,omitempty"`
}

type UpdateRoundRequest struct {
	Name               *string    `json:"name,omitempty"`
	Description        *string    `json:"description,omitempty"`
	RoundType          *string    `json:"round_type,omitempty"`
	TrackID            *string    `json:"track_id,omitempty"`
	FormID             *string    `json:"form_id,omitempty"`
	PreviousRoundID    *string    `json:"previous_round_id,omitempty"`
	RoundOrder         *int       `json:"round_order,omitempty"`
	Status             *string    `json:"status,omitempty"`
	StartTime          *time.Time `json:"start_time,omitempty"`
	EndTime            *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline *time.Time `json:"submission_deadline,omitempty"`
}

type CreatePanelRequest struct {
	Name        string `json:"name"`
	Venue       string `json:"venue,omitempty"`
	Description string `json:"description,omitempty"`
	SortOrder   int    `json:"sort_order,omitempty"`
}

type UpdatePanelRequest struct {
	Name        *string `json:"name,omitempty"`
	Venue       *string `json:"venue,omitempty"`
	Description *string `json:"description,omitempty"`
	SortOrder   *int    `json:"sort_order,omitempty"`
}

type CopyPanelsRequest struct {
	SourceRoundID string `json:"source_round_id"`
}

type AssignJudgesRequest struct {
	UserIDs []string `json:"user_ids"`
}

type AutoDistributeRequest struct {
	Shuffle       bool `json:"shuffle,omitempty"`
	Reset         bool `json:"reset,omitempty"`
	OnlySubmitted bool `json:"only_submitted,omitempty"`
}

type PanelDistributionSummary struct {
	PanelID    string `json:"panel_id"`
	PanelName  string `json:"panel_name"`
	Venue      string `json:"venue"`
	EntryCount int    `json:"entry_count"`
}

type AutoDistributeResult struct {
	RoundID            string                     `json:"round_id"`
	NewlyAssignedCount int                        `json:"newly_assigned_count"`
	TotalAssignedCount int                        `json:"total_assigned_count"`
	SkippedExisting    int                        `json:"skipped_existing"`
	Panels             []PanelDistributionSummary `json:"panels"`
}
