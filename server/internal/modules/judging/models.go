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

	ScoringModeSimple   = "simple"
	ScoringModeWeighted = "weighted"

	QueueStatusWaiting    = "waiting"
	QueueStatusOnCall     = "on_call"
	QueueStatusInProgress = "in_progress"
	QueueStatusCompleted    = "completed"
	QueueStatusSkipped      = "skipped"
	QueueStatusDisqualified = "disqualified"

	ScorecardStatusDraft     = "draft"
	ScorecardStatusSubmitted = "submitted"

	LeaderboardVisibilityOrganisers = "organisers_only"
	LeaderboardVisibilityPublic     = "public"

	RankingMetricAvg = "avg"
	RankingMetricSum = "sum"

	TieBreakerCompetition = "competition"
	TieBreakerDense       = "dense"
	TieBreakerRowNumber   = "row_number"

	ScorecardSourceJudgeUI   = "judge_ui"
	ScorecardSourceCSVUpload = "csv_upload"

	LockReasonManual             = "manual"
	LockReasonAllJudgesSubmitted = "all_judges_submitted"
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
	ErrRubricNotFound       = errors.New("rubric not configured for this round")
	ErrInvalidRubric        = errors.New("rubric must have at least one valid criterion with max_score > 0")
	ErrInvalidScoringMode   = errors.New("scoring_mode must be simple or weighted")
	ErrInvalidQueueStatus   = errors.New("queue_status must be waiting, on_call, in_progress, completed, skipped, or disqualified (and disqualified entries cannot be scored)")
	ErrInvalidScoreValue    = errors.New("criterion score is out of allowed bounds")
	ErrMissingRequiredScore = errors.New("criterion score is required when empty values are not allowed")
	ErrRoundNotActive       = errors.New("scores can only be submitted while the round is active")
	ErrLineupNotPublished   = errors.New("lineup has not been published for this round yet")
	ErrLeaderboardNotPublic = errors.New("leaderboard is not public")
	ErrInvalidLeaderboardCfg = errors.New("invalid leaderboard visibility, ranking_metric, or tie_breaker_mode")
	ErrScoresLocked          = errors.New("scores are locked; an organiser must unlock them before editing")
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
	WaitingRoom string    `json:"waiting_room"`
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
	ID                     string     `json:"id"`
	FestID                 string     `json:"fest_id"`
	EventID                string     `json:"event_id"`
	TrackID                *string    `json:"track_id,omitempty"`
	TrackName              string     `json:"track_name,omitempty"`
	TrackWaitingRoom       string     `json:"track_waiting_room,omitempty"`
	FormID                 *string    `json:"form_id,omitempty"`
	FormTitle              string     `json:"form_title,omitempty"`
	PreviousRoundID        *string    `json:"previous_round_id,omitempty"`
	Name                   string     `json:"name"`
	Description            string     `json:"description"`
	RoundType              string     `json:"round_type"`
	RoundOrder             int        `json:"round_order"`
	Status                 string     `json:"status"`
	StartTime              *time.Time `json:"start_time,omitempty"`
	EndTime                *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline     *time.Time `json:"submission_deadline,omitempty"`
	ExpectedMinutesPerTeam int        `json:"expected_minutes_per_team"`
	OnCallCount            int        `json:"on_call_count"`
	WaitingRoom            string     `json:"waiting_room"`
	LineupPublished        bool       `json:"lineup_published"`
	LeaderboardVisibility  string     `json:"leaderboard_visibility"`
	LeaderboardLive        bool       `json:"leaderboard_live"`
	RankingMetric          string     `json:"ranking_metric"`
	TieBreakerMode         string     `json:"tie_breaker_mode"`
	PublicLeaderboardToken *string    `json:"public_leaderboard_token,omitempty"`
	ScoresLocked           bool       `json:"scores_locked"`
	ScoresLockedBy         *string    `json:"scores_locked_by,omitempty"`
	ScoresLockedAt         *time.Time `json:"scores_locked_at,omitempty"`
	PanelCount             int        `json:"panel_count"`
	AssignedEntryCount     int        `json:"assigned_entry_count"`
	CreatedBy              *string    `json:"created_by,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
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
	ID            string     `json:"id"`
	RoundID       string     `json:"round_id"`
	PanelID       string     `json:"panel_id"`
	PanelName     string     `json:"panel_name,omitempty"`
	TeamID        *string    `json:"team_id,omitempty"`
	TeamName      string     `json:"team_name,omitempty"`
	UserID        *string    `json:"user_id,omitempty"`
	UserName      string     `json:"user_name,omitempty"`
	UserEmail     string     `json:"user_email,omitempty"`
	QueuePosition int        `json:"queue_position"`
	QueueStatus   string     `json:"queue_status"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	ScoresLocked       bool       `json:"scores_locked"`
	ScoresLockedReason string     `json:"scores_locked_reason,omitempty"`
	ScoresLockedBy     *string    `json:"scores_locked_by,omitempty"`
	ScoresLockedAt     *time.Time `json:"scores_locked_at,omitempty"`
	AssignedVia        string     `json:"assigned_via"`
	AssignedBy    *string    `json:"assigned_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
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
	WaitingRoom string `json:"waiting_room,omitempty"`
	SortOrder   int    `json:"sort_order,omitempty"`
}

type UpdateTrackRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	WaitingRoom *string `json:"waiting_room,omitempty"`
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
	Name                   string     `json:"name"`
	Description            string     `json:"description,omitempty"`
	RoundType              string     `json:"round_type,omitempty"`
	TrackID                *string    `json:"track_id,omitempty"`
	FormID                 *string    `json:"form_id,omitempty"`
	PreviousRoundID        *string    `json:"previous_round_id,omitempty"`
	RoundOrder             int        `json:"round_order,omitempty"`
	Status                 string     `json:"status,omitempty"`
	StartTime              *time.Time `json:"start_time,omitempty"`
	EndTime                *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline     *time.Time `json:"submission_deadline,omitempty"`
	ExpectedMinutesPerTeam int        `json:"expected_minutes_per_team,omitempty"`
	OnCallCount            *int       `json:"on_call_count,omitempty"`
	WaitingRoom            string     `json:"waiting_room,omitempty"`
	LineupPublished        bool       `json:"lineup_published,omitempty"`
	LeaderboardVisibility  string     `json:"leaderboard_visibility,omitempty"`
	LeaderboardLive        bool       `json:"leaderboard_live,omitempty"`
	RankingMetric          string     `json:"ranking_metric,omitempty"`
	TieBreakerMode         string     `json:"tie_breaker_mode,omitempty"`
}

type UpdateRoundRequest struct {
	Name                   *string    `json:"name,omitempty"`
	Description            *string    `json:"description,omitempty"`
	RoundType              *string    `json:"round_type,omitempty"`
	TrackID                *string    `json:"track_id,omitempty"`
	FormID                 *string    `json:"form_id,omitempty"`
	PreviousRoundID        *string    `json:"previous_round_id,omitempty"`
	RoundOrder             *int       `json:"round_order,omitempty"`
	Status                 *string    `json:"status,omitempty"`
	StartTime              *time.Time `json:"start_time,omitempty"`
	EndTime                *time.Time `json:"end_time,omitempty"`
	SubmissionDeadline     *time.Time `json:"submission_deadline,omitempty"`
	ExpectedMinutesPerTeam *int       `json:"expected_minutes_per_team,omitempty"`
	OnCallCount            *int       `json:"on_call_count,omitempty"`
	WaitingRoom            *string    `json:"waiting_room,omitempty"`
	LineupPublished        *bool      `json:"lineup_published,omitempty"`
	LeaderboardVisibility  *string    `json:"leaderboard_visibility,omitempty"`
	LeaderboardLive        *bool      `json:"leaderboard_live,omitempty"`
	RankingMetric          *string    `json:"ranking_metric,omitempty"`
	TieBreakerMode         *string    `json:"tie_breaker_mode,omitempty"`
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

// --- Phase 2: Rubrics, Scoring, Lineup/ETA, Round Transfer, Analytics & Leaderboards ---

type RubricCriterion struct {
	ID           string    `json:"id"`
	RubricID     string    `json:"rubric_id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	MinScore     float64   `json:"min_score"`
	MaxScore     float64   `json:"max_score"`
	Weight       float64   `json:"weight"`
	AllowEmpty   bool      `json:"allow_empty"`
	DefaultValue float64   `json:"default_value"`
	SortOrder    int       `json:"sort_order"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Rubric struct {
	ID                string            `json:"id"`
	FestID            string            `json:"fest_id"`
	EventID           string            `json:"event_id"`
	RoundID           string            `json:"round_id"`
	ScoringMode       string            `json:"scoring_mode"` // "simple" | "weighted"
	TargetMaxScore    float64           `json:"target_max_score"`
	AllowEmptyDefault bool              `json:"allow_empty_default"`
	NegativeMarking   bool              `json:"negative_marking"`
	Criteria          []RubricCriterion `json:"criteria"`
	CreatedBy         *string           `json:"created_by,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

type UpsertRubricCriterionInput struct {
	Name         string   `json:"name"`
	Description  string   `json:"description,omitempty"`
	MinScore     *float64 `json:"min_score,omitempty"`
	MaxScore     float64  `json:"max_score"`
	Weight       *float64 `json:"weight,omitempty"`
	AllowEmpty   *bool    `json:"allow_empty,omitempty"`
	DefaultValue *float64 `json:"default_value,omitempty"`
	SortOrder    int      `json:"sort_order,omitempty"`
}

type UpsertRubricRequest struct {
	ScoringMode       string                       `json:"scoring_mode"` // "simple" | "weighted"
	TargetMaxScore    float64                      `json:"target_max_score,omitempty"`
	AllowEmptyDefault bool                         `json:"allow_empty_default,omitempty"`
	NegativeMarking   bool                         `json:"negative_marking,omitempty"`
	Criteria          []UpsertRubricCriterionInput `json:"criteria"`
}

type CopyRubricRequest struct {
	SourceRoundID string `json:"source_round_id"`
}

type CriterionScore struct {
	CriterionID    string   `json:"criterion_id"`
	CriterionName  string   `json:"criterion_name,omitempty"`
	RawValue       *float64 `json:"raw_value"`
	EffectiveValue float64  `json:"effective_value"`
	WasEmpty       bool     `json:"was_empty"`
}

type Scorecard struct {
	ID              string           `json:"id"`
	RoundID         string           `json:"round_id"`
	PanelID         string           `json:"panel_id"`
	PanelEntryID    string           `json:"panel_entry_id"`
	JudgeUserID     string           `json:"judge_user_id"`
	JudgeName       string           `json:"judge_name,omitempty"`
	Source          string           `json:"source"` // "judge_ui" | "csv_upload"
	Status          string           `json:"status"` // "draft" | "submitted"
	TotalScore      float64          `json:"total_score"`
	Notes           string           `json:"notes"`
	StartedAt       *time.Time       `json:"started_at,omitempty"`
	SubmittedAt     *time.Time       `json:"submitted_at,omitempty"`
	DurationSeconds int              `json:"duration_seconds"`
	Criteria        []CriterionScore `json:"criteria"`
	UpdatedAt       time.Time        `json:"updated_at"`
}

type CriterionScoreInput struct {
	CriterionID string   `json:"criterion_id"`
	Value       *float64 `json:"value"` // nil means empty
}

type SubmitScorecardRequest struct {
	Status          string                `json:"status,omitempty"` // "draft" | "submitted" (default "submitted")
	Notes           string                `json:"notes,omitempty"`
	DurationSeconds *int                  `json:"duration_seconds,omitempty"`
	Scores          []CriterionScoreInput `json:"scores"`
}

type PanelScorecardsResponse struct {
	RoundID                string      `json:"round_id"`
	PanelID                string      `json:"panel_id"`
	ExpectedMinutesPerTeam int         `json:"expected_minutes_per_team"`
	Rubric                 *Rubric     `json:"rubric,omitempty"`
	Scorecards             []Scorecard `json:"scorecards"`
}

type TeamMemberContact struct {
	UserID   string `json:"user_id"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	IsLeader bool   `json:"is_leader,omitempty"`
}

type LineupEntry struct {
	PanelEntryID  string              `json:"panel_entry_id"`
	PanelID       string              `json:"panel_id"`
	PanelName     string              `json:"panel_name"`
	Venue         string              `json:"venue"`
	WaitingRoom   string              `json:"waiting_room"`
	TeamID        *string             `json:"team_id,omitempty"`
	TeamName      string              `json:"team_name,omitempty"`
	UserID        *string             `json:"user_id,omitempty"`
	UserName      string              `json:"user_name,omitempty"`
	UserEmail     string              `json:"user_email,omitempty"`
	Members       []TeamMemberContact `json:"members,omitempty"`
	QueuePosition int                 `json:"queue_position"`
	QueueStatus   string              `json:"queue_status"`
	IsOnCall      bool                `json:"is_on_call"`
	ETA           *time.Time          `json:"eta,omitempty"`
	StartedAt     *time.Time          `json:"started_at,omitempty"`
	CompletedAt   *time.Time          `json:"completed_at,omitempty"`
}

type LineupPanel struct {
	PanelID             string        `json:"panel_id"`
	PanelName           string        `json:"panel_name"`
	Venue               string        `json:"venue"`
	WaitingRoom         string        `json:"waiting_room"`
	RemainingCount      int           `json:"remaining_count"`
	EstimatedFinishTime *time.Time    `json:"estimated_finish_time,omitempty"`
	Entries             []LineupEntry `json:"entries"`
}

type RoundLineupResponse struct {
	RoundID                string        `json:"round_id"`
	RoundName              string        `json:"round_name"`
	ExpectedMinutesPerTeam int           `json:"expected_minutes_per_team"`
	OnCallCount            int           `json:"on_call_count"`
	WaitingRoom            string        `json:"waiting_room"`
	LineupPublished        bool          `json:"lineup_published"`
	Panels                 []LineupPanel `json:"panels"`
}

// MyLineupEntry is the restricted participant-facing schedule view (no other teams exposed).
type MyLineupEntry struct {
	RoundID       string     `json:"round_id"`
	RoundName     string     `json:"round_name"`
	PanelName     string     `json:"panel_name"`
	Venue         string     `json:"venue"`
	WaitingRoom   string     `json:"waiting_room,omitempty"`
	QueueStatus   string     `json:"queue_status"`
	IsOnCall      bool       `json:"is_on_call"`
	ETA           *time.Time `json:"eta,omitempty"`
	TeamID        *string    `json:"team_id,omitempty"`
	TeamName      string     `json:"team_name,omitempty"`
}

type ReorderQueueRequest struct {
	EntryIDs []string `json:"entry_ids"` // ordered list of judging_panel_entries.id
}

type UpdateQueueStatusRequest struct {
	QueueStatus string `json:"queue_status"` // waiting | on_call | in_progress | completed | skipped
}

type AdvanceEntriesRequest struct {
	SourceRoundID string   `json:"source_round_id"`
	TopN          int      `json:"top_n,omitempty"`           // advance top-N from source round leaderboard
	TeamIDs       []string `json:"team_ids,omitempty"`        // OR explicit team IDs
	UserIDs       []string `json:"user_ids,omitempty"`        // OR explicit user IDs (solo)
	TargetPanelID *string  `json:"target_panel_id,omitempty"` // optional: place directly in a panel; otherwise auto-distribute
}

type AdvanceEntriesResult struct {
	TargetRoundID string `json:"target_round_id"`
	MovedCount    int    `json:"moved_count"`
}

type LeaderboardEntry struct {
	Rank            int                `json:"rank"`
	TeamID          *string            `json:"team_id,omitempty"`
	TeamName        string             `json:"team_name,omitempty"`
	UserID          *string            `json:"user_id,omitempty"`
	UserName        string             `json:"user_name,omitempty"`
	PanelID         string             `json:"panel_id,omitempty"`
	PanelName       string             `json:"panel_name,omitempty"`
	TrackID         *string            `json:"track_id,omitempty"`
	TrackName       string             `json:"track_name,omitempty"`
	AvgScore        float64            `json:"avg_score"`
	AggregatedScore float64            `json:"aggregated_score"`
	Percentile      float64            `json:"percentile"`
	JudgeCount      int                `json:"judge_count"`
	CriterionAvgs   map[string]float64 `json:"criterion_avgs,omitempty"`
}

type LeaderboardResponse struct {
	Scope          string             `json:"scope"` // "round" | "track"
	RoundID        string             `json:"round_id,omitempty"`
	RoundName      string             `json:"round_name,omitempty"`
	TrackID        string             `json:"track_id,omitempty"`
	TrackName      string             `json:"track_name,omitempty"`
	Visibility     string             `json:"visibility"`
	IsLive         bool               `json:"is_live"`
	RankingMetric  string             `json:"ranking_metric"`
	TieBreakerMode string             `json:"tie_breaker_mode"`
	UpdatedAt      time.Time          `json:"updated_at"`
	Entries        []LeaderboardEntry `json:"entries"`
}

type JudgeCriterionAvg struct {
	CriterionID   string  `json:"criterion_id"`
	CriterionName string  `json:"criterion_name"`
	AvgScore      float64 `json:"avg_score"`
	SampleCount   int     `json:"sample_count"`
}

type JudgeAnalyticsRow struct {
	JudgeUserID       string              `json:"judge_user_id"`
	JudgeName         string              `json:"judge_name"`
	JudgeEmail        string              `json:"judge_email"`
	TeamsScored       int                 `json:"teams_scored"`
	AvgScoringSeconds float64             `json:"avg_scoring_seconds"`
	OverallAvgScore   float64             `json:"overall_avg_score"`
	ByCriterion       []JudgeCriterionAvg `json:"by_criterion"`
}

type RoundAnalyticsResponse struct {
	RoundID            string              `json:"round_id"`
	RoundName          string              `json:"round_name"`
	TotalEntries       int                 `json:"total_entries"`
	ScoredEntries      int                 `json:"scored_entries"`
	TotalScorecards    int                 `json:"total_scorecards"`
	OverallAvgScore    float64             `json:"overall_avg_score"`
	OverallAvgDuration float64             `json:"overall_avg_duration_seconds"`
	Entries            []LeaderboardEntry  `json:"entries"`
	Judges             []JudgeAnalyticsRow `json:"judges"`
}

// --- Phase 3: Locking, CSV Score Upload, Exports & Audit Logs ---

type SetLockRequest struct {
	Locked bool `json:"locked"`
}

type LockResult struct {
	Scope         string `json:"scope"` // "entry" | "round" | "track" | "event" | "fest"
	TargetID      string `json:"target_id"`
	Locked        bool   `json:"locked"`
	AffectedCount int64  `json:"affected_count"`
}

type CSVScoreImportOptions struct {
	EntryColumn       string            `json:"entry_column"`
	JudgeColumn       string            `json:"judge_column,omitempty"`
	ColumnToCriterion map[string]string `json:"column_to_criterion"` // csv column header -> criterion_id
	OverrideLocked    bool              `json:"override_locked,omitempty"`
}

type CSVScoreImportResult struct {
	ImportedCount  int                  `json:"imported_count"`
	SubmittedCount int                  `json:"submitted_count"`
	DraftCount     int                  `json:"draft_count"`
	Errors         []UnmatchedImportRow `json:"errors"`
}

type JudgingAuditLogEntry struct {
	ID          string    `json:"id"`
	ActorID     *string   `json:"actor_id,omitempty"`
	ActorEmail  string    `json:"actor_email,omitempty"`
	Action      string    `json:"action"`
	TargetType  string    `json:"target_type"`
	TargetID    *string   `json:"target_id,omitempty"`
	Description string    `json:"description"`
	Metadata    any       `json:"metadata,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}
