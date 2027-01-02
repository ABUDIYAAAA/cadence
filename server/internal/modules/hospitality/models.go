package hospitality

import (
	"errors"
	"time"
)

const (
	GuestStatusExpected  = "expected"
	GuestStatusArrived   = "arrived"
	GuestStatusDeparted  = "departed"
	GuestStatusCancelled = "cancelled"

	TimelineStatusPlanned    = "planned"
	TimelineStatusInProgress = "in_progress"
	TimelineStatusCompleted  = "completed"
	TimelineStatusCancelled  = "cancelled"

	BudgetTypeExpense = "expense"
	BudgetTypeIncome  = "income"

	BudgetStatusPendingApproval = "pending_approval"
	BudgetStatusNeedsRevision   = "needs_revision"
	BudgetStatusApproved        = "approved"
	BudgetStatusRejected        = "rejected"
)

var (
	ErrForbidden              = errors.New("insufficient permissions for hospitality operation")
	ErrGuestNotFound          = errors.New("hospitality guest not found")
	ErrPOCNotFound            = errors.New("guest POC not found")
	ErrPOCNotEligible         = errors.New("POC must be a fest organiser or volunteer")
	ErrDuplicatePOC           = errors.New("this member is already assigned as a POC for this guest")
	ErrTimelineItemNotFound   = errors.New("guest timeline item not found")
	ErrBudgetItemNotFound     = errors.New("guest budget item not found")
	ErrInvalidGuestName       = errors.New("guest name must be between 2 and 160 characters")
	ErrInvalidGuestStatus     = errors.New("status must be expected, arrived, departed, or cancelled")
	ErrInvalidTimelineTitle   = errors.New("timeline title must be between 2 and 200 characters")
	ErrInvalidTimelineStatus  = errors.New("status must be planned, in_progress, completed, or cancelled")
	ErrInvalidTimelineTime    = errors.New("scheduled_at is required and end_at must be on or after scheduled_at")
	ErrInvalidBudgetTitle     = errors.New("budget item title must be between 2 and 200 characters")
	ErrInvalidBudgetEntryType = errors.New("entry_type must be expense or income")
	ErrInvalidBudgetAmount    = errors.New("amount must be >= 0")
	ErrBudgetAlreadyApproved  = errors.New("approved budget items cannot be edited or deleted")
	ErrBudgetNotReviewable    = errors.New("budget item is not awaiting approval or revision")
)

type Guest struct {
	ID            string         `json:"id"`
	FestID        string         `json:"fest_id"`
	EventID       *string        `json:"event_id,omitempty"`
	Name          string         `json:"name"`
	RoleTitle     string         `json:"role_title"`
	Organization  string         `json:"organization"`
	Phone         string         `json:"phone"`
	Email         string         `json:"email"`
	ArrivingAt    *time.Time     `json:"arriving_at,omitempty"`
	DepartingAt   *time.Time     `json:"departing_at,omitempty"`
	TravelMode    string         `json:"travel_mode"`
	TravelDetails string         `json:"travel_details"`
	Accommodation string         `json:"accommodation"`
	Notes         string         `json:"notes"`
	Status        string         `json:"status"`
	POCs          []GuestPOC     `json:"pocs"`
	POCCount      int            `json:"poc_count"`
	CreatedBy     *string        `json:"created_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

type GuestPOC struct {
	ID         string    `json:"id"`
	FestID     string    `json:"fest_id"`
	GuestID    string    `json:"guest_id"`
	MemberID   string    `json:"member_id"`
	UserID     *string   `json:"user_id,omitempty"`
	MemberName string    `json:"member_name"`
	Phone      string    `json:"phone"`
	WhatsApp   string    `json:"whatsapp"`
	AltPhone   string    `json:"alt_phone"`
	Email      string    `json:"email"`
	ShiftNotes string    `json:"shift_notes"`
	IsPrimary  bool      `json:"is_primary"`
	AssignedBy *string   `json:"assigned_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type TimelineItem struct {
	ID          string     `json:"id"`
	FestID      string     `json:"fest_id"`
	GuestID     string     `json:"guest_id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Location    string     `json:"location"`
	ScheduledAt time.Time  `json:"scheduled_at"`
	EndAt       *time.Time `json:"end_at,omitempty"`
	Status      string     `json:"status"`
	SortOrder   int        `json:"sort_order"`
	CreatedBy   *string    `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type BudgetItem struct {
	ID            string     `json:"id"`
	FestID        string     `json:"fest_id"`
	GuestID       string     `json:"guest_id"`
	GuestName     string     `json:"guest_name,omitempty"`
	Title         string     `json:"title"`
	EntryType     string     `json:"entry_type"`
	Amount        float64    `json:"amount"`
	Reason        string     `json:"reason"`
	ProofURL      *string    `json:"proof_url,omitempty"`
	Status        string     `json:"status"`
	ReviewComment *string    `json:"review_comment,omitempty"`
	CreatedBy     *string    `json:"created_by,omitempty"`
	ReviewedBy    *string    `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	PnLEntryID    *string    `json:"pnl_entry_id,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// --- Requests ---

type CreateGuestRequest struct {
	EventID       *string    `json:"event_id,omitempty"`
	Name          string     `json:"name"`
	RoleTitle     string     `json:"role_title,omitempty"`
	Organization  string     `json:"organization,omitempty"`
	Phone         string     `json:"phone,omitempty"`
	Email         string     `json:"email,omitempty"`
	ArrivingAt    *time.Time `json:"arriving_at,omitempty"`
	DepartingAt   *time.Time `json:"departing_at,omitempty"`
	TravelMode    string     `json:"travel_mode,omitempty"`
	TravelDetails string     `json:"travel_details,omitempty"`
	Accommodation string     `json:"accommodation,omitempty"`
	Notes         string     `json:"notes,omitempty"`
	Status        string     `json:"status,omitempty"`
}

type UpdateGuestRequest struct {
	EventID       *string    `json:"event_id,omitempty"`
	Name          *string    `json:"name,omitempty"`
	RoleTitle     *string    `json:"role_title,omitempty"`
	Organization  *string    `json:"organization,omitempty"`
	Phone         *string    `json:"phone,omitempty"`
	Email         *string    `json:"email,omitempty"`
	ArrivingAt    *time.Time `json:"arriving_at,omitempty"`
	DepartingAt   *time.Time `json:"departing_at,omitempty"`
	TravelMode    *string    `json:"travel_mode,omitempty"`
	TravelDetails *string    `json:"travel_details,omitempty"`
	Accommodation *string    `json:"accommodation,omitempty"`
	Notes         *string    `json:"notes,omitempty"`
	Status        *string    `json:"status,omitempty"`
}

type AssignPOCRequest struct {
	MemberID   string `json:"member_id"`
	Phone      string `json:"phone,omitempty"`
	WhatsApp   string `json:"whatsapp,omitempty"`
	AltPhone   string `json:"alt_phone,omitempty"`
	Email      string `json:"email,omitempty"`
	ShiftNotes string `json:"shift_notes,omitempty"`
	IsPrimary  bool   `json:"is_primary,omitempty"`
}

type UpdatePOCRequest struct {
	Phone      *string `json:"phone,omitempty"`
	WhatsApp   *string `json:"whatsapp,omitempty"`
	AltPhone   *string `json:"alt_phone,omitempty"`
	Email      *string `json:"email,omitempty"`
	ShiftNotes *string `json:"shift_notes,omitempty"`
	IsPrimary  *bool   `json:"is_primary,omitempty"`
}

type CreateTimelineItemRequest struct {
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Location    string     `json:"location,omitempty"`
	ScheduledAt time.Time  `json:"scheduled_at"`
	EndAt       *time.Time `json:"end_at,omitempty"`
	Status      string     `json:"status,omitempty"`
	SortOrder   int        `json:"sort_order,omitempty"`
}

type UpdateTimelineItemRequest struct {
	Title       *string    `json:"title,omitempty"`
	Description *string    `json:"description,omitempty"`
	Location    *string    `json:"location,omitempty"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty"`
	EndAt       *time.Time `json:"end_at,omitempty"`
	Status      *string    `json:"status,omitempty"`
	SortOrder   *int       `json:"sort_order,omitempty"`
}

type CreateBudgetItemRequest struct {
	Title     string  `json:"title"`
	EntryType string  `json:"entry_type,omitempty"`
	Amount    float64 `json:"amount"`
	Reason    string  `json:"reason"`
	ProofURL  *string `json:"proof_url,omitempty"`
}

type UpdateBudgetItemRequest struct {
	Title     *string  `json:"title,omitempty"`
	EntryType *string  `json:"entry_type,omitempty"`
	Amount    *float64 `json:"amount,omitempty"`
	Reason    *string  `json:"reason,omitempty"`
	ProofURL  *string  `json:"proof_url,omitempty"`
}

type ReviewBudgetItemRequest struct {
	Comment string `json:"comment"`
}
