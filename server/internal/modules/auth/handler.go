package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/utils"
)

const (
	oidcStateCookieName    = "oidc_state"
	accessTokenCookieName  = "access_token"
	refreshTokenCookieName = "refresh_token"
	defaultAccessTTL       = time.Hour
	defaultRefreshTTL      = 30 * 24 * time.Hour
)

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

// HandleCallback validates Kael's redirect, exchanges the code, sets signed cookies, and returns/redirects.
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
		h.respondOrRedirect(w, r, redirectPath, false, errParam, http.StatusBadRequest, "authentication failed: "+errParam, nil)
		return
	}

	stateParam := r.URL.Query().Get("state")
	codeParam := r.URL.Query().Get("code")
	if stateParam == "" || codeParam == "" {
		h.respondOrRedirect(w, r, redirectPath, false, "missing_state_or_code", http.StatusBadRequest, "missing state or code parameter", nil)
		return
	}

	if !hasCookiePayload || cookiePayload.State == "" ||
		subtle.ConstantTimeCompare([]byte(cookiePayload.State), []byte(stateParam)) != 1 {
		h.respondOrRedirect(w, r, redirectPath, false, "invalid_oauth_state", http.StatusBadRequest, "invalid or expired authentication state", nil)
		return
	}

	user, tokens, err := h.service.HandleCallback(r.Context(), codeParam, cookiePayload.Verifier, cookiePayload.Nonce)
	if err != nil {
		status := http.StatusInternalServerError
		errCode := "auth_failed"
		msg := "authentication failed"

		switch {
		case errors.Is(err, ErrInvalidIDToken), errors.Is(err, ErrNonceMismatch), errors.Is(err, ErrKaelEmailUnverified):
			status = http.StatusUnauthorized
			errCode = "invalid_id_token"
			msg = err.Error()
		case errors.Is(err, ErrKaelRateLimited):
			status = http.StatusTooManyRequests
			errCode = "rate_limited"
			msg = "authentication rate limited; please retry"
		case errors.Is(err, ErrKaelUnavailable):
			status = http.StatusServiceUnavailable
			errCode = "auth_unavailable"
			msg = "authentication service temporarily unavailable"
		}

		logger.FromContext(r.Context()).Warn("kael callback failed", slog.Any("error", err))
		h.respondOrRedirect(w, r, redirectPath, false, errCode, status, msg, nil)
		return
	}

	h.setTokenCookies(w, tokens)

	resp := AuthResponse{
		User: UserResponse{
			ID:        user.ID,
			Email:     user.Email,
			Name:      user.Name,
			CreatedAt: user.CreatedAt,
		},
		Message: "authenticated",
	}
	h.respondOrRedirect(w, r, redirectPath, true, "", http.StatusOK, "", &resp)
}

// HandleRefresh rotates the Kael refresh token cookie and updates both token cookies.
func (h *Handler) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	refreshToken, err := h.cookieManager.GetSignedCookie(r, refreshTokenCookieName)
	if err != nil || refreshToken == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "refresh token required")
		return
	}

	tokens, err := h.service.Refresh(r.Context(), refreshToken)
	if err != nil {
		var kaelErr *KaelError
		if errors.As(err, &kaelErr) {
			switch kaelErr.StatusCode {
			case http.StatusTooManyRequests:
				if kaelErr.RetryAfter != "" {
					w.Header().Set("Retry-After", kaelErr.RetryAfter)
				}
				utils.ErrorJSON(w, http.StatusTooManyRequests, "rate limited; please retry")
				return
			case http.StatusServiceUnavailable:
				utils.ErrorJSON(w, http.StatusServiceUnavailable, "authentication service temporarily unavailable")
				return
			}
		}
		h.clearAuthCookies(w)
		utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired refresh token")
		return
	}

	h.setTokenCookies(w, tokens)
	utils.JSON(w, http.StatusOK, MessageResponse{Message: "session refreshed"})
}

// HandleLogout clears our auth cookies without calling Kael OIDC revoke.
func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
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

	utils.JSON(w, http.StatusOK, UserResponse{
		ID:        user.ID,
		Email:     user.Email,
		Name:      user.Name,
		CreatedAt: user.CreatedAt,
	})
}

func (h *Handler) setTokenCookies(w http.ResponseWriter, tokens *KaelTokens) {
	accessTTL := defaultAccessTTL
	if tokens.ExpiresIn > 0 {
		accessTTL = time.Duration(tokens.ExpiresIn) * time.Second
	}
	h.cookieManager.SetSignedCookie(w, accessTokenCookieName, tokens.AccessToken, accessTTL)
	if tokens.RefreshToken != "" {
		h.cookieManager.SetSignedCookie(w, refreshTokenCookieName, tokens.RefreshToken, defaultRefreshTTL)
	}
}

func (h *Handler) clearAuthCookies(w http.ResponseWriter) {
	h.cookieManager.ClearCookie(w, oidcStateCookieName)
	h.cookieManager.ClearCookie(w, accessTokenCookieName)
	h.cookieManager.ClearCookie(w, refreshTokenCookieName)
}

func (h *Handler) respondOrRedirect(
	w http.ResponseWriter,
	r *http.Request,
	redirectPath string,
	success bool,
	errCode string,
	status int,
	errMsg string,
	payload *AuthResponse,
) {
	if strings.Contains(r.Header.Get("Accept"), "application/json") || r.URL.Query().Get("format") == "json" {
		if success && payload != nil {
			utils.JSON(w, status, payload)
			return
		}
		utils.ErrorJSON(w, status, errMsg)
		return
	}

	target := h.cfg.FrontendOAuthRedirectURL
	if target == "" {
		target = h.cfg.FrontendURL
	}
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
	}
	u.RawQuery = q.Encode()
	http.Redirect(w, r, u.String(), http.StatusTemporaryRedirect)
}
