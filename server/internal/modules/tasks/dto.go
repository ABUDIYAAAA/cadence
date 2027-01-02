package tasks

import "time"

type CreateSubtaskItem struct {
	Title     string `json:"title"`
	SortOrder int    `json:"sort_order,omitempty"`
}

type CreateTaskRequest struct {
	Title             string              `json:"title"`
	Description       string              `json:"description"`
	Status            string              `json:"status,omitempty"`
	Priority          string              `json:"priority,omitempty"`
	Deadline          *time.Time          `json:"deadline,omitempty"`
	LinkedType        *string             `json:"linked_type,omitempty"`
	LinkedID          *string             `json:"linked_id,omitempty"`
	DepartmentID      *string             `json:"department_id,omitempty"`
	BudgetType        *string             `json:"budget_type,omitempty"`
	BudgetAmount      *float64            `json:"budget_amount,omitempty"`
	ActualAmount      *float64            `json:"actual_amount,omitempty"`
	AssigneeMemberIDs []string            `json:"assignee_member_ids,omitempty"`
	Subtasks          []CreateSubtaskItem `json:"subtasks,omitempty"`
}

type UpdateTaskRequest struct {
	Title             *string    `json:"title,omitempty"`
	Description       *string    `json:"description,omitempty"`
	Status            *string    `json:"status,omitempty"`
	Priority          *string    `json:"priority,omitempty"`
	Deadline          *time.Time `json:"deadline,omitempty"`
	LinkedType        *string    `json:"linked_type,omitempty"`
	LinkedID          *string    `json:"linked_id,omitempty"`
	DepartmentID      *string    `json:"department_id,omitempty"`
	BudgetType        *string    `json:"budget_type,omitempty"`
	BudgetAmount      *float64   `json:"budget_amount,omitempty"`
	ActualAmount      *float64   `json:"actual_amount,omitempty"`
	AssigneeMemberIDs []string   `json:"assignee_member_ids,omitempty"`

	HasDeadline   bool `json:"-"`
	HasLink       bool `json:"-"`
	HasDepartment bool `json:"-"`
	HasAssignees  bool `json:"-"`
}

// UpdateTaskFinanceRequest lets task assignees or organisers report spent/received amounts
// and optionally attach receipt proof URLs, syncing directly to the central P&L sheet.
type UpdateTaskFinanceRequest struct {
	ActualAmount float64 `json:"actual_amount"`
	ProofURL     *string `json:"proof_url,omitempty"`
	Note         string  `json:"note,omitempty"`
}

type UpdateSubtaskRequest struct {
	Title       *string `json:"title,omitempty"`
	IsCompleted *bool   `json:"is_completed,omitempty"`
	SortOrder   *int    `json:"sort_order,omitempty"`
}

type CreateCommentRequest struct {
	Body             string   `json:"body"`
	MentionedUserIDs []string `json:"mentioned_user_ids,omitempty"`
}

type AssigneeResponse struct {
	MemberID   string    `json:"member_id"`
	UserID     *string   `json:"user_id,omitempty"`
	Email      string    `json:"email"`
	Name       *string   `json:"name,omitempty"`
	AssignedAt time.Time `json:"assigned_at"`
}

type SubtaskResponse struct {
	ID          string     `json:"id"`
	TaskID      string     `json:"task_id"`
	Title       string     `json:"title"`
	IsCompleted bool       `json:"is_completed"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	CompletedBy *string    `json:"completed_by,omitempty"`
	SortOrder   int        `json:"sort_order"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type CommentResponse struct {
	ID               string    `json:"id"`
	TaskID           string    `json:"task_id"`
	AuthorID         string    `json:"author_id"`
	AuthorEmail      string    `json:"author_email"`
	AuthorName       string    `json:"author_name"`
	Body             string    `json:"body"`
	MentionedUserIDs []string  `json:"mentioned_user_ids"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type TaskResponse struct {
	ID           string             `json:"id"`
	FestID       string             `json:"fest_id"`
	Title        string             `json:"title"`
	Description  string             `json:"description"`
	Status       string             `json:"status"`
	Priority     string             `json:"priority"`
	Deadline     *time.Time         `json:"deadline"`
	LinkedType   *string            `json:"linked_type,omitempty"`
	LinkedID     *string            `json:"linked_id,omitempty"`
	DepartmentID *string            `json:"department_id,omitempty"`
	BudgetType   *string            `json:"budget_type,omitempty"`
	BudgetAmount *float64           `json:"budget_amount,omitempty"`
	ActualAmount *float64           `json:"actual_amount,omitempty"`
	CompletedAt  *time.Time         `json:"completed_at,omitempty"`
	CompletedBy  *string            `json:"completed_by,omitempty"`
	CreatedBy    string             `json:"created_by"`
	Assignees    []AssigneeResponse `json:"assignees"`
	Subtasks     []SubtaskResponse  `json:"subtasks"`
	CommentCount int                `json:"comment_count"`
	CreatedAt    time.Time          `json:"created_at"`
	UpdatedAt    time.Time          `json:"updated_at"`
}

type TasksResponse struct {
	Tasks  []TaskResponse `json:"tasks"`
	Limit  int            `json:"limit"`
	Offset int            `json:"offset"`
}

type CommentsResponse struct {
	Comments []CommentResponse `json:"comments"`
	Limit    int               `json:"limit"`
	Offset   int               `json:"offset"`
}
