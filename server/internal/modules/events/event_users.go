package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrEventUserNotFound = errors.New("event user not found")
)

type EventUserEntry struct {
	ID       string
	UserID   *string
	Email    string
	Name     *string
	Pending  bool
	InFest   bool
}

type EventUserResponse struct {
	ID      string  `json:"id"`
	UserID  *string `json:"user_id,omitempty"`
	Email   string  `json:"email"`
	Name    *string `json:"name,omitempty"`
	Pending bool    `json:"pending"`
	InFest  bool    `json:"in_fest"`
}

type EventUsersResponse struct {
	Users []EventUserResponse `json:"users"`
}

type EventUserInput struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type AddEventUserRequest struct {
	Email            string `json:"email"`
	Name             string `json:"name,omitempty"`
	ConfirmAddToFest bool   `json:"confirm_add_to_fest,omitempty"`
}

type AddEventUserResponse struct {
	RequiresConfirmation bool                `json:"requires_confirmation,omitempty"`
	Warning              string              `json:"warning,omitempty"`
	MissingFestMembers   []MissingFestMember `json:"missing_fest_members,omitempty"`
	AddedToFest          bool                `json:"added_to_fest,omitempty"`
	User                 *EventUserResponse  `json:"user,omitempty"`
}

type ImportEventUsersRequest struct {
	ConfirmAddToFest bool             `json:"confirm_add_to_fest,omitempty"`
	Users            []EventUserInput `json:"users"`
}

type ImportEventUserResult struct {
	Email       string `json:"email"`
	Status      string `json:"status"` // "added", "skipped", "error"
	AddedToFest bool   `json:"added_to_fest,omitempty"`
	Pending     bool   `json:"pending,omitempty"`
	Error       string `json:"error,omitempty"`
}

type ImportEventUsersResponse struct {
	RequiresConfirmation bool                    `json:"requires_confirmation,omitempty"`
	Warning              string                  `json:"warning,omitempty"`
	MissingFestMembers   []MissingFestMember     `json:"missing_fest_members,omitempty"`
	AddedCount           int                     `json:"added_count"`
	SkippedCount         int                     `json:"skipped_count"`
	ErrorCount           int                     `json:"error_count"`
	FestAddedCount       int                     `json:"fest_added_count"`
	Results              []ImportEventUserResult `json:"results"`
}

// --- Repository ---

func (r *Repository) ListEventUsers(ctx context.Context, festID, eventID string) ([]EventUserEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT au.id,
		       au.user_id,
		       au.email,
		       COALESCE(u.name, fm.invited_name),
		       (au.user_id IS NULL),
		       (fm.id IS NOT NULL)
		FROM event_allowed_users au
		LEFT JOIN users u ON u.id = au.user_id
		LEFT JOIN fest_members fm
		  ON fm.fest_id = $1
		 AND LOWER(COALESCE(fm.email, '')) = LOWER(au.email)
		WHERE au.event_id = $2
		ORDER BY LOWER(au.email) ASC
	`, festID, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event users: %w", err)
	}
	defer rows.Close()

	out := make([]EventUserEntry, 0)
	for rows.Next() {
		var entry EventUserEntry
		if err := rows.Scan(&entry.ID, &entry.UserID, &entry.Email, &entry.Name, &entry.Pending, &entry.InFest); err != nil {
			return nil, fmt.Errorf("scan event user: %w", err)
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (r *Repository) ImportEventUsers(
	ctx context.Context,
	fest *fests.Fest,
	ev *Event,
	users []EventUserInput,
	confirmAddToFest bool,
) (*ImportEventUsersResponse, error) {
	candidates := make([]MissingFestMember, 0, len(users))
	for _, u := range users {
		candidates = append(candidates, MissingFestMember{Email: u.Email, Name: u.Name})
	}
	missing, err := r.findMissingFestMembers(ctx, fest.ID, candidates)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 && !confirmAddToFest {
		return &ImportEventUsersResponse{
			RequiresConfirmation: true,
			Warning:              missingFestMembersWarning(len(missing)),
			MissingFestMembers:   missing,
			Results:              []ImportEventUserResult{},
		}, nil
	}

	missingSet := make(map[string]struct{}, len(missing))
	for _, m := range missing {
		missingSet[m.Email] = struct{}{}
	}

	var participantRoleID string
	_ = r.db.QueryRow(ctx, `
		SELECT id FROM fest_permission_groups
		WHERE fest_id = $1 AND is_system = TRUE AND name = 'participant'
		LIMIT 1
	`, fest.ID).Scan(&participantRoleID)

	resp := &ImportEventUsersResponse{
		Results: make([]ImportEventUserResult, 0, len(users)),
	}
	seen := make(map[string]struct{}, len(users))

	for _, u := range users {
		email, err := normalizeImportEmail(u.Email)
		if err != nil {
			resp.ErrorCount++
			resp.Results = append(resp.Results, ImportEventUserResult{
				Email:  u.Email,
				Status: "error",
				Error:  "invalid email address",
			})
			continue
		}
		if _, dup := seen[email]; dup {
			resp.SkippedCount++
			resp.Results = append(resp.Results, ImportEventUserResult{
				Email:  email,
				Status: "skipped",
				Error:  "duplicate email in import batch",
			})
			continue
		}
		seen[email] = struct{}{}

		name := strings.TrimSpace(u.Name)
		res := r.addSingleEventUser(ctx, fest.ID, ev.ID, participantRoleID, email, name, missingSet)
		switch res.Status {
		case "added":
			resp.AddedCount++
			if res.AddedToFest {
				resp.FestAddedCount++
			}
		case "skipped":
			resp.SkippedCount++
		default:
			resp.ErrorCount++
		}
		resp.Results = append(resp.Results, res)
	}

	return resp, nil
}

func (r *Repository) addSingleEventUser(
	ctx context.Context,
	festID, eventID, participantRoleID, email, name string,
	missingSet map[string]struct{},
) ImportEventUserResult {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return ImportEventUserResult{Email: email, Status: "error", Error: "failed to start transaction"}
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var uid *string
	var existingUID string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE LOWER(email) = $1 LIMIT 1`, email).Scan(&existingUID); err == nil {
		uid = &existingUID
	}

	var alreadyAllowed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM event_allowed_users WHERE event_id = $1 AND LOWER(email) = $2)
	`, eventID, email).Scan(&alreadyAllowed); err != nil {
		return ImportEventUserResult{Email: email, Status: "error", Error: "failed to check event users"}
	}
	if alreadyAllowed {
		return ImportEventUserResult{Email: email, Status: "skipped", Pending: uid == nil, Error: "already added to this event"}
	}

	var invName *string
	if name != "" {
		n := name
		invName = &n
	}

	_, wasMissing := missingSet[email]
	if err := ensureFestParticipantTx(ctx, tx, festID, participantRoleID, uid, email, invName); err != nil {
		return ImportEventUserResult{Email: email, Status: "error", Error: fmt.Sprintf("ensure fest member: %v", err)}
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO event_allowed_users (event_id, user_id, email)
		VALUES ($1, $2, $3)
	`, eventID, uid, email); err != nil {
		return ImportEventUserResult{Email: email, Status: "error", Error: "failed to add event user"}
	}

	if err := tx.Commit(ctx); err != nil {
		return ImportEventUserResult{Email: email, Status: "error", Error: "failed to commit event user"}
	}

	return ImportEventUserResult{
		Email:       email,
		Status:      "added",
		AddedToFest: wasMissing,
		Pending:     uid == nil,
	}
}

// EventBelongsToFest reports whether eventID belongs to festID.
func (r *Repository) EventBelongsToFest(ctx context.Context, festID, eventID string) (bool, error) {
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM events WHERE id = $1::uuid AND fest_id = $2::uuid)
	`, eventID, festID).Scan(&exists); err != nil {
		return false, fmt.Errorf("check event belongs to fest: %w", err)
	}
	return exists, nil
}

// UpsertAllowlistUserFromImport idempotently adds a user (or pending email) to event_allowed_users
// from an external import / CanvasFlow auto-sync hook, strictly scoped to festID.
func (r *Repository) UpsertAllowlistUserFromImport(ctx context.Context, festID, eventID string, resolvedUID *string, email string) error {
	norm := strings.ToLower(strings.TrimSpace(email))
	if norm == "" {
		return errors.New("email is required")
	}
	belongs, err := r.EventBelongsToFest(ctx, festID, eventID)
	if err != nil {
		return err
	}
	if !belongs {
		return ErrEventNotFound
	}
	var exists bool
	if err := r.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM event_allowed_users WHERE event_id = $1::uuid AND LOWER(email) = $2)
	`, eventID, norm).Scan(&exists); err != nil {
		return fmt.Errorf("check event allowlist: %w", err)
	}
	if exists {
		return nil
	}
	if _, err := r.db.Exec(ctx, `
		INSERT INTO event_allowed_users (event_id, user_id, email)
		VALUES ($1::uuid, $2, $3)
	`, eventID, resolvedUID, norm); err != nil {
		return fmt.Errorf("insert event allowlist user: %w", err)
	}
	return nil
}

func (r *Repository) RemoveEventUser(ctx context.Context, eventID, allowID string) (*string, error) {
	var userID *string
	err := r.db.QueryRow(ctx, `
		DELETE FROM event_allowed_users
		WHERE id = $1 AND event_id = $2
		RETURNING user_id::text
	`, allowID, eventID).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventUserNotFound
		}
		return nil, fmt.Errorf("remove event user: %w", err)
	}
	return userID, nil
}

// --- Service ---

func (s *Service) ListEventUsers(ctx context.Context, festSlug, eventSlug, userID string) ([]EventUserEntry, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListEventUsers(ctx, fest.ID, ev.ID)
}

func (s *Service) AddEventUser(ctx context.Context, festSlug, eventSlug, userID string, req AddEventUserRequest) (*AddEventUserResponse, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	if req.ConfirmAddToFest {
		if _, _, permErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestMembersAdd); permErr != nil {
			return nil, ErrForbidden
		}
	}
	email, err := normalizeImportEmail(req.Email)
	if err != nil {
		return nil, ErrInvalidAllowedEmail
	}
	imp, err := s.repo.ImportEventUsers(ctx, fest, ev, []EventUserInput{{Email: email, Name: req.Name}}, req.ConfirmAddToFest)
	if err != nil {
		return nil, err
	}
	if imp.RequiresConfirmation {
		return &AddEventUserResponse{
			RequiresConfirmation: true,
			Warning:              imp.Warning,
			MissingFestMembers:   imp.MissingFestMembers,
		}, nil
	}
	if imp.ErrorCount > 0 && len(imp.Results) > 0 {
		return nil, errors.New(imp.Results[0].Error)
	}

	var userResp *EventUserResponse
	if list, listErr := s.repo.ListEventUsers(ctx, fest.ID, ev.ID); listErr == nil {
		for _, item := range list {
			if strings.EqualFold(item.Email, email) {
				u := toEventUserResponse(item)
				userResp = &u
				break
			}
		}
	}
	if s.eventAccessNotifier != nil && imp.AddedCount > 0 && userResp != nil && userResp.UserID != nil && *userResp.UserID != "" {
		s.eventAccessNotifier(ctx, fest, ev, []string{*userResp.UserID})
	}
	return &AddEventUserResponse{
		AddedToFest: imp.FestAddedCount > 0,
		User:        userResp,
	}, nil
}

func (s *Service) ImportEventUsers(ctx context.Context, festSlug, eventSlug, userID string, req ImportEventUsersRequest) (*ImportEventUsersResponse, error) {
	fest, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	if req.ConfirmAddToFest {
		if _, _, permErr := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestMembersAdd); permErr != nil {
			return nil, ErrForbidden
		}
	}
	if len(req.Users) == 0 {
		return nil, ErrInvalidImportPayload
	}
	imp, err := s.repo.ImportEventUsers(ctx, fest, ev, req.Users, req.ConfirmAddToFest)
	if err != nil {
		return nil, err
	}
	if s.eventAccessNotifier != nil && !imp.RequiresConfirmation && imp.AddedCount > 0 {
		addedEmails := make(map[string]struct{}, imp.AddedCount)
		for _, res := range imp.Results {
			if res.Status == "added" && res.Email != "" {
				addedEmails[strings.ToLower(strings.TrimSpace(res.Email))] = struct{}{}
			}
		}
		if len(addedEmails) > 0 {
			if list, listErr := s.repo.ListEventUsers(ctx, fest.ID, ev.ID); listErr == nil {
				var addedUserIDs []string
				for _, item := range list {
					if _, ok := addedEmails[strings.ToLower(strings.TrimSpace(item.Email))]; ok && item.UserID != nil && *item.UserID != "" {
						addedUserIDs = append(addedUserIDs, *item.UserID)
					}
				}
				if len(addedUserIDs) > 0 {
					s.eventAccessNotifier(ctx, fest, ev, addedUserIDs)
				}
			}
		}
	}
	return imp, nil
}

func (s *Service) RemoveEventUser(ctx context.Context, festSlug, eventSlug, userID, allowID string) error {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	removedUID, err := s.repo.RemoveEventUser(ctx, ev.ID, allowID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEventUserNotFound
		}
		return err
	}
	if s.onAccessChanged != nil && removedUID != nil && *removedUID != "" {
		s.onAccessChanged(ctx, ev.ID, *removedUID)
	}
	return nil
}

// --- Handlers ---

func (h *Handler) HandleListEventUsers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	entries, err := h.service.ListEventUsers(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	out := make([]EventUserResponse, 0, len(entries))
	for _, e := range entries {
		out = append(out, toEventUserResponse(e))
	}
	utils.JSON(w, http.StatusOK, EventUsersResponse{Users: out})
}

func (h *Handler) HandleAddEventUser(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req AddEventUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	resp, err := h.service.AddEventUser(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	status := http.StatusCreated
	if resp.RequiresConfirmation {
		status = http.StatusOK
	}
	utils.JSON(w, status, resp)
}

func (h *Handler) HandleImportEventUsers(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req ImportEventUsersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	resp, err := h.service.ImportEventUsers(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func (h *Handler) HandleRemoveEventUser(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	allowID := chi.URLParam(r, "allowId")
	if _, err := uuid.Parse(allowID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid event user id")
		return
	}
	if err := h.service.RemoveEventUser(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, allowID); err != nil {
		if errors.Is(err, ErrEventUserNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, err.Error())
			return
		}
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event user removed"})
}

func toEventUserResponse(e EventUserEntry) EventUserResponse {
	return EventUserResponse{
		ID:      e.ID,
		UserID:  e.UserID,
		Email:   e.Email,
		Name:    e.Name,
		Pending: e.Pending,
		InFest:  e.InFest,
	}
}
