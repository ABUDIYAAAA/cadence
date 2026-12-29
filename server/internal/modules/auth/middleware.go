package auth

import (
	"context"
	"net/http"
	"strings"

	"devclubxnst.com/cadence/pkg/utils"
)

type contextKey string

const userClaimsKey contextKey = "kael_access_claims"

// AuthMiddleware verifies the Kael access token (typ="at+jwt") from the signed cookie
// or Authorization Bearer header via Kael's JWKS.
func AuthMiddleware(kael *KaelClient, cookieManager *utils.CookieManager) func(http.Handler) http.Handler {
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

			claims, err := kael.VerifyAccessToken(r.Context(), tokenString)
			if err != nil {
				utils.ErrorJSON(w, http.StatusUnauthorized, "invalid or expired access token")
				return
			}

			ctx := context.WithValue(r.Context(), userClaimsKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// WithUserClaims stores verified Kael access claims in context.
func WithUserClaims(ctx context.Context, claims *KaelAccessClaims) context.Context {
	return context.WithValue(ctx, userClaimsKey, claims)
}

// GetUserClaims retrieves verified Kael access claims from context.
func GetUserClaims(ctx context.Context) (*KaelAccessClaims, bool) {
	claims, ok := ctx.Value(userClaimsKey).(*KaelAccessClaims)
	return claims, ok
}

// GetUserID returns the authenticated Kael user ID (sub) from context.
func GetUserID(ctx context.Context) (string, bool) {
	claims, ok := GetUserClaims(ctx)
	if !ok || claims == nil || claims.Subject == "" {
		return "", false
	}
	return claims.Subject, true
}
