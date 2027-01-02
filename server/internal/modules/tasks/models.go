package tasks

import "time"

const (
	StatusTodo       = "todo"
	StatusInProgress = "in_progress"
	StatusBlocked    = "blocked"
	StatusDone       = "done"
	StatusCancelled  = "cancelled"

	PriorityLow    = "low"
	PriorityMedium = "medium"
	PriorityHigh   = "high"
	PriorityUrgent = "urgent"

	BudgetTypeIncome  = "income"
	BudgetTypeExpense = "expense"
)

type Task struct {
	ID           string
	FestID       string
	Title        string
	Description  string
	Status       string
	Priority     string
	Deadline     *time.Time
	LinkedType   *string
	LinkedID     *string
	DepartmentID *string
	BudgetType   *string
	BudgetAmount *float64
	ActualAmount *float64
	CompletedAt  *time.Time
	CompletedBy  *string
	CreatedBy    string
	Assignees    []Assignee
	Subtasks     []Subtask
	CommentCount int
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Assignee struct {
	MemberID   string
	UserID     *string
	Email      string
	Name       *string
	AssignedAt time.Time
}

type Subtask struct {
	ID          string
	TaskID      string
	Title       string
	IsCompleted bool
	CompletedAt *time.Time
	CompletedBy *string
	SortOrder   int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type Comment struct {
	ID               string
	TaskID           string
	AuthorID         string
	AuthorEmail      string
	AuthorName       string
	Body             string
	MentionedUserIDs []string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type ListFilter struct {
	Status           string
	Priority         string
	AssigneeMemberID string
	LinkedType       string
	LinkedID         string
	DepartmentID     string
	OnlyUserID       string
	Limit            int
	Offset           int
}
