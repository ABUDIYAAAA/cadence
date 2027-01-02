package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const oidcStateCookieName = "oidc_state"

type Handler struct {
	service       *Service
	cookieManager *utils.CookieManager
	cfg           *config.Config
}

func NewHandler(service *Service, cookieManager *utils.CookieManager, cfg *config.Config) *Handler {
	return &Handler{
		service:       service,
		cookieManager: cookieManager,
		cfg:           cfg,
	}
}

type oidcStateCookiePayload struct {
	State    string `json:"state"`
	Verifier string `json:"verifier"`
	Nonce    string `json:"nonce"`
	Redirect string `json:"redirect"`
}

func isSafeRelativePath(p string) bool {
	return p != "" && strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//")
}

// HandleLogin starts the Kael OIDC Authorization Code + PKCE S256 flow.
func (h *Handler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	returnPath := r.URL.Query().Get("redirect")
	if !isSafeRelativePath(returnPath) {
		returnPath = "/"
	}

	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to generate PKCE parameters")
		return
	}
	state, err := GenerateURLSafeToken(24)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to generate authentication state")
		return
	}
	nonce, err := GenerateURLSafeToken(24)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to generate authentication nonce")
		return
	}

	payloadJSON, err := json.Marshal(oidcStateCookiePayload{
		State:    state,
		Verifier: verifier,
		Nonce:    nonce,
		Redirect: returnPath,
	})
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to serialize authentication state")
		return
	}

	h.cookieManager.SetSignedCookie(w, oidcStateCookieName, base64.RawURLEncoding.EncodeToString(payloadJSON), 10*time.Minute)

	authURL := h.service.GetAuthURL(state, nonce, challenge)
	if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
		utils.JSON(w, http.StatusOK, AuthURLResponse{URL: authURL})
		return
	}

	http.Redirect(w, r, authURL, http.StatusTemporaryRedirect)
}

// HandleCallback verifies identity via Kael, sets Cadence-owned access & refresh cookies, and returns/redirects.
func (h *Handler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	redirectPath := "/"
	var cookiePayload oidcStateCookiePayload
	hasCookiePayload := false

	if encoded, err := h.cookieManager.GetSignedCookie(r, oidcStateCookieName); err == nil && encoded != "" {
		if raw, decErr := base64.RawURLEncoding.DecodeString(encoded); decErr == nil {
			if unmarshalErr := json.Unmarshal(raw, &cookiePayload); unmarshalErr == nil {
				hasCookiePayload = true
				if isSafeRelativePath(cookiePayload.Redirect) {
					redirectPath = cookiePayload.Redirect
				}
			}
		}
	}
	h.cookieManager.ClearCookie(w, oidcStateCookieName)

	if errParam := r.URL.Query().Get("error"); errParam != "" {
		logger.FromContext(r.Context()).Warn("kael oidc returned error", slog.String("error", errParam))
		h.respondOrRedirect(w, r, redirectPath, false, errParam, "", http.StatusBadRequest, "authentication failed: "+errParam, nil)
		return
	}

	stateParam := r.URL.Query().Get("state")
	codeParam := r.URL.Query().Get("code")
	if stateParam == "" || codeParam == "" {
		h.respondOrRedirect(w, r, redirectPath, false, "missing_state_or_code", "", http.StatusBadRequest, "missing state or code parameter", nil)
		return
	}

	if !hasCookiePayload || cookiePayload.State == "" ||
		subtle.ConstantTimeCompare([]byte(cookiePayload.State), []byte(stateParam)) != 1 {
		h.respondOrRedirect(w, r, redirectPath, false, "invalid_oauth_state", "", http.StatusBadRequest, "invalid or expired authentication state", nil)
		return
	}

	deviceID := ratelimit.GetDeviceID(r.Context())
	if !ratelimit.IsDeviceIDVerified(r.Context()) || deviceID == "" || deviceID == "anonymous" {
		h.respondOrRedirect(w, r, redirectPath, false, "invalid_device", "", http.StatusUnauthorized, "valid device cookie required", nil)
		return
	}

	var userAgent, ipAddress *string
	if ua := strings.TrimSpace(r.UserAgent()); ua != "" {
		userAgent = &ua
	}
	if ip := extractIP(r.RemoteAddr); ip != "" {
		ipAddress = &ip
	}

	user, pair, err := h.service.HandleCallback(r.Context(), codeParam, cookiePayload.Verifier, cookiePayload.Nonce, deviceID, userAgent, ipAddress)
	if err != nil {
		status := http.StatusInternalServerError
		errCode := "auth_failed"
		msg := "authentication failed"

		retryAfter := ""
		switch {
		case errors.Is(err, ErrInvalidIDToken), errors.Is(err, ErrNonceMismatch), errors.Is(err, ErrKaelEmailUnverified):
			status = http.StatusUnauthorized
			errCode = "invalid_id_token"
			msg = err.Error()
		case errors.Is(err, ErrKaelRateLimited):
			status = http.StatusTooManyRequests
			errCode = "rate_limited"
			msg = "authentication rate limited by identity provider; please retry"
			retryAfter = extractRetryAfter(err, "5")
			w.Header().Set("Retry-After", retryAfter)
		case errors.Is(err, ErrKaelUnavailable):
			status = http.StatusServiceUnavailable
			errCode = "auth_unavailable"
			msg = "identity provider temporarily unavailable; please retry"
			retryAfter = extractRetryAfter(err, "5")
			w.Header().Set("Retry-After", retryAfter)
		}

		logger.FromContext(r.Context()).Warn("kael callback failed",
			slog.String("error_code", errCode),
			slog.String("retry_after", retryAfter),
			slog.Any("error", err),
		)
		h.respondOrRedirect(w, r, redirectPath, false, errCode, retryAfter, status, msg, nil)
		return
	}

	h.setTokenCookies(w, pair)

	resp := AuthResponse{
		User:    toUserResponse(user),
		Message: "authenticated",
	}
	h.respondOrRedirect(w, r, redirectPath, true, "", "", http.StatusOK, "", &resp)
}

// HandleRefresh rotates the device-bound Cadence refresh token cookie and issues fresh token cookies.
func (h *Handler) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	deviceID := ratelimit.GetDeviceID(r.Context())
	if !ratelimit.IsDeviceIDVerified(r.Context()) || deviceID == "" || deviceID == "anonymous" {
		h.clearAuthCookies(w)
		utils.ErrorJSON(w, http.StatusUnauthorized, "valid device cookie required")
		return
	}

	refreshToken, err := h.cookieManager.GetSignedCookie(r, utils.RefreshTokenCookieName)
	if err != nil || refreshToken == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "refresh token required")
		return
	}

	pair, err := h.service.Refresh(r.Context(), refreshToken, deviceID)
	if err != nil {
		h.clearAuthCookies(w)
		utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired refresh token")
		return
	}

	h.setTokenCookies(w, pair)
	utils.JSON(w, http.StatusOK, MessageResponse{Message: "session refreshed"})
}

// isAllowedCookieOrigin enforces an Origin/Referer check on state-changing cookie endpoints
// when cookies are configured with SameSite=None.
func (h *Handler) isAllowedCookieOrigin(r *http.Request) bool {
	if h.cfg == nil || !strings.EqualFold(h.cfg.CookieSameSite, "none") || strings.TrimSpace(h.cfg.FrontendURL) == "" {
		return true
	}
	allowed, err := url.Parse(strings.TrimSpace(h.cfg.FrontendURL))
	if err != nil || allowed.Scheme == "" || allowed.Host == "" {
		return true
	}
	allowedOrigin := strings.ToLower(allowed.Scheme + "://" + allowed.Host)

	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		u, uErr := url.Parse(origin)
		if uErr != nil || u.Scheme == "" || u.Host == "" {
			return false
		}
		return strings.ToLower(u.Scheme+"://"+u.Host) == allowedOrigin
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		u, uErr := url.Parse(ref)
		if uErr != nil || u.Scheme == "" || u.Host == "" {
			return false
		}
		return strings.ToLower(u.Scheme+"://"+u.Host) == allowedOrigin
	}
	return false
}

// HandleLogout revokes our local refresh token family (if present), disconnects active WebSockets,
// and clears our cookies (no Kael OIDC revoke).
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if !h.isAllowedCookieOrigin(r) {
		utils.ErrorJSON(w, http.StatusForbidden, "origin not allowed")
		return
	}
	refreshToken, _ := h.cookieManager.GetSignedCookie(r, utils.RefreshTokenCookieName)
	_ = h.service.Logout(r.Context(), refreshToken)
	h.clearAuthCookies(w)
	utils.JSON(w, http.StatusOK, MessageResponse{Message: "logged out"})
}

// HandleMe returns the authenticated user's minimal profile (id, email, name).
func (h *Handler) HandleMe(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	user, err := h.service.GetUser(r.Context(), userID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, "user not found")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load user")
		return
	}

	utils.JSON(w, http.StatusOK, toUserResponse(user))
}

// HandleListMyAuditLogs returns paginated auth.* audit log entries for the signed-in user.
func (h *Handler) HandleListMyAuditLogs(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	limit, offset := 20, 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 && v <= 100 {
			limit = v
		}
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
			offset = v
		}
	}
	logs, total, err := h.service.ListMyAuditLogs(r.Context(), userID, limit, offset)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load audit logs")
		return
	}
	utils.JSON(w, http.StatusOK, map[string]any{
		"logs":   logs,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

// HandleUpdatePreferences partially updates the authenticated user's synced preferences.
func (h *Handler) HandleUpdatePreferences(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req UpdatePreferencesRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}

	prefs, err := h.service.UpdatePreferences(r.Context(), userID, req)
	if err != nil {
		if errors.Is(err, ErrInvalidTheme) || errors.Is(err, ErrInvalidWorkspace) {
			utils.ErrorJSON(w, http.StatusBadRequest, err.Error())
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to update preferences")
		return
	}

	utils.JSON(w, http.StatusOK, PreferencesResponse{
		Theme:            prefs.Theme,
		CurrentWorkspace: prefs.CurrentWorkspace,
	})
}

// HandleListSessions returns all active sessions for the authenticated user.
func (h *Handler) HandleListSessions(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	sessions, err := h.service.ListSessions(r.Context(), userID, ratelimit.GetDeviceID(r.Context()))
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to load sessions")
		return
	}

	resp := make([]SessionResponse, 0, len(sessions))
	for _, s := range sessions {
		resp = append(resp, SessionResponse{
			ID:        s.ID,
			DeviceID:  s.DeviceID,
			UserAgent: s.UserAgent,
			IPAddress: s.IPAddress,
			CreatedAt: s.CreatedAt,
			ExpiresAt: s.ExpiresAt,
			IsCurrent: s.IsCurrent,
		})
	}
	utils.JSON(w, http.StatusOK, SessionsResponse{Sessions: resp})
}

// HandleRevokeSession revokes a specific active session owned by the authenticated user.
func (h *Handler) HandleRevokeSession(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	sessionID := chi.URLParam(r, "id")
	if _, err := uuid.Parse(sessionID); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid session id")
		return
	}

	revokedDeviceID, err := h.service.RevokeSession(r.Context(), userID, sessionID)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			utils.ErrorJSON(w, http.StatusNotFound, "session not found")
			return
		}
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to revoke session")
		return
	}

	currentDeviceID := ratelimit.GetDeviceID(r.Context())
	if currentDeviceID != "" && subtle.ConstantTimeCompare([]byte(revokedDeviceID), []byte(currentDeviceID)) == 1 {
		h.clearAuthCookies(w)
	}

	utils.JSON(w, http.StatusOK, MessageResponse{Message: "session revoked"})
}

// HandleRevokeSessions revokes all other active sessions, or all sessions when ?include_current=true.
func (h *Handler) HandleRevokeSessions(w http.ResponseWriter, r *http.Request) {
	userID, ok := GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	includeCurrent := strings.EqualFold(r.URL.Query().Get("include_current"), "true")
	var (
		revoked int64
		err     error
	)
	if includeCurrent {
		revoked, err = h.service.RevokeAllSessions(r.Context(), userID)
		if err == nil {
			h.clearAuthCookies(w)
		}
	} else {
		refreshToken, _ := h.cookieManager.GetSignedCookie(r, utils.RefreshTokenCookieName)
		revoked, err = h.service.RevokeOtherSessionsByFamily(r.Context(), userID, refreshToken, ratelimit.GetDeviceID(r.Context()))
	}
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to revoke sessions")
		return
	}

	msg := "other sessions revoked"
	if includeCurrent {
		msg = "all sessions revoked"
	}
	utils.JSON(w, http.StatusOK, RevokeSessionsResponse{Revoked: revoked, Message: msg})
}

func extractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}

func toUserResponse(user *User) UserResponse {
	theme := user.Preferences.Theme
	if theme == "" {
		theme = DefaultTheme
	}
	return UserResponse{
		ID:    user.ID,
		Email: user.Email,
		Name:  user.Name,
		Preferences: PreferencesResponse{
			Theme:            theme,
			CurrentWorkspace: user.Preferences.CurrentWorkspace,
		},
		CreatedAt: user.CreatedAt,
	}
}

func (h *Handler) setTokenCookies(w http.ResponseWriter, pair *TokenPair) {
	h.cookieManager.SetSignedCookie(w, utils.AccessTokenCookieName, pair.AccessToken, h.cfg.JWTAccessExpiry)
	h.cookieManager.SetSignedCookie(w, utils.RefreshTokenCookieName, pair.RefreshToken, h.cfg.JWTRefreshExpiry)
}

func (h *Handler) clearAuthCookies(w http.ResponseWriter) {
	h.cookieManager.ClearCookie(w, oidcStateCookieName)
	h.cookieManager.ClearCookie(w, utils.AccessTokenCookieName)
	h.cookieManager.ClearCookie(w, utils.RefreshTokenCookieName)
}

func (h *Handler) respondOrRedirect(
	w http.ResponseWriter,
	r *http.Request,
	redirectPath string,
	success bool,
	errCode string,
	retryAfter string,
	status int,
	errMsg string,
	payload *AuthResponse,
) {
	if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
		if success && payload != nil {
			utils.JSON(w, status, payload)
			return
		}
		if retryAfter != "" {
			utils.JSON(w, status, map[string]string{
				"error":       errMsg,
				"code":        errCode,
				"retry_after": retryAfter,
			})
			return
		}
		utils.ErrorJSON(w, status, errMsg)
		return
	}

	target := h.cfg.GetFrontendOAuthRedirectURL()
	u, err := url.Parse(target)
	if err != nil {
		if success && payload != nil {
			utils.JSON(w, status, payload)
			return
		}
		utils.ErrorJSON(w, status, errMsg)
		return
	}

	q := u.Query()
	if success {
		q.Set("redirect", redirectPath)
	} else {
		q.Set("error", errCode)
		if retryAfter != "" {
			q.Set("retry_after", retryAfter)
		}
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
}

func extractRetryAfter(err error, fallback string) string {
	var ke *KaelError
	if errors.As(err, &ke) && strings.TrimSpace(ke.RetryAfter) != "" {
		return strings.TrimSpace(ke.RetryAfter)
	}
	return fallback
}
