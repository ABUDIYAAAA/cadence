package canvasflow

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	ConnectionScopeFest = "fest"
	ConnectionScopeUser = "user"

	ConnectionStatusActive         = "active"
	ConnectionStatusNeedsReconnect = "needs_reconnect"
	ConnectionStatusDisconnected   = "disconnected"

	PurposeRecruitment     = "recruitment"
	PurposeRegistration    = "registration"
	PurposeShortlisting    = "shortlisting"
	PurposeRoundSubmission = "round_submission"
	PurposeFeedback        = "feedback"
	PurposeCustom          = "custom"

	AccessModePublic     = "public"
	AccessModeSignedIn   = "signed_in"
	AccessModeTeam       = "team"
	AccessModeOrganisers = "organisers"

	AutoSyncNone          = "none"
	AutoSyncAddFestMember = "add_fest_member"
	AutoSyncAddEventUser  = "add_event_user"
	AutoSyncRegisterEvent = "register_event"

	ShortlistPending     = "pending"
	ShortlistShortlisted = "shortlisted"
	ShortlistWaitlisted  = "waitlisted"
	ShortlistRejected    = "rejected"

	SyncStatusSkipped = "skipped"
	SyncStatusSynced  = "synced"
	SyncStatusFailed  = "failed"

	SyncQueueName   = "canvasflow_sync"
	SyncDLQName     = "canvasflow_sync.dlq"
	DefaultOAuthScope = "forms:create forms:read responses:read files:read"
)

var (
	ErrNotConfigured      = errors.New("canvasflow integration is not configured")
	ErrConnectionNotFound = errors.New("canvasflow connection not found")
	ErrNeedsReconnect     = errors.New("canvasflow connection needs to be reconnected")
	ErrFormNotFound       = errors.New("canvasflow form not found")
	ErrInvalidEvent       = errors.New("event does not belong to this fest")
	ErrResponseNotFound   = errors.New("canvasflow response not found")
	ErrForbidden          = errors.New("insufficient permissions for canvasflow operation")
	ErrInvalidScope       = errors.New("scope must be fest or user")
	ErrInvalidPurpose     = errors.New("invalid form purpose")
	ErrInvalidAccessMode  = errors.New("access_mode must be public, signed_in, team, or organisers")
	ErrInvalidAutoSync    = errors.New("auto_sync_action must be none, add_fest_member, add_event_user, or register_event")
	ErrInvalidShortlist   = errors.New("shortlist_status must be pending, shortlisted, waitlisted, or rejected")
	ErrInvalidOAuthState  = errors.New("invalid or expired canvasflow oauth state")
	ErrFormInactive       = errors.New("this form is currently inactive")
	ErrFormClosed         = errors.New("this form has passed its deadline and is now closed")
	ErrSignInRequired     = errors.New("sign in is required to fill this form")
	ErrTeamRequired       = errors.New("an event team is required to fill this form")
	ErrAlreadyConnected   = errors.New("an active canvasflow connection already exists; disconnect first")
	ErrFestArchived       = errors.New("fest is archived and frozen; post-event feedback submissions remain open")
)

type Connection struct {
	ID               string    `json:"id"`
	Scope            string    `json:"scope"`
	FestID           *string   `json:"fest_id,omitempty"`
	OwnerUserID      string    `json:"owner_user_id"`
	CanvasFlowUserID string    `json:"canvasflow_user_id"`
	CanvasFlowKaelID *string   `json:"canvasflow_kael_id,omitempty"`
	KaelMismatch     bool      `json:"kael_mismatch"`
	Scopes           []string  `json:"scopes"`
	AccessTokenEnc   []byte    `json:"-"`
	RefreshTokenEnc  []byte    `json:"-"`
	ExpiresAt        time.Time `json:"expires_at"`
	LastRefreshedAt  time.Time `json:"last_refreshed_at"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// FieldMappings configures how CanvasFlow field IDs map to Cadence entities during auto-sync.
type FieldMappings struct {
	EmailFieldID    string `json:"email_field_id,omitempty"`
	NameFieldID     string `json:"name_field_id,omitempty"`
	RoleID          string `json:"role_id,omitempty"`
	TeamNameFieldID string `json:"team_name_field_id,omitempty"`
}

type Form struct {
	ID             string          `json:"id"`
	FestID         string          `json:"fest_id"`
	EventID        *string         `json:"event_id,omitempty"`
	ConnectionID   string          `json:"connection_id"`
	RemoteFormID   string          `json:"remote_form_id"`
	Title          string          `json:"title"`
	BuilderURL     string          `json:"builder_url"`
	Purpose        string          `json:"purpose"`
	AccessMode     string          `json:"access_mode"`
	IsActive       bool            `json:"is_active"`
	Deadline       *time.Time      `json:"deadline,omitempty"`
	IsClosed       bool            `json:"is_closed"`
	SchemaJSON     json.RawMessage `json:"schema_json"`
	SchemaSyncedAt *time.Time      `json:"schema_synced_at,omitempty"`
	AutoSyncAction string          `json:"auto_sync_action"`
	FieldMappings  FieldMappings   `json:"field_mappings"`
	ShareURL       string          `json:"share_url,omitempty"`
	CreatedBy      *string         `json:"created_by,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// PublicFormResponse contains only safe public metadata for shareable Cadence form links.
type PublicFormResponse struct {
	ID         string  `json:"id"`
	FestSlug   string  `json:"fest_slug"`
	FestName   string  `json:"fest_name"`
	EventID    *string `json:"event_id,omitempty"`
	Title      string  `json:"title"`
	Purpose    string  `json:"purpose"`
	AccessMode string  `json:"access_mode"`
	IsActive   bool       `json:"is_active"`
	Deadline   *time.Time `json:"deadline,omitempty"`
	IsClosed   bool       `json:"is_closed"`
	ShareURL   string     `json:"share_url"`
}

type ResponseRecord struct {
	ID               string          `json:"id"`
	FormID           string          `json:"form_id"`
	FestID           string          `json:"fest_id"`
	RemoteResponseID string          `json:"remote_response_id"`
	ExternalID       *string         `json:"external_id,omitempty"`
	UserID           *string         `json:"user_id,omitempty"`
	TeamID           *string         `json:"team_id,omitempty"`
	AnswersJSON      json.RawMessage `json:"answers_json"`
	FilesJSON        json.RawMessage `json:"files_json"`
	ShortlistStatus  string          `json:"shortlist_status"`
	ShortlistNote    string          `json:"shortlist_note"`
	SyncStatus       string          `json:"sync_status"`
	SyncError        *string         `json:"sync_error,omitempty"`
	SubmittedAt      time.Time       `json:"submitted_at"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// --- Request / Response DTOs ---

type CreateOrAttachFormRequest struct {
	ConnectionID   string        `json:"connection_id,omitempty"` // optional: defaults to fest connection, else user's connection
	EventID        *string       `json:"event_id,omitempty"`
	RemoteFormID   string        `json:"remote_form_id,omitempty"` // if set: attach existing; else create new in CanvasFlow
	Title          string        `json:"title"`
	Purpose        string        `json:"purpose"`
	AccessMode     string        `json:"access_mode"`
	Deadline       *time.Time    `json:"deadline,omitempty"`
	AutoSyncAction string        `json:"auto_sync_action,omitempty"`
	FieldMappings  FieldMappings `json:"field_mappings,omitempty"`
	ReturnURL      string        `json:"return_url,omitempty"`
}

type UpdateFormRequest struct {
	Title          *string        `json:"title,omitempty"`
	EventID        *string        `json:"event_id,omitempty"`
	ConnectionID   *string        `json:"connection_id,omitempty"`
	Purpose        *string        `json:"purpose,omitempty"`
	AccessMode     *string        `json:"access_mode,omitempty"`
	IsActive       *bool          `json:"is_active,omitempty"`
	Deadline       *time.Time     `json:"deadline,omitempty"`
	AutoSyncAction *string        `json:"auto_sync_action,omitempty"`
	FieldMappings  *FieldMappings `json:"field_mappings,omitempty"`
}

type UpdateResponseShortlistRequest struct {
	ShortlistStatus string `json:"shortlist_status"`
	ShortlistNote   string `json:"shortlist_note,omitempty"`
}

type ImportResponsesAsMembersRequest struct {
	ResponseIDs     []string          `json:"response_ids,omitempty"`
	OnlyShortlisted bool              `json:"only_shortlisted,omitempty"`
	EmailFieldID    string            `json:"email_field_id,omitempty"` // falls back to form.field_mappings.email_field_id
	NameFieldID     string            `json:"name_field_id,omitempty"`  // falls back to form.field_mappings.name_field_id
	DefaultRoleID   string            `json:"default_role_id,omitempty"`
	RoleOverrides   map[string]string `json:"role_overrides,omitempty"` // response_id -> role_id
}

type ImportResponsesError struct {
	ResponseID string `json:"response_id,omitempty"`
	Email      string `json:"email,omitempty"`
	Reason     string `json:"reason"`
}

type ImportResponsesAsMembersResponse struct {
	TotalSelected int                    `json:"total_selected"`
	Added         int                    `json:"added"`
	Skipped       int                    `json:"skipped"`
	Failed        int                    `json:"failed"`
	Errors        []ImportResponsesError `json:"errors,omitempty"`
}

type ImportEventResponsesRequest struct {
	ResponseIDs         []string `json:"response_ids,omitempty"`
	OnlyShortlisted     bool     `json:"only_shortlisted,omitempty"`
	EmailFieldID        string   `json:"email_field_id,omitempty"`
	NameFieldID         string   `json:"name_field_id,omitempty"`
	WaitlistResponseIDs []string `json:"waitlist_response_ids,omitempty"`
}

type EventImportCandidate struct {
	ResponseID string `json:"response_id"`
	Email      string `json:"email"`
	Name       string `json:"name"`
}

type ImportEventResponsesResponse struct {
	RequiresWaitlistSelection bool                   `json:"requires_waitlist_selection,omitempty"`
	ParticipationMode         string                 `json:"participation_mode"`
	MaxCapacity               *int                   `json:"max_capacity,omitempty"`
	ConfirmedCount            int                    `json:"confirmed_count"`
	RemainingCapacity         *int                   `json:"remaining_capacity,omitempty"`
	OverBy                    int                    `json:"over_by,omitempty"`
	Candidates                []EventImportCandidate `json:"candidates,omitempty"`
	ImportedConfirmed         int                    `json:"imported_confirmed"`
	ImportedWaitlisted        int                    `json:"imported_waitlisted"`
	Failed                    int                    `json:"failed"`
	Errors                    []ImportResponsesError `json:"errors,omitempty"`
}

type FillLinkResponse struct {
	URL       string    `json:"url"`
	APIURL    string    `json:"api_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SyncJob is published through the transactional outbox when a CanvasFlow webhook arrives.
type SyncJob struct {
	EventID          string `json:"event_id"`
	RemoteFormID     string `json:"remote_form_id"`
	RemoteResponseID string `json:"remote_response_id"`
}

// OAuthStatePayload is stored in Redis with a 10-minute TTL during the PKCE handshake.
type OAuthStatePayload struct {
	State      string `json:"state"`
	Verifier   string `json:"verifier"`
	UserID     string `json:"user_id"`
	Scope      string `json:"scope"` // "fest" | "user"
	FestSlug   string `json:"fest_slug,omitempty"`
	FestID     string `json:"fest_id,omitempty"`
	ReturnPath string `json:"return_path,omitempty"`
}
