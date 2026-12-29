package auth

import (
	"context"
	"net/http"
	"strings"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/pkg/utils"
)

type contextKey string

const userClaimsKey contextKey = "user_claims"

// AuthMiddleware verifies Cadence's own HS256 access token from the signed cookie
// or Authorization Bearer header.
func AuthMiddleware(cfg *config.Config, cookieManager *utils.CookieManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenString, err := cookieManager.GetSignedCookie(r, accessTokenCookieName)
			if err != nil || tokenString == "" {
				authHeader := r.Header.Get("Authorization")
				if strings.HasPrefix(authHeader, "Bearer ") {
					tokenString = strings.TrimPrefix(authHeader, "Bearer ")
				}
			}

			if tokenString == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "authentication required")
				return
			}

			claims, err := utils.ValidateAccessToken(tokenString, cfg.JWTAccessSecret)
			if err != nil {
				utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired access token")
				return
			}

			ctx := context.WithValue(r.Context(), userClaimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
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
