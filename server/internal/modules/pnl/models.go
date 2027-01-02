package pnl

import (
	"errors"
	"time"
)

const (
	EntryTypeIncome  = "income"
	EntryTypeExpense = "expense"

	ReimbursementNotApplicable = "not_applicable"
	ReimbursementPending       = "pending"
	ReimbursementReimbursed    = "reimbursed"
)

var (
	ErrEntryNotFound        = errors.New("P&L entry not found")
	ErrForbidden            = errors.New("insufficient permissions for P&L sheet")
	ErrInvalidEntryType     = errors.New("entry_type must be income or expense")
	ErrInvalidTitle         = errors.New("title must be between 2 and 200 characters")
	ErrInvalidAmount        = errors.New("amount must be >= 0")
	ErrInvalidReimbursement = errors.New("reimbursement_status must be not_applicable, pending, or reimbursed")
	ErrLinkedBudgetItem     = errors.New("cannot edit or delete a P&L entry linked to an approved budget item")
)

type Entry struct {
	ID                  string    `json:"id"`
	FestID              string    `json:"fest_id"`
	TaskID              *string   `json:"task_id,omitempty"`
	EntryType           string    `json:"entry_type"`
	Title               string    `json:"title"`
	Category            string    `json:"category"`
	Description         string    `json:"description"`
	BudgetAmount        *float64  `json:"budget_amount,omitempty"`
	ActualAmount        float64   `json:"actual_amount"`
	ProofURL            *string   `json:"proof_url,omitempty"`
	IncurredByMemberID  *string   `json:"incurred_by_member_id,omitempty"`
	IncurredByEmail     *string   `json:"incurred_by_email,omitempty"`
	IncurredByName      *string   `json:"incurred_by_name,omitempty"`
	IncurredAt          time.Time `json:"incurred_at"`
	ReimbursementStatus string    `json:"reimbursement_status"`
	CreatedBy           *string   `json:"created_by,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type ListFilter struct {
	EntryType           string
	Category            string
	TaskID              string
	ReimbursementStatus string
	Limit               int
	Offset              int
}

type EntriesResponse struct {
	Entries []Entry `json:"entries"`
	Limit   int     `json:"limit"`
	Offset  int     `json:"offset"`
}

type CreateEntryRequest struct {
	EntryType           string     `json:"entry_type"`
	Title               string     `json:"title"`
	Category            string     `json:"category,omitempty"`
	Description         string     `json:"description,omitempty"`
	BudgetAmount        *float64   `json:"budget_amount,omitempty"`
	ActualAmount        float64    `json:"actual_amount"`
	ProofURL            *string    `json:"proof_url,omitempty"`
	IncurredByMemberID  *string    `json:"incurred_by_member_id,omitempty"`
	IncurredAt          *time.Time `json:"incurred_at,omitempty"`
	ReimbursementStatus string     `json:"reimbursement_status,omitempty"`
	TaskID              *string    `json:"task_id,omitempty"`
}

type UpdateEntryRequest struct {
	EntryType           *string    `json:"entry_type,omitempty"`
	Title               *string    `json:"title,omitempty"`
	Category            *string    `json:"category,omitempty"`
	Description         *string    `json:"description,omitempty"`
	BudgetAmount        *float64   `json:"budget_amount,omitempty"`
	ActualAmount        *float64   `json:"actual_amount,omitempty"`
	ProofURL            *string    `json:"proof_url,omitempty"`
	IncurredByMemberID  *string    `json:"incurred_by_member_id,omitempty"`
	IncurredAt          *time.Time `json:"incurred_at,omitempty"`
	ReimbursementStatus *string    `json:"reimbursement_status,omitempty"`
}

type CategorySummary struct {
	Category     string  `json:"category"`
	EntryType    string  `json:"entry_type"`
	BudgetTotal  float64 `json:"budget_total"`
	ActualTotal  float64 `json:"actual_total"`
	EntriesCount int     `json:"entries_count"`
}

type SummaryResponse struct {
	BudgetedIncome       float64           `json:"budgeted_income"`
	BudgetedExpense      float64           `json:"budgeted_expense"`
	ActualIncome         float64           `json:"actual_income"`
	ActualExpense        float64           `json:"actual_expense"`
	NetBudgeted          float64           `json:"net_budgeted"`
	NetActual            float64           `json:"net_actual"`
	PendingReimbursement float64           `json:"pending_reimbursement"`
	TotalEntries         int               `json:"total_entries"`
	Categories           []CategorySummary `json:"categories"`
}
