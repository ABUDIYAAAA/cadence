package realtime

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/metrics"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/gorilla/websocket"
)

// TopicAuthorizer validates whether userID may subscribe to topic and returns the
// owning festID (empty for non-fest topics like user:<id>) so fest-scoped revocations
// never drop active WebSocket subscriptions in other fests.
type TopicAuthorizer func(ctx context.Context, userID, topic string) (festID string, err error)

// Handler serves POST /ws/ticket and GET /ws.
type Handler struct {
	hub           *Hub
	tickets       TicketStore
	ticketTTL     time.Duration
	allowedOrigin string
	authorizer    TopicAuthorizer
	logger        *slog.Logger
	upgrader      websocket.Upgrader
}

func NewHandler(
	hub *Hub,
	tickets TicketStore,
	ticketTTL time.Duration,
	allowedOrigin string,
	authorizer TopicAuthorizer,
	logger *slog.Logger,
) *Handler {
	if ticketTTL <= 0 {
		ticketTTL = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}

	normalizedOrigin := normalizeOrigin(allowedOrigin)
	h := &Handler{
		hub:           hub,
		tickets:       tickets,
		ticketTTL:     ticketTTL,
		allowedOrigin: normalizedOrigin,
		authorizer:    authorizer,
		logger:        logger.With(slog.String("component", "ws_handler")),
	}
	h.upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		WriteBufferPool: &sync.Pool{},
		CheckOrigin:     h.checkOrigin,
	}
	return h
}

func normalizeOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

func (h *Handler) checkOrigin(r *http.Request) bool {
	origin := normalizeOrigin(r.Header.Get("Origin"))
	if h.allowedOrigin == "" {
		return true
	}
	return origin != "" && origin == h.allowedOrigin
}

// HandleIssueTicket issues a single-use short-lived WebSocket ticket for the authenticated caller.
func (h *Handler) HandleIssueTicket(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	deviceID := ratelimit.GetDeviceID(r.Context())
	if !ratelimit.IsDeviceIDVerified(r.Context()) || deviceID == "" || deviceID == "anonymous" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "valid device cookie required")
		return
	}

	ticket, err := h.tickets.Issue(r.Context(), claims.UserID, deviceID, h.ticketTTL)
	if err != nil {
		if errors.Is(err, ErrStoreUnavailable) {
			utils.ErrorJSON(w, http.StatusServiceUnavailable, "realtime service temporarily unavailable")
			return
		}
		h.logger.Error("failed to issue ws ticket", slog.Any("error", err))
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to issue realtime ticket")
		return
	}

	utils.JSON(w, http.StatusOK, map[string]any{
		"ticket":             ticket,
		"expires_in_seconds": int(h.ticketTTL.Seconds()),
	})
}

// HandleConnect validates Origin + single-use ticket + device cookie, then upgrades to WebSocket.
func (h *Handler) HandleConnect(w http.ResponseWriter, r *http.Request) {
	if !h.checkOrigin(r) {
		metrics.WSConnectionsTotal.WithLabelValues("rejected_origin").Inc()
		utils.ErrorJSON(w, http.StatusForbidden, "origin not allowed")
		return
	}

	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if ticket == "" {
		metrics.WSConnectionsTotal.WithLabelValues("rejected_auth").Inc()
		utils.ErrorJSON(w, http.StatusUnauthorized, "websocket ticket required")
		return
	}

	deviceID := ratelimit.GetDeviceID(r.Context())
	if !ratelimit.IsDeviceIDVerified(r.Context()) || deviceID == "" || deviceID == "anonymous" {
		metrics.WSConnectionsTotal.WithLabelValues("rejected_auth").Inc()
		utils.ErrorJSON(w, http.StatusUnauthorized, "valid device cookie required")
		return
	}

	claims, err := h.tickets.Consume(r.Context(), ticket)
	if err != nil {
		if errors.Is(err, ErrStoreUnavailable) {
			utils.ErrorJSON(w, http.StatusServiceUnavailable, "realtime service temporarily unavailable")
			return
		}
		metrics.WSConnectionsTotal.WithLabelValues("rejected_auth").Inc()
		utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired websocket ticket")
		return
	}

	if subtle.ConstantTimeCompare([]byte(claims.DeviceID), []byte(deviceID)) != 1 {
		metrics.WSConnectionsTotal.WithLabelValues("rejected_auth").Inc()
		utils.ErrorJSON(w, http.StatusUnauthorized, "device mismatch")
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}

	client := newClient(h.hub, conn, claims.UserID, deviceID, h.authorizer, h.logger)
	if err := h.hub.Register(client); err != nil {
		metrics.WSConnectionsTotal.WithLabelValues("rejected_limit").Inc()
		client.closeSlowOrEvicted(websocket.CloseTryAgainLater, "server busy")
		return
	}

	// Auto-subscribe to personal user topic for future notifications.
	h.hub.Subscribe(client, UserTopic(claims.UserID))

	go client.writePump()
	client.readPump()
}
