package departments

import (
	"errors"
	"time"
)

var (
	ErrDepartmentNotFound = errors.New("department not found")
	ErrSlugTaken          = errors.New("a department with this slug already exists in this fest")
	ErrInvalidName        = errors.New("department name must be between 2 and 80 characters")
	ErrInvalidMember      = errors.New("member does not belong to this fest")
)

type DepartmentHead struct {
	MemberID string  `json:"member_id"`
	UserID   *string `json:"user_id,omitempty"`
	Email    string  `json:"email"`
	Name     string  `json:"name"`
}

type Department struct {
	ID          string           `json:"id"`
	FestID      string           `json:"fest_id"`
	Name        string           `json:"name"`
	Slug        string           `json:"slug"`
	Description string           `json:"description"`
	Color       string           `json:"color"`
	MemberCount int              `json:"member_count"`
	Heads       []DepartmentHead `json:"heads"`
	Members     []Member         `json:"members,omitempty"`
	CreatedBy   *string          `json:"created_by,omitempty"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

type Member struct {
	DepartmentID string    `json:"department_id,omitempty"`
	MemberID     string    `json:"member_id"`
	UserID       *string   `json:"user_id,omitempty"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	IsHead       bool      `json:"is_head"`
	AddedBy      *string   `json:"added_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type DepartmentAnalytics struct {
	DepartmentID   string           `json:"department_id"`
	Name           string           `json:"name"`
	Slug           string           `json:"slug"`
	Color          string           `json:"color"`
	MemberCount    int              `json:"member_count"`
	HeadCount      int              `json:"head_count"`
	Heads          []DepartmentHead `json:"heads"`
	TotalTasks     int              `json:"total_tasks"`
	TodoTasks      int              `json:"todo_tasks"`
	InProgress     int              `json:"in_progress_tasks"`
	DoneTasks      int              `json:"done_tasks"`
	OverdueTasks   int              `json:"overdue_tasks"`
	CompletionRate float64          `json:"completion_rate"`
}

type CreateDepartmentRequest struct {
	Name        string `json:"name"`
	Slug        string `json:"slug,omitempty"`
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"`
}

type UpdateDepartmentRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Color       *string `json:"color,omitempty"`
}

type UpsertMemberRequest struct {
	MemberID string `json:"member_id"`
	IsHead   bool   `json:"is_head"`
}

type UpdateMemberRequest struct {
	IsHead bool `json:"is_head"`
}
