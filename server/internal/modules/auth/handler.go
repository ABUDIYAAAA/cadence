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
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/utils"
)

const oidcStateCookieName = "oidc_state"

type Handler struct {
	service       *Service
	cookieManager *utils.CookieManager
	cfg           *config.Config
	limiter       *ratelimit.Limiter
}

func NewHandler(
	service *Service,
	cookieManager *utils.CookieManager,
	cfg *config.Config,
	loginGuard *ratelimit.LoginGuard,
	limiter *ratelimit.Limiter,
) *Handler {
	return &Handler{
		service:       service,
		cookieManager: cookieManager,
		cfg:           cfg,
		limiter:       limiter,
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

// HandleOIDCLogin initiates Kael OIDC Authorization Code + PKCE S256 flow by generating
// state, nonce, and PKCE verifier, storing them in a signed HttpOnly cookie, and redirecting to Kael.
func (h *Handler) HandleOIDCLogin(w http.ResponseWriter, r *http.Request) {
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

	cookiePayload := oidcStateCookiePayload{
		State:    state,
		Verifier: verifier,
		Nonce:    nonce,
		Redirect: returnPath,
	}
	payloadJSON, err := json.Marshal(cookiePayload)
	if err != nil {
		utils.ErrorJSON(w, http.StatusInternalServerError, "failed to serialize authentication state")
		return
	}
	encodedCookie := base64.RawURLEncoding.EncodeToString(payloadJSON)

	// Store signed HttpOnly state cookie (10 minute expiry)
	h.cookieManager.SetSignedCookie(w, oidcStateCookieName, encodedCookie, 10*time.Minute)

	authURL := h.service.GetOIDCAuthURL(state, nonce, challenge)

	if r.URL.Query().Get("format") == "json" || strings.Contains(r.Header.Get("Accept"), "application/json") {
		utils.JSON(w, http.StatusOK, AuthURLResponse{URL: authURL})
		return
	}

	http.Redirect(w, r, authURL, http.StatusTemporaryRedirect)
}

// HandleOIDCCallback processes the OIDC redirect from Kael, validates state/PKCE/nonce/JWKS,
// authenticates the user, sets signed session cookies, and redirects back to the frontend.
func (h *Handler) HandleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	redirectPath := "/"
	var cookiePayload oidcStateCookiePayload
	hasCookiePayload := false

	if encodedCookie, err := h.cookieManager.GetSignedCookie(r, oidcStateCookieName); err == nil && encodedCookie != "" {
		if rawBytes, decErr := base64.RawURLEncoding.DecodeString(encodedCookie); decErr == nil {
			if unmarshalErr := json.Unmarshal(rawBytes, &cookiePayload); unmarshalErr == nil {
				hasCookiePayload = true
				if isSafeRelativePath(cookiePayload.Redirect) {
					redirectPath = cookiePayload.Redirect
				}
			}
		}
	}
	// Always clear the single-use OIDC state cookie
	h.clearOIDCCookie(w)

	// Check for Kael error response (e.g. user denied consent or restricted access)
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		logger.FromContext(r.Context()).Warn("kael oidc denied or returned error", slog.String("error", errParam))
		h.respondOrRedirectOAuth(w, r, redirectPath, false, errParam, http.StatusBadRequest, "authentication failed: "+errParam, nil)
		return
	}

	stateParam := r.URL.Query().Get("state")
	codeParam := r.URL.Query().Get("code")
	if stateParam == "" || codeParam == "" {
		h.respondOrRedirectOAuth(w, r, redirectPath, false, "missing_state_or_code", http.StatusBadRequest, "missing state or code parameter", nil)
		return
	}

	// Validate signed state cookie against query state parameter (constant-time)
	if !hasCookiePayload || cookiePayload.State == "" ||
		subtle.ConstantTimeCompare([]byte(cookiePayload.State), []byte(stateParam)) != 1 {
		h.respondOrRedirectOAuth(w, r, redirectPath, false, "invalid_oauth_state", http.StatusBadRequest, "invalid or expired authentication state; please try signing in again", nil)
		return
	}

	deviceID := ratelimit.GetDeviceID(r.Context())
	userAgent := r.UserAgent()
	ip := getClientIP(r)

	user, accessToken, refreshToken, err := h.service.HandleOIDCCallback(
		r.Context(),
		codeParam,
		cookiePayload.Verifier,
		cookiePayload.Nonce,
		deviceID,
		userAgent,
		ip,
	)
	if err != nil {
		switch {
		case errors.Is(err, ErrInactiveUser):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "account_deactivated", http.StatusForbidden, "user account is deactivated", nil)
		case errors.Is(err, ErrOAuthRateLimited):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "oauth_rate_limited", http.StatusTooManyRequests, "identity provider is rate limiting requests; please retry shortly", nil)
		case errors.Is(err, ErrOAuthProviderUnavailable):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "oauth_provider_unavailable", http.StatusServiceUnavailable, "identity provider is temporarily unavailable; please retry shortly", nil)
		case errors.Is(err, ErrInvalidIDToken), errors.Is(err, ErrNonceMismatch):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "invalid_id_token", http.StatusUnauthorized, "failed to verify identity token from Kael", nil)
		case errors.Is(err, ErrOAuthExchangeFailed):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "oauth_exchange_failed", http.StatusBadGateway, "failed to exchange authorization token with Kael", nil)
		case errors.Is(err, ErrOAuthProfileFailed):
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "oauth_profile_failed", http.StatusBadGateway, "failed to retrieve profile from Kael", nil)
		default:
			logger.FromContext(r.Context()).Error("kael callback internal error", slog.Any("error", err))
			h.respondOrRedirectOAuth(w, r, redirectPath, false, "authentication_failed", http.StatusInternalServerError, "authentication failed", nil)
		}
		return
	}

	h.setAuthCookies(w, accessToken, refreshToken)
	h.respondOrRedirectOAuth(w, r, redirectPath, true, "", http.StatusOK, "authenticated successfully", user)
}

// HandleBackChannelLogout handles Kael's OIDC Back-Channel Logout webhook (application/x-www-form-urlencoded).
func (h *Handler) HandleBackChannelLogout(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid form body")
		return
	}
	logoutToken := strings.TrimSpace(r.PostFormValue("logout_token"))
	if logoutToken == "" {
		utils.ErrorJSON(w, http.StatusBadRequest, "missing logout_token")
		return
	}

	if err := h.service.HandleBackChannelLogout(r.Context(), logoutToken); err != nil {
		logger.FromContext(r.Context()).Warn("kael back-channel logout rejected", slog.Any("error", err))
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid logout_token")
		return
	}

	utils.JSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) respondOrRedirectOAuth(
	w http.ResponseWriter,
	r *http.Request,
	redirectPath string,
	success bool,
	errCode string,
	httpStatus int,
	msg string,
	user *UserResponse,
) {
	wantsJSON := r.URL.Query().Get("format") == "json" ||
		(strings.Contains(r.Header.Get("Accept"), "application/json") && !strings.Contains(r.Header.Get("Accept"), "text/html"))

	if wantsJSON {
		if !success {
			utils.ErrorJSON(w, httpStatus, msg)
			return
		}
		utils.JSON(w, http.StatusOK, AuthResponse{
			User:    *user,
			Message: msg,
		})
		return
	}

	var targetURL *url.URL
	var err error
	if h.cfg.FrontendOAuthRedirectURL != "" {
		targetURL, err = url.Parse(h.cfg.FrontendOAuthRedirectURL)
	} else {
		if !isSafeRelativePath(redirectPath) {
			redirectPath = "/"
		}
		base := strings.TrimRight(h.cfg.FrontendURL, "/") + redirectPath
		targetURL, err = url.Parse(base)
	}
	if err != nil || targetURL == nil {
		targetURL, _ = url.Parse(strings.TrimRight(h.cfg.FrontendURL, "/") + "/")
	}

	q := targetURL.Query()
	if h.cfg.FrontendOAuthRedirectURL != "" && isSafeRelativePath(redirectPath) && redirectPath != "/" {
		q.Set("redirect", redirectPath)
	}
	if success {
		q.Set("success", "true")
		evs := make([]UserEventRole, 0)
		if user != nil && user.Events != nil {
			evs = make([]UserEventRole, len(user.Events))
			for i, ev := range user.Events {
				ev.LogoURL = nil // Avoid bloating OAuth redirect URL with base64 data URIs
				evs[i] = ev
			}
		}
		if eventsJSON, err := json.Marshal(evs); err == nil {
			q.Set("events", string(eventsJSON))
		}
	} else {
		q.Set("success", "false")
		if errCode != "" {
			q.Set("error", errCode)
		}
		q.Set("events", "[]")
	}
	targetURL.RawQuery = q.Encode()

	http.Redirect(w, r, targetURL.String(), http.StatusTemporaryRedirect)
}

// HandleRefreshToken rotates the access and refresh token cookies bound to this verified device.
func (h *Handler) HandleRefreshToken(w http.ResponseWriter, r *http.Request) {
	rawRefreshToken, err := h.cookieManager.GetSignedCookie(r, "refresh_token")
	if err != nil {
		utils.ErrorJSON(w, http.StatusUnauthorized, "missing or invalid refresh token")
		return
	}

	deviceID := ratelimit.GetDeviceID(r.Context())
	userAgent := r.UserAgent()
	ip := getClientIP(r)

	newAccess, newRefresh, err := h.service.RefreshToken(r.Context(), rawRefreshToken, deviceID, userAgent, ip)
	if err != nil {
		h.clearAuthCookies(w)
		switch {
		case errors.Is(err, ErrTokenDeviceMismatch):
			utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized device: session does not belong to this machine")
		case errors.Is(err, ErrTokenReplayDetect):
			utils.ErrorJSON(w, http.StatusUnauthorized, "session compromised; logged out")
		case errors.Is(err, ErrTokenExpired):
			utils.ErrorJSON(w, http.StatusUnauthorized, "refresh token expired; please log in again")
		default:
			utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		}
		return
	}

	h.setAuthCookies(w, newAccess, newRefresh)

	utils.JSON(w, http.StatusOK, MessageResponse{
		Message: "token refreshed successfully",
	})
}

// HandleLogout revokes the current session and clears signed cookies.
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if rawRefreshToken, err := h.cookieManager.GetSignedCookie(r, "refresh_token"); err == nil {
		_ = h.service.Logout(r.Context(), rawRefreshToken)
	}

	h.clearAuthCookies(w)

	utils.JSON(w, http.StatusOK, MessageResponse{
		Message: "logged out successfully",
	})
}

// HandleMe returns the currently authenticated user's profile.
func (h *Handler) HandleMe(w http.ResponseWriter, r *http.Request) {
	claims, ok := GetUserClaims(r.Context())
	if !ok {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	user, err := h.service.GetMe(r.Context(), claims.UserID)
	if err != nil {
		utils.ErrorJSON(w, http.StatusNotFound, "user profile not found")
		return
	}

	utils.JSON(w, http.StatusOK, user)
}

func (h *Handler) setAuthCookies(w http.ResponseWriter, accessToken, refreshToken string) {
	h.cookieManager.SetSignedCookie(w, "access_token", accessToken, h.cfg.AccessCookieExpiry)
	h.cookieManager.SetSignedCookie(w, "refresh_token", refreshToken, h.cfg.RefreshCookieExpiry)
}

func (h *Handler) clearAuthCookies(w http.ResponseWriter) {
	h.cookieManager.ClearCookie(w, "access_token")
	h.cookieManager.ClearCookie(w, "refresh_token")
}

func (h *Handler) clearOIDCCookie(w http.ResponseWriter) {
	h.cookieManager.ClearCookie(w, oidcStateCookieName)
}

func getClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}
