package fests

import (
	"encoding/json"
	"time"
)

type CreateFestRequest struct {
	Name      string     `json:"name"`
	Slug      *string    `json:"slug,omitempty"`
	StartDate *time.Time `json:"start_date,omitempty"`
	EndDate   *time.Time `json:"end_date,omitempty"`
}

type UpdateFestRequest struct {
	Name        *string                       `json:"name,omitempty"`
	Slug        *string                       `json:"slug,omitempty"`
	StartDate   *time.Time                    `json:"start_date,omitempty"`
	EndDate     *time.Time                    `json:"end_date,omitempty"`
	Preferences *UpdateFestPreferencesRequest `json:"preferences,omitempty"`
	HasStart    bool                          `json:"-"`
	HasEnd      bool                          `json:"-"`
}

type UpdateFestPreferencesRequest struct {
	ShowInDraftToNonOrganisers    *bool `json:"show_in_draft_to_non_organisers,omitempty"`
	ShowInArchivedToNonOrganisers *bool `json:"show_in_archived_to_non_organisers,omitempty"`
}

type FestPreferencesResponse struct {
	ShowInDraftToNonOrganisers    bool      `json:"show_in_draft_to_non_organisers"`
	ShowInArchivedToNonOrganisers bool      `json:"show_in_archived_to_non_organisers"`
	UpdatedAt                     time.Time `json:"updated_at"`
}

type AddMemberRequest struct {
	Email    string   `json:"email"`
	Name     *string  `json:"name,omitempty"`
	RoleID   *string  `json:"role_id,omitempty"`
	RoleIDs  []string `json:"role_ids,omitempty"`
	GroupIDs []string `json:"group_ids,omitempty"`
}

type UpdateMemberRolesRequest struct {
	RoleID   *string  `json:"role_id,omitempty"`
	RoleIDs  []string `json:"role_ids,omitempty"`
	GroupIDs []string `json:"group_ids,omitempty"`
}

type BulkAddMemberItem struct {
	Email    string   `json:"email"`
	Name     string   `json:"name,omitempty"`
	RoleID   *string  `json:"role_id,omitempty"`
	RoleIDs  []string `json:"role_ids,omitempty"`
	GroupIDs []string `json:"group_ids,omitempty"`
}

type BulkAddMembersRequest struct {
	Members []BulkAddMemberItem `json:"members"`
}

type BulkAddMemberError struct {
	Index  int    `json:"index"`
	Email  string `json:"email"`
	Reason string `json:"reason"`
}

type BulkAddMembersResponse struct {
	Added   []MemberResponse     `json:"added"`
	Skipped []string             `json:"skipped"`
	Errors  []BulkAddMemberError `json:"errors"`
}

type TransferOwnershipRequest struct {
	MemberID string `json:"member_id"`
}

type CreateRoleRequest struct {
	Name        string   `json:"name"`
	IsOrganiser bool     `json:"is_organiser"`
	Permissions []string `json:"permissions"`
}

type UpdateRoleRequest struct {
	Name        *string  `json:"name,omitempty"`
	IsOrganiser *bool    `json:"is_organiser,omitempty"`
	Permissions []string `json:"permissions,omitempty"`
	// SetPermissions distinguishes omitting permissions from explicitly clearing them to [].
	HasPermissions bool `json:"-"`
}

type PermissionResponse struct {
	Key         string `json:"key"`
	Description string `json:"description"`
}

type PermissionCategoryResponse struct {
	Key         string               `json:"key"`
	Label       string               `json:"label"`
	Permissions []PermissionResponse `json:"permissions"`
}

type PermissionsResponse struct {
	Categories []PermissionCategoryResponse `json:"categories"`
}

type RolesResponse struct {
	Roles []GroupResponse `json:"roles"`
}

type CheckSlugResponse struct {
	Slug       string  `json:"slug"`
	Valid      bool    `json:"valid"`
	Available  bool    `json:"available"`
	Reason     *string `json:"reason,omitempty"`
	Suggestion *string `json:"suggestion,omitempty"`
}

type FestResponse struct {
	ID          string                  `json:"id"`
	Slug        string                  `json:"slug"`
	Name        string                  `json:"name"`
	LogoURL     *string                 `json:"logo_url"`
	LogoStatus  string                  `json:"logo_status"`
	StartDate   *time.Time              `json:"start_date"`
	EndDate     *time.Time              `json:"end_date"`
	Status      string                  `json:"status"`
	OwnerID     string                  `json:"owner_id"`
	Preferences FestPreferencesResponse `json:"preferences"`
	CreatedAt   time.Time               `json:"created_at"`
	UpdatedAt   time.Time               `json:"updated_at"`
}

type MyFestResponse struct {
	FestResponse
	IsOwner     bool     `json:"is_owner"`
	IsOrganiser bool     `json:"is_organiser"`
	Groups      []string `json:"groups"`
	Permissions []string `json:"permissions"`
}

type MyFestsResponse struct {
	Fests []MyFestResponse `json:"fests"`
}

type GroupResponse struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	IsSystem    bool      `json:"is_system"`
	IsOrganiser bool      `json:"is_organiser"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
}

type GroupsResponse struct {
	Groups []GroupResponse `json:"groups"`
}

type MemberResponse struct {
	ID        string          `json:"id"`
	UserID    *string         `json:"user_id"`
	Email     string          `json:"email"`
	Name      *string         `json:"name,omitempty"`
	Pending   bool            `json:"pending"`
	Role      *GroupResponse  `json:"role,omitempty"`
	Groups    []GroupResponse `json:"groups"`
	CreatedAt time.Time       `json:"created_at"`
}

type MembersResponse struct {
	Members []MemberResponse `json:"members"`
	Limit   int              `json:"limit"`
	Offset  int              `json:"offset"`
}

type LogoUploadResponse struct {
	JobID  string `json:"job_id"`
	Status string `json:"status"`
}

type AuditLogResponse struct {
	ID          string          `json:"id"`
	FestID      string          `json:"fest_id"`
	ActorID     *string         `json:"actor_id,omitempty"`
	ActorEmail  *string         `json:"actor_email,omitempty"`
	Action      string          `json:"action"`
	TargetType  string          `json:"target_type"`
	TargetID    *string         `json:"target_id,omitempty"`
	Description string          `json:"description"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
	DeviceID    *string         `json:"device_id,omitempty"`
	UserAgent   *string         `json:"user_agent,omitempty"`
	IPAddress   *string         `json:"ip_address,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

type AuditLogsResponse struct {
	Logs   []AuditLogResponse `json:"logs"`
	Total  int64              `json:"total"`
	Limit  int                `json:"limit"`
	Offset int                `json:"offset"`
}
