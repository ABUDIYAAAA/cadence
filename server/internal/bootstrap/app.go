package bootstrap

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/backup"
	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/mailer"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/utils"
)

// Application encapsulates shared resources, background workers, and routing.
type Application struct {
	Config        *config.Config
	DB            *pgxpool.Pool
	Redis         *redis.Client
	Mailer        *mailer.Mailer
	MailQueue     *mailer.Queue
	Limiter       *ratelimit.Limiter
	Logger        *slog.Logger
	Router        *chi.Mux
	CookieManager *utils.CookieManager
}

// NewApplication boots config, database, redis, rabbitmq mail queue, structured logger, and v3 module routes.
func NewApplication(ctx context.Context) (*Application, error) {
	cfg, err := config.NewConfig()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	appLogger := logger.NewLogger(cfg.IsProduction())

	dbPool, err := database.NewPoolWithOptions(ctx, cfg.DatabaseURL, database.PoolOptions{
		MaxConns: cfg.PGMaxConns,
		MinConns: cfg.PGMinConns,
	})
	if err != nil {
		return nil, fmt.Errorf("connect db pool: %w", err)
	}

	redisClient, err := database.NewRedisClientWithOptions(ctx, cfg.RedisURL, database.RedisPoolOptions{
		PoolSize:     cfg.RedisPoolSize,
		MinIdleConns: cfg.RedisMinIdleConns,
	})
	if err != nil {
		return nil, fmt.Errorf("connect redis client: %w", err)
	}

	limiter := ratelimit.NewLimiter(redisClient)

	var (
		mailClient *mailer.Mailer
		mailQueue  *mailer.Queue
	)
	if cfg.MailEnabled {
		templateEngine, err := mailer.NewTemplateEngine()
		if err != nil {
			return nil, fmt.Errorf("init mailer template engine: %w", err)
		}

		mailClient, err = mailer.NewMailer(cfg, templateEngine)
		if err != nil {
			return nil, fmt.Errorf("init mailer: %w", err)
		}

		mailQueue, err = mailer.NewQueue(cfg.RabbitMQURL, mailClient)
		if err != nil {
			appLogger.Warn("RabbitMQ mail queue connection failed; mail queue disabled", slog.Any("error", err))
		} else {
			mailQueue.StartConsumers(ctx, cfg.MailWorkers)
		}
	} else {
		appLogger.Info("mailer disabled: MAIL_ENABLED=false")
	}

	cookieManager := utils.NewCookieManager(
		cfg.CookieSecret,
		cfg.CookieDomain,
		cfg.CookieSecure,
		cfg.CookieSameSite,
	)

	router := chi.NewRouter()

	router.Use(middleware.RequestID)
	router.Use(middleware.RealIP)
	router.Use(logger.HTTPMiddleware(appLogger))
	router.Use(middleware.Recoverer)

	// Global request body size limiter (2 MiB)
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
			}
			next.ServeHTTP(w, r)
		})
	})

	router.Use(secureHeadersMiddleware(cfg.IsProduction()))

	router.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{cfg.FrontendURL},
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token"},
		ExposedHeaders:   []string{"Link", "X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           300,
	}))

	// Kael OIDC client (identity only; Cadence issues its own JWT access & refresh tokens)
	kaelClient := auth.NewKaelClient(auth.KaelConfig{
		Issuer:       cfg.GetKaelIssuer(),
		ClientID:     cfg.KaelClientID,
		ClientSecret: cfg.KaelClientSecret,
		RedirectURI:  cfg.GetKaelRedirectURI(),
	}, nil).WithLogger(appLogger)

	verifyAccessToken := func(ctx context.Context, token string) (string, error) {
		deviceID := ratelimit.GetDeviceID(ctx)
		if !ratelimit.IsDeviceIDVerified(ctx) || deviceID == "" || deviceID == "anonymous" {
			return "", utils.ErrInvalidToken
		}
		claims, err := utils.ValidateAccessToken(token, cfg.JWTAccessSecret)
		if err != nil {
			return "", err
		}
		if claims.DeviceID == "" || subtle.ConstantTimeCompare([]byte(claims.DeviceID), []byte(deviceID)) != 1 {
			return "", utils.ErrInvalidToken
		}
		return claims.UserID, nil
	}

	router.Use(ratelimit.DeviceIDMiddleware(cookieManager))
	router.Use(ratelimit.RateLimitMiddleware(limiter, cfg, cookieManager, verifyAccessToken))

	// v3 Auth module (Kael for identity, Cadence-owned JWT + refresh tokens, minimal users: id, email, name)
	authRepo := auth.NewRepository(dbPool)
	authService := auth.NewService(authRepo, kaelClient, cfg)
	authHandler := auth.NewHandler(authService, cookieManager, cfg)
	authMiddleware := auth.AuthMiddleware(cfg, cookieManager)

	// Scheduled PostgreSQL backups to Cloudflare R2 (disabled when BACKUP_DISABLED=true or R2_* unset)
	backupService, err := backup.New(cfg, appLogger, nil)
	if err != nil {
		appLogger.Warn("database backup disabled", slog.Any("error", err))
	} else if backupService != nil {
		backupService.Start(ctx)
	} else if cfg.BackupDisabled {
		appLogger.Info("database backup disabled: BACKUP_DISABLED=true")
	} else {
		appLogger.Info("database backup disabled: R2 credentials not configured")
	}

	router.Route("/api/v3", func(r chi.Router) {
		r.Get("/health", HealthHandler(cfg, dbPool, redisClient, mailQueue))
		auth.RegisterRoutes(r, authHandler, authMiddleware)
	})

	return &Application{
		Config:        cfg,
		DB:            dbPool,
		Redis:         redisClient,
		Mailer:        mailClient,
		MailQueue:     mailQueue,
		Limiter:       limiter,
		Logger:        appLogger,
		Router:        router,
		CookieManager: cookieManager,
	}, nil
}

// secureHeadersMiddleware sets industry-standard HTTP security headers.
func secureHeadersMiddleware(isProduction bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("X-XSS-Protection", "1; mode=block")
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

			if isProduction {
				w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}

			next.ServeHTTP(w, r)
		})
	}
}
