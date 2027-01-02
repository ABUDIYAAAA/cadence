package auth

import (
	"context"
	"crypto/subtle"
	"net/http"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/ratelimit"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
)

type contextKey string

const userClaimsKey contextKey = "user_claims"

// AuthMiddleware verifies Cadence's own HS256 access token and strictly enforces that its
// did claim matches the server-signed _did device cookie on the request.
func AuthMiddleware(cfg *config.Config, cookieManager *utils.CookieManager) func(http.Handler) http.Handler {
	return AuthMiddlewareWithStore(cfg, cookieManager, nil)
}

// AuthMiddlewareWithStore verifies Cadence's access token, device binding, and (when tvStore
// is provided) checks token_version against Redis, failing closed with 503 on Redis errors.
func AuthMiddlewareWithStore(cfg *config.Config, cookieManager *utils.CookieManager, tvStore *TokenVersionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deviceID := ratelimit.GetDeviceID(r.Context())
			if !ratelimit.IsDeviceIDVerified(r.Context()) || deviceID == "" || deviceID == "anonymous" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "valid device cookie required")
				return
			}

			tokenString := utils.ExtractAccessToken(r, cookieManager)
			if tokenString == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "authentication required")
				return
			}

			claims, err := utils.ValidateAccessToken(tokenString, cfg.JWTAccessSecret)
			if err != nil {
				utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired access token")
				return
			}

			if claims.DeviceID == "" || subtle.ConstantTimeCompare([]byte(claims.DeviceID), []byte(deviceID)) != 1 {
				utils.ErrorJSON(w, http.StatusUnauthorized, "token device mismatch")
				return
			}

			if tvStore != nil {
				ok, tvErr := tvStore.CheckToken(r.Context(), claims.UserID, claims.DeviceID, claims.TokenVersion)
				if tvErr != nil {
					utils.ErrorJSON(w, http.StatusServiceUnavailable, "unable to verify token revocation status")
					return
				}
				if !ok {
					utils.ErrorJSON(w, http.StatusUnauthorized, "access token has been revoked")
					return
				}
			}

			ctx := context.WithValue(r.Context(), userClaimsKey, claims)
			ctx = pkgAudit.EnrichActor(ctx, claims.UserID, claims.Email)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// OptionalAuthMiddleware attaches verified Cadence access claims to context when present,
// and allows unauthenticated requests to proceed without returning 401 (used by public forms).
func OptionalAuthMiddleware(cfg *config.Config, cookieManager *utils.CookieManager) func(http.Handler) http.Handler {
	return OptionalAuthMiddlewareWithStore(cfg, cookieManager, nil)
}

// OptionalAuthMiddlewareWithStore is like OptionalAuthMiddleware, additionally verifying
// token_version and per-device revocation when tvStore is provided so revoked tokens are
// treated as anonymous instead of authenticated (V2-CRIT-02).
func OptionalAuthMiddlewareWithStore(cfg *config.Config, cookieManager *utils.CookieManager, tvStore *TokenVersionStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deviceID := ratelimit.GetDeviceID(r.Context())
			if ratelimit.IsDeviceIDVerified(r.Context()) && deviceID != "" && deviceID != "anonymous" {
				if tokenString := utils.ExtractAccessToken(r, cookieManager); tokenString != "" {
					if claims, err := utils.ValidateAccessToken(tokenString, cfg.JWTAccessSecret); err == nil &&
						claims.DeviceID != "" &&
						subtle.ConstantTimeCompare([]byte(claims.DeviceID), []byte(deviceID)) == 1 {
						valid := true
						if tvStore != nil {
							ok, tvErr := tvStore.CheckToken(r.Context(), claims.UserID, claims.DeviceID, claims.TokenVersion)
							valid = tvErr == nil && ok
						}
						if valid {
							ctx := context.WithValue(r.Context(), userClaimsKey, claims)
							ctx = pkgAudit.EnrichActor(ctx, claims.UserID, claims.Email)
							r = r.WithContext(ctx)
						}
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WithUserClaims stores verified Cadence access claims in context.
func WithUserClaims(ctx context.Context, claims *utils.AccessTokenClaims) context.Context {
	return context.WithValue(ctx, userClaimsKey, claims)
}

// GetUserClaims retrieves verified Cadence access claims from context.
func GetUserClaims(ctx context.Context) (*utils.AccessTokenClaims, bool) {
	claims, ok := ctx.Value(userClaimsKey).(*utils.AccessTokenClaims)
	return claims, ok
}

// GetUserID returns the authenticated user ID from context.
func GetUserID(ctx context.Context) (string, bool) {
	claims, ok := GetUserClaims(ctx)
	if !ok || claims == nil || claims.UserID == "" {
		return "", false
	}
	return claims.UserID, true
}
