package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var (
	ErrEventLinkNotFound = errors.New("event link not found")
	ErrInvalidLinkName   = errors.New("link name must be between 1 and 160 characters")
	ErrInvalidLinkURL    = errors.New("link url must be a valid http or https URL")
)

// --- DTOs ---

type CreateEventLinkRequest struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SortOrder int    `json:"sort_order,omitempty"`
}

type UpdateEventLinkRequest struct {
	Name      *string `json:"name,omitempty"`
	URL       *string `json:"url,omitempty"`
	SortOrder *int    `json:"sort_order,omitempty"`
}

type EventLinkResponse struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type EventLinksResponse struct {
	Links []EventLinkResponse `json:"links"`
}

// --- Repository ---

func (r *Repository) ListEventLinks(ctx context.Context, eventID string) ([]EventLink, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id, event_id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE event_id = $1
		ORDER BY sort_order ASC, created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list event links: %w", err)
	}
	defer rows.Close()

	out := make([]EventLink, 0)
	for rows.Next() {
		var l EventLink
		if err := rows.Scan(&l.ID, &l.EventID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan event link: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *Repository) CreateEventLink(ctx context.Context, eventID, name, rawURL string, sortOrder int) (*EventLink, error) {
	var l EventLink
	err := r.db.QueryRow(ctx, `
		INSERT INTO event_links (event_id, name, url, sort_order)
		VALUES ($1, $2, $3, $4)
		RETURNING id, event_id, name, url, sort_order, created_at, updated_at
	`, eventID, name, rawURL, sortOrder).Scan(
		&l.ID, &l.EventID, &l.Name, &l.URL, &l.SortOrder, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create event link: %w", err)
	}
	return &l, nil
}

func (r *Repository) UpdateEventLink(ctx context.Context, eventID, linkID string, name, rawURL *string, sortOrder *int) (*EventLink, error) {
	var existing EventLink
	err := r.db.QueryRow(ctx, `
		SELECT id, event_id, name, url, sort_order, created_at, updated_at
		FROM event_links
		WHERE id = $1 AND event_id = $2
	`, linkID, eventID).Scan(
		&existing.ID, &existing.EventID, &existing.Name, &existing.URL, &existing.SortOrder, &existing.CreatedAt, &existing.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventLinkNotFound
		}
		return nil, fmt.Errorf("get event link: %w", err)
	}
	if name != nil {
		existing.Name = *name
	}
	if rawURL != nil {
		existing.URL = *rawURL
	}
	if sortOrder != nil {
		existing.SortOrder = *sortOrder
	}

	var out EventLink
	err = r.db.QueryRow(ctx, `
		UPDATE event_links
		SET name = $3, url = $4, sort_order = $5, updated_at = CURRENT_TIMESTAMP
		WHERE id = $1 AND event_id = $2
		RETURNING id, event_id, name, url, sort_order, created_at, updated_at
	`, linkID, eventID, existing.Name, existing.URL, existing.SortOrder).Scan(
		&out.ID, &out.EventID, &out.Name, &out.URL, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrEventLinkNotFound
		}
		return nil, fmt.Errorf("update event link: %w", err)
	}
	return &out, nil
}

func (r *Repository) DeleteEventLink(ctx context.Context, eventID, linkID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM event_links WHERE id = $1 AND event_id = $2`, linkID, eventID)
	if err != nil {
		return fmt.Errorf("delete event link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEventLinkNotFound
	}
	return nil
}

// --- Service ---

func (s *Service) ListEventLinks(ctx context.Context, festSlug, eventSlug, userID, userEmail string) ([]EventLink, error) {
	_, _, ev, err := s.resolveEventForViewer(ctx, festSlug, eventSlug, userID, userEmail)
	if err != nil {
		return nil, err
	}
	return s.repo.ListEventLinks(ctx, ev.ID)
}

func (s *Service) CreateEventLink(ctx context.Context, festSlug, eventSlug, userID string, req CreateEventLinkRequest) (*EventLink, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 1 || len(name) > 160 {
		return nil, ErrInvalidLinkName
	}
	cleanURL, err := validateHTTPURL(req.URL)
	if err != nil {
		return nil, err
	}
	return s.repo.CreateEventLink(ctx, ev.ID, name, cleanURL, req.SortOrder)
}

func (s *Service) UpdateEventLink(ctx context.Context, festSlug, eventSlug, linkID, userID string, req UpdateEventLinkRequest) (*EventLink, error) {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return nil, err
	}
	var namePtr, urlPtr *string
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if len(trimmed) < 1 || len(trimmed) > 160 {
			return nil, ErrInvalidLinkName
		}
		namePtr = &trimmed
	}
	if req.URL != nil {
		cleanURL, err := validateHTTPURL(*req.URL)
		if err != nil {
			return nil, err
		}
		urlPtr = &cleanURL
	}
	return s.repo.UpdateEventLink(ctx, ev.ID, linkID, namePtr, urlPtr, req.SortOrder)
}

func (s *Service) DeleteEventLink(ctx context.Context, festSlug, eventSlug, linkID, userID string) error {
	_, ev, err := s.authorizeEventManager(ctx, festSlug, eventSlug, userID, fests.PermFestEventsUpdate)
	if err != nil {
		return err
	}
	return s.repo.DeleteEventLink(ctx, ev.ID, linkID)
}

// --- Handlers ---

func (h *Handler) HandleListEventLinks(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	links, err := h.service.ListEventLinks(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), claims.UserID, claims.Email)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, EventLinksResponse{Links: toEventLinkResponses(links)})
}

func (h *Handler) HandleCreateEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var req CreateEventLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	link, err := h.service.CreateEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusCreated, toEventLinkResponse(*link))
}

func (h *Handler) HandleUpdateEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	linkID := chi.URLParam(r, "linkId")
	if _, err := uuid.Parse(linkID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid link id")
		return
	}
	var req UpdateEventLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	link, err := h.service.UpdateEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), linkID, userID, req)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, toEventLinkResponse(*link))
}

func (h *Handler) HandleDeleteEventLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	linkID := chi.URLParam(r, "linkId")
	if _, err := uuid.Parse(linkID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid link id")
		return
	}
	if err := h.service.DeleteEventLink(r.Context(), chi.URLParam(r, "slug"), chi.URLParam(r, "eventSlug"), linkID, userID); err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, map[string]string{"message": "event link deleted"})
}

// --- Helpers ---

func validateHTTPURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 2048 {
		return "", ErrInvalidLinkURL
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ErrInvalidLinkURL
	}
	return trimmed, nil
}

func normalizeOptionalPrize(p *string) *string {
	if p == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*p)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > 500 {
		trimmed = trimmed[:500]
	}
	return &trimmed
}

func toEventLinkResponse(l EventLink) EventLinkResponse {
	return EventLinkResponse{
		ID:        l.ID,
		Name:      l.Name,
		URL:       l.URL,
		SortOrder: l.SortOrder,
		CreatedAt: l.CreatedAt,
		UpdatedAt: l.UpdatedAt,
	}
}

func toEventLinkResponses(links []EventLink) []EventLinkResponse {
	out := make([]EventLinkResponse, 0, len(links))
	for _, l := range links {
		out = append(out, toEventLinkResponse(l))
	}
	return out
}
