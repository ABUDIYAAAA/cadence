package checkins

import (
	"errors"
	"fmt"
	"time"
)

const (
	ScanModeIndividual = "individual"
	ScanModeTeamLeader = "team_leader"

	CodeModeStatic   = "static"
	CodeModeRotating = "rotating"

	MethodScan       = "scan"
	MethodTeamLeader = "team_leader"
	MethodSelfCode   = "self_code"
)

var (
	ErrGateNotFound      = errors.New("check-in gate not found")
	ErrGateInactive      = errors.New("this check-in gate is not active")
	ErrGateClosed        = errors.New("this check-in gate is outside its open time window")
	ErrInvalidGateName   = errors.New("gate name must be between 2 and 120 characters")
	ErrInvalidScanMode   = errors.New("scan_mode must be individual or team_leader")
	ErrInvalidGateWindow = errors.New("closes_at must be after opens_at")
	ErrInvalidCodeMode   = errors.New("code_mode must be static or rotating")
	ErrInvalidTicket     = errors.New("invalid or tampered check-in ticket")
	ErrRecordNotFound    = errors.New("check-in record not found")
	ErrWrongFestTicket   = errors.New("ticket does not belong to this fest")
	ErrInvalidGateCode   = errors.New("invalid or expired check-in code")
	ErrSelfCheckinOff    = errors.New("self check-in is not enabled for this gate")
	ErrPrerequisiteCycle = errors.New("prerequisite gate cannot create a cycle")
	ErrTeamEventRequired = errors.New("team_leader scan mode requires the gate to be linked to an event")
	ErrNotInTeam         = errors.New("user is not a member of any team in this event")
	ErrForbidden         = errors.New("insufficient permissions for check-in operation")
	ErrTooManyAttempts   = errors.New("too many self check-in attempts; please wait and try again")
)

// PrerequisiteNotMetError names the exact gate the user must complete first.
type PrerequisiteNotMetError struct {
	RequiredGateID   string
	RequiredGateName string
}

func (e *PrerequisiteNotMetError) Error() string {
	return fmt.Sprintf("must check in at '%s' first", e.RequiredGateName)
}

type Gate struct {
	ID                  string     `json:"id"`
	FestID              string     `json:"fest_id"`
	Name                string     `json:"name"`
	Description         string     `json:"description"`
	ScanMode            string     `json:"scan_mode"`
	RequiresGateID      *string    `json:"requires_gate_id,omitempty"`
	RequiresGateName    string     `json:"requires_gate_name,omitempty"`
	EventID             *string    `json:"event_id,omitempty"`
	TimelineItemID      *string    `json:"timeline_item_id,omitempty"`
	TaskID              *string    `json:"task_id,omitempty"`
	AllowSelfCheckin    bool       `json:"allow_self_checkin"`
	IsActive            bool       `json:"is_active"`
	CodeMode            string     `json:"code_mode"`
	StaticCode          *string    `json:"-"`
	RotatingSecret      *string    `json:"-"`
	CodeRotationSeconds int        `json:"code_rotation_seconds"`
	OpensAt             *time.Time `json:"opens_at,omitempty"`
	ClosesAt            *time.Time `json:"closes_at,omitempty"`
	CheckedInCount      int        `json:"checked_in_count"`
	CreatedBy           *string    `json:"created_by,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// AvailableGate is the restricted view returned to participants/users for self check-in gates only.
type AvailableGate struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	RequiresGateID   *string    `json:"requires_gate_id,omitempty"`
	RequiresGateName string     `json:"requires_gate_name,omitempty"`
	EventID          *string    `json:"event_id,omitempty"`
	TimelineItemID   *string    `json:"timeline_item_id,omitempty"`
	TaskID           *string    `json:"task_id,omitempty"`
	CodeMode         string     `json:"code_mode"`
	OpensAt          *time.Time `json:"opens_at,omitempty"`
	ClosesAt         *time.Time `json:"closes_at,omitempty"`
	AlreadyCheckedIn bool       `json:"already_checked_in"`
	CheckedInAt      *time.Time `json:"checked_in_at,omitempty"`
}

type GateCodeResponse struct {
	GateID    string     `json:"gate_id"`
	CodeMode  string     `json:"code_mode"`
	Code      string     `json:"code"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type Record struct {
	ID          string    `json:"id"`
	FestID      string    `json:"fest_id"`
	GateID      string    `json:"gate_id"`
	GateName    string    `json:"gate_name,omitempty"`
	UserID      string    `json:"user_id"`
	UserName    string    `json:"user_name"`
	UserEmail   string    `json:"user_email"`
	MemberID    *string   `json:"member_id,omitempty"`
	TeamID      *string   `json:"team_id,omitempty"`
	TeamName    string    `json:"team_name,omitempty"`
	Method      string    `json:"method"`
	ScannedBy   *string   `json:"scanned_by,omitempty"`
	ScannerName string    `json:"scanner_name,omitempty"`
	CheckedInAt time.Time `json:"checked_in_at"`
}

type ScanMemberOutcome struct {
	UserID           string    `json:"user_id"`
	UserName         string    `json:"user_name"`
	UserEmail        string    `json:"user_email"`
	AlreadyCheckedIn bool      `json:"already_checked_in"`
	CheckedInAt      time.Time `json:"checked_in_at"`
}

type ScanResult struct {
	GateID           string              `json:"gate_id"`
	GateName         string              `json:"gate_name"`
	ScanMode         string              `json:"scan_mode"`
	Method           string              `json:"method"`
	TeamID           *string             `json:"team_id,omitempty"`
	TeamName         string              `json:"team_name,omitempty"`
	NewlyCheckedIn   int                 `json:"newly_checked_in"`
	AlreadyCheckedIn int                 `json:"already_checked_in"`
	Members          []ScanMemberOutcome `json:"members"`
}

type TicketResponse struct {
	FestID   string `json:"fest_id"`
	FestSlug string `json:"fest_slug"`
	UserID   string `json:"user_id"`
	MemberID string `json:"member_id"`
	Ticket   string `json:"ticket"`
}

type HourlyBucket struct {
	Hour  time.Time `json:"hour"`
	Count int       `json:"count"`
}

type TeamCheckinStatus struct {
	TeamID         string `json:"team_id"`
	TeamName       string `json:"team_name"`
	TotalMembers   int    `json:"total_members"`
	CheckedInCount int    `json:"checked_in_count"`
	Status         string `json:"status"` // "complete" | "partial" | "pending"
}

type GateAnalytics struct {
	GateID           string              `json:"gate_id"`
	GateName         string              `json:"gate_name"`
	ScanMode         string              `json:"scan_mode"`
	TotalCheckedIn   int                 `json:"total_checked_in"`
	UniqueUsers      int                 `json:"unique_users"`
	UniqueTeams      int                 `json:"unique_teams"`
	ByMethod         map[string]int      `json:"by_method"`
	HourlyThroughput []HourlyBucket      `json:"hourly_throughput"`
	Teams            []TeamCheckinStatus `json:"teams,omitempty"`
}

type GateSummaryRow struct {
	GateID         string `json:"gate_id"`
	GateName       string `json:"gate_name"`
	ScanMode       string `json:"scan_mode"`
	TotalCheckedIn int    `json:"total_checked_in"`
	UniqueTeams    int    `json:"unique_teams"`
	IsActive       bool   `json:"is_active"`
}

type FestCheckinAnalytics struct {
	FestID         string           `json:"fest_id"`
	TotalGates     int              `json:"total_gates"`
	TotalCheckins  int              `json:"total_checkins"`
	UniqueUsers    int              `json:"unique_users"`
	Gates          []GateSummaryRow `json:"gates"`
}

// --- Requests ---

type CreateGateRequest struct {
	Name                string     `json:"name"`
	Description         string     `json:"description,omitempty"`
	ScanMode            string     `json:"scan_mode,omitempty"`
	RequiresGateID      *string    `json:"requires_gate_id,omitempty"`
	EventID             *string    `json:"event_id,omitempty"`
	TimelineItemID      *string    `json:"timeline_item_id,omitempty"`
	TaskID              *string    `json:"task_id,omitempty"`
	AllowSelfCheckin    bool       `json:"allow_self_checkin,omitempty"`
	IsActive            *bool      `json:"is_active,omitempty"`
	CodeMode            string     `json:"code_mode,omitempty"`
	CodeRotationSeconds int        `json:"code_rotation_seconds,omitempty"`
	OpensAt             *time.Time `json:"opens_at,omitempty"`
	ClosesAt            *time.Time `json:"closes_at,omitempty"`
}

type UpdateGateRequest struct {
	Name                *string    `json:"name,omitempty"`
	Description         *string    `json:"description,omitempty"`
	ScanMode            *string    `json:"scan_mode,omitempty"`
	RequiresGateID      *string    `json:"requires_gate_id,omitempty"`
	EventID             *string    `json:"event_id,omitempty"`
	TimelineItemID      *string    `json:"timeline_item_id,omitempty"`
	TaskID              *string    `json:"task_id,omitempty"`
	AllowSelfCheckin    *bool      `json:"allow_self_checkin,omitempty"`
	IsActive            *bool      `json:"is_active,omitempty"`
	CodeMode            *string    `json:"code_mode,omitempty"`
	CodeRotationSeconds *int       `json:"code_rotation_seconds,omitempty"`
	OpensAt             *time.Time `json:"opens_at,omitempty"`
	ClosesAt            *time.Time `json:"closes_at,omitempty"`
}

type ScanRequest struct {
	Ticket string `json:"ticket"`
}

type SelfCheckinRequest struct {
	GateID string `json:"gate_id"`
	Code   string `json:"code"`
}
