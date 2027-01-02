package ratelimit

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/config"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/utils"
)

type contextKey string

const (
	DeviceIDCookieName                    = "_did"
	DeviceIDContextKey         contextKey = "device_id"
	DeviceIDVerifiedContextKey contextKey = "device_id_verified"

	DefaultGlobalLimit   int64 = 500
	DefaultUnauthLimit   int64 = 1000
	DefaultUserLimit     int64 = 500
	DefaultDeviceLimit     int64 = 500
	DefaultCampusIPLimit         int64 = 30000
	DefaultAuthRouteLimit        int64 = 20
	DefaultAuthUnverifiedIPLimit int64 = 60
)

// DeviceIDMiddleware ensures every incoming client possesses a cryptographically signed device_id cookie.
func DeviceIDMiddleware(cookieManager *utils.CookieManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			verified := true
			deviceID, err := cookieManager.GetSignedCookie(r, DeviceIDCookieName)
			if err != nil || deviceID == "" {
				verified = false
				newID, genErr := utils.GenerateRandomToken(16)
				if genErr == nil {
					deviceID = newID
					// 1 year persistent device identifier
					cookieManager.SetSignedCookie(w, DeviceIDCookieName, deviceID, 365*24*time.Hour)
				}
			}

			ctx := context.WithValue(r.Context(), DeviceIDContextKey, deviceID)
			ctx = context.WithValue(ctx, DeviceIDVerifiedContextKey, verified)
			ctx = pkgAudit.EnrichDeviceID(ctx, deviceID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// GetDeviceID retrieves the validated device identifier from the request context.
func GetDeviceID(ctx context.Context) string {
	if val, ok := ctx.Value(DeviceIDContextKey).(string); ok && val != "" {
		return val
	}
	return "anonymous"
}

// IsDeviceIDVerified reports whether the request arrived with an already-signed _did cookie.
func IsDeviceIDVerified(ctx context.Context) bool {
	val, _ := ctx.Value(DeviceIDVerifiedContextKey).(bool)
	return val
}

// AccessTokenVerifier verifies an access token (Kael RS256 at+jwt) and returns its subject user ID.
type AccessTokenVerifier func(ctx context.Context, token string) (userID string, err error)

// RateLimitMiddleware enforces identity-based and device-based sliding-window rate limits backed by Redis.
func RateLimitMiddleware(
	limiter *Limiter,
	cfg *config.Config,
	cookieManager *utils.CookieManager,
	verifyToken AccessTokenVerifier,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Exempt CORS preflights and health checks.
			if r.Method == http.MethodOptions || r.URL.Path == "/api/v3/health" {
				next.ServeHTTP(w, r)
				return
			}

			ctx := r.Context()
			var key string
			limiterType := "device"
			usedIPPrimary := false

			globalLimit := DefaultGlobalLimit
			if cfg != nil && cfg.GlobalRateLimit > 0 {
				globalLimit = cfg.GlobalRateLimit
			}
			limit := globalLimit
			unauthLimit := DefaultUnauthLimit
			if cfg != nil && cfg.UnauthRateLimit > 0 {
				unauthLimit = cfg.UnauthRateLimit
			}
			campusLimit := DefaultCampusIPLimit
			if cfg != nil && cfg.CampusIPRateLimit > 0 {
				campusLimit = cfg.CampusIPRateLimit
			}

			// 0. Per-route guard on Kael-backed login/callback endpoints (and unverified refresh calls)
			// so one abusive device or cookieless client cannot burn the shared Kael /oidc/token quota.
			// Verified /api/v3/auth/refresh requests are governed by step 2's refresh_session/refresh_token buckets (V2-HIGH-09).
			isKaelAuthRoute := r.URL.Path == "/api/v3/auth/login" || r.URL.Path == "/api/v3/auth/callback"
			isUnverifiedRefresh := r.URL.Path == "/api/v3/auth/refresh" && !IsDeviceIDVerified(ctx)
			if isKaelAuthRoute || isUnverifiedRefresh {
				var routeKey string
				routeLimit := DefaultAuthRouteLimit
				if IsDeviceIDVerified(ctx) {
					routeKey = fmt.Sprintf("ratelimit:route:auth:%s", GetDeviceID(ctx))
				} else if ip := extractRemoteIP(r.RemoteAddr); ip != "" {
					routeKey = fmt.Sprintf("ratelimit:route:auth_ip:%s", ip)
					routeLimit = DefaultAuthUnverifiedIPLimit
				}
				if routeKey != "" {
					routeRes := limiter.AllowOrLocal(ctx, routeKey, routeLimit, 1*time.Minute)
					if !routeRes.Allowed {
						writeRateLimitExceeded(w, routeLimit, routeRes, "too many authentication attempts; please retry shortly")
						return
					}
				}
			}

			// 1. Verify access token before assigning a per-user bucket (signed access_token cookie or Bearer header)
			if tokenStr := utils.ExtractAccessToken(r, cookieManager); tokenStr != "" && verifyToken != nil {
				if userID, valErr := verifyToken(ctx, tokenStr); valErr == nil && userID != "" {
					key = fmt.Sprintf("ratelimit:user:%s", userID)
					limit = globalLimit
					limiterType = "user"
				}
			}

			// 2. For session refresh (/api/v3/auth/refresh) when access_token has expired:
			// require both a valid signed refresh_token cookie AND a verified signed _did cookie,
			// and enforce BOTH a refresh-token bucket and a stable refresh-session bucket (keyed by verified device_id)
			// so token rotation cannot bypass the limit while protecting session renewal from unauthenticated IP floods.
			if key == "" && r.Method == http.MethodPost && r.URL.Path == "/api/v3/auth/refresh" && cookieManager != nil {
				if refreshStr, err := cookieManager.GetSignedCookie(r, utils.RefreshTokenCookieName); err == nil && refreshStr != "" && IsDeviceIDVerified(ctx) {
					deviceID := GetDeviceID(ctx)
					if deviceID != "" && deviceID != "anonymous" {
						sessionKey := fmt.Sprintf("ratelimit:refresh_session:%s", deviceID)
						sessionRes := limiter.AllowOrLocal(ctx, sessionKey, globalLimit, 1*time.Minute)
						if !sessionRes.Allowed {
							writeRateLimitExceeded(w, globalLimit, sessionRes, "too many requests: rate limit exceeded")
							return
						}

						key = fmt.Sprintf("ratelimit:refresh_token:%s", utils.HashToken(refreshStr))
						limit = globalLimit
						limiterType = "refresh"
					}
				}
			}

			// 3. If unauthenticated, rate limit by verified signed device_id cookie (isolates devices behind NAT).
			// When the client does NOT present a verified _did cookie (cookieless clients or cookie-dropping scripts),
			// key the unauthenticated limit on client IP so dropping cookies cannot reset the quota.
			if key == "" {
				if IsDeviceIDVerified(ctx) {
					deviceID := GetDeviceID(ctx)
					key = fmt.Sprintf("ratelimit:device:%s", deviceID)
					limit = unauthLimit
					limiterType = "device"
				} else {
					clientIP := extractRemoteIP(r.RemoteAddr)
					if clientIP == "" {
						clientIP = "unknown"
					}
					key = fmt.Sprintf("ratelimit:ip:%s", clientIP)
					// Everyone's first request (before their _did cookie exists) lands here, and a whole
					// campus shares one IP, so this bucket is the shared campus ceiling (and avoids a second Redis hit).
					limit = campusLimit
					limiterType = "device"
					usedIPPrimary = true
				}
			}

			// 4. Evaluate primary sliding window limit (user, refresh_token, or device)
			res, err := limiter.Allow(ctx, key, limit, 1*time.Minute)
			if err != nil {
				slog.Warn("rate limiter primary check redis error",
					slog.String("key", key),
					slog.Any("error", err),
				)
			} else if res != nil {
				w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(limit, 10))
				w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(res.Remaining, 10))
				w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(int64(res.ResetAfter.Seconds()), 10))

				if !res.Allowed {
					writeRateLimitExceeded(w, limit, res, "too many requests: rate limit exceeded")
					return
				}
			}

			// 5. Unauthenticated Campus IP Ceiling safety net (only when primary key wasn't already IP-based,
			// avoiding a redundant second Redis hit per cookieless request).
			if limiterType == "device" && !usedIPPrimary {
				clientIP := extractRemoteIP(r.RemoteAddr)
				if clientIP != "" {
					ipKey := fmt.Sprintf("ratelimit:ip:%s", clientIP)
					ipRes, ipErr := limiter.Allow(ctx, ipKey, campusLimit, 1*time.Minute)
					if ipErr != nil {
						slog.Warn("rate limiter campus ip check redis error",
							slog.String("key", ipKey),
							slog.Any("error", ipErr),
						)
					} else if ipRes != nil && !ipRes.Allowed {
						w.Header().Set("Retry-After", strconv.FormatInt(int64(ipRes.ResetAfter.Seconds()), 10))
						utils.JSON(w, http.StatusTooManyRequests, map[string]any{
							"error":               "campus gateway traffic ceiling exceeded; please retry shortly",
							"retry_after_seconds": int(ipRes.ResetAfter.Seconds()),
						})
						return
					}
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimitExceeded(w http.ResponseWriter, limit int64, res *Result, msg string) {
	w.Header().Set("X-RateLimit-Limit", strconv.FormatInt(limit, 10))
	w.Header().Set("X-RateLimit-Remaining", "0")
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(int64(res.ResetAfter.Seconds()), 10))
	w.Header().Set("Retry-After", strconv.FormatInt(int64(res.ResetAfter.Seconds()), 10))
	utils.JSON(w, http.StatusTooManyRequests, map[string]any{
		"error":               msg,
		"retry_after_seconds": int(res.ResetAfter.Seconds()),
	})
}

func extractRemoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}
