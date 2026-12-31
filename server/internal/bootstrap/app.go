package bootstrap

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/backup"
	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/mailer"
	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/pnl"
	"devclubxnst.com/cadence/internal/modules/tasks"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/logger"
	"devclubxnst.com/cadence/pkg/utils"
)

// Application encapsulates shared resources, background workers, and routing.
type Application struct {
	Config        *config.Config
	DB            *pgxpool.Pool
	DBState       *DBState
	Redis         *redis.Client
	Mailer        *mailer.Mailer
	MailQueue     *mailer.Queue
	Limiter       *ratelimit.Limiter
	Realtime      *realtime.Hub
	Logger        *slog.Logger
	Router        *chi.Mux
	CookieManager *utils.CookieManager
	degradedStart bool
}

// IsDegraded reports whether the application started in degraded mode or the database is currently unavailable.
func (a *Application) IsDegraded() bool {
	if a == nil {
		return true
	}
	if a.DBState != nil && !a.DBState.IsReady() {
		return true
	}
	return a.degradedStart
}

// NewApplication boots config, database, redis, rabbitmq mail queue, structured logger, and v3 module routes.
func NewApplication(ctx context.Context) (*Application, error) {
	cfg, err := config.NewConfig()
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	appLogger := logger.NewLogger(cfg.IsProduction())

	dbPool, err := database.NewPoolWithOptions(ctx, cfg.DatabaseURL, database.PoolOptions{
		MaxConns:        cfg.PGMaxConns,
		MinConns:        cfg.PGMinConns,
		SkipInitialPing: true,
	})
	if err != nil {
		return nil, fmt.Errorf("connect db pool: %w", err)
	}

	dbState := NewDBState(true)
	pgPingCtx, pgPingCancel := context.WithTimeout(ctx, 2*time.Second)
	pgPingErr := dbPool.Ping(pgPingCtx)
	pgPingCancel()
	if pgPingErr != nil {
		dbState = NewDBState(false)
		appLogger.Warn("PostgreSQL unreachable at startup; running in degraded mode until database is available", slog.Any("error", pgPingErr))
		dbState.StartRecoveryMonitor(ctx, dbPool, appLogger, 2*time.Second)
	}

	redisClient, err := database.NewRedisClientWithOptions(ctx, cfg.RedisURL, database.RedisPoolOptions{
		PoolSize:        cfg.RedisPoolSize,
		MinIdleConns:    cfg.RedisMinIdleConns,
		SkipInitialPing: true,
	})
	if err != nil {
		return nil, fmt.Errorf("connect redis client: %w", err)
	}

	degradedStart := pgPingErr != nil
	redisPingCtx, redisPingCancel := context.WithTimeout(ctx, 2*time.Second)
	redisPingErr := redisClient.Ping(redisPingCtx).Err()
	redisPingCancel()
	if redisPingErr != nil {
		degradedStart = true
		appLogger.Warn("Redis unreachable at startup; running in degraded mode until Redis is available", slog.Any("error", redisPingErr))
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
			degradedStart = true
			appLogger.Warn("RabbitMQ mail queue connection failed; mail queue disabled", slog.Any("error", err))
		} else {
			mailQueue.StartConsumers(ctx, cfg.MailWorkers)
		}
	} else {
		appLogger.Info("mailer disabled: MAIL_ENABLED=false")
		if cfg.RabbitMQURL != "" {
			rabbitPingCtx, rabbitPingCancel := context.WithTimeout(ctx, 2*time.Second)
			if rabbitErr := pingRabbitMQ(rabbitPingCtx, cfg.RabbitMQURL); rabbitErr != nil {
				degradedStart = true
				appLogger.Warn("RabbitMQ unreachable at startup; running in degraded mode until RabbitMQ is available", slog.Any("error", rabbitErr))
			}
			rabbitPingCancel()
		}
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
	router.Use(pkgAudit.RequestMetaMiddleware)
	router.Use(logger.HTTPMiddleware(appLogger))
	router.Use(middleware.Recoverer)

	// Global request body size limiter (2 MiB default; multipart image uploads enforce their own 10 MiB limit via media.ReadMultipartImage)
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.URL.Path != "/api/v3/ws" && !media.IsMultipartUpload(r) {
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

	// Shared transactional outbox writer & strongly-typed audit recorder
	outboxWriter := outbox.NewWriter(dbPool)
	auditRecorder := auditMod.NewOutboxRecorder(outboxWriter)

	// Dedicated R2 media store (optional until R2_MEDIA_BUCKET is configured)
	var mediaStore storage.ObjectStore
	if cfg.MediaStorageEnabled() {
		r2Store, r2Err := storage.NewR2Store(storage.R2Config{
			Endpoint:        cfg.MediaEndpoint(),
			AccessKeyID:     cfg.MediaAccessKeyID(),
			SecretAccessKey: cfg.MediaSecretAccessKey(),
			Bucket:          cfg.R2MediaBucket,
			PublicBaseURL:   cfg.GetR2MediaPublicURL(),
			UseSSL:          cfg.R2MediaUseSSL,
		})
		if r2Err != nil {
			appLogger.Warn("media R2 store disabled", slog.Any("error", r2Err))
		} else {
			mediaStore = r2Store
		}
	} else {
		appLogger.Info("media R2 store disabled: R2_MEDIA_BUCKET not configured")
	}

	// Fests, RBAC, sponsors & lazy email invites module
	festsRepo := fests.NewRepository(dbPool, outboxWriter, auditRecorder)
	festsService := fests.NewService(festsRepo, mediaStore)
	festsHandler := fests.NewHandler(festsService)

	// Events & Teams module (wires child-event hooks into fests so fests never queries events directly)
	eventsRepo := events.NewRepository(dbPool, outboxWriter, auditRecorder)
	festsRepo.
		WithEventBoundsChecker(eventsRepo.HasEventsOutsideBoundsTx).
		WithExtraMediaKeysCollector(eventsRepo.CollectFestBannerKeysTx)
	eventsService := events.NewService(eventsRepo, festsService, mediaStore)
	eventsHandler := events.NewHandler(eventsService)

	// Fest-wide Tasks module (plugs into events, timeline items, sponsors, or any future entity via polymorphic links)
	tasksRepo := tasks.NewRepository(dbPool, auditRecorder)
	tasksService := tasks.NewService(tasksRepo, festsService).
		WithEventOrganiserChecker(eventsService.IsEventOrganiserForLink)
	tasksHandler := tasks.NewHandler(tasksService)

	eventsService.WithFestTasksProvider(func(
		ctx context.Context,
		festID, userID string,
		canReadAllTasks bool,
		organiserEventIDs, organiserItemIDs []string,
		from, to *time.Time,
		includeUnscheduled bool,
	) ([]events.FestTimelineTask, error) {
		rows, err := tasksService.ListTasksForFestTimeline(ctx, festID, userID, canReadAllTasks, organiserEventIDs, organiserItemIDs, from, to, includeUnscheduled)
		if err != nil {
			return nil, err
		}
		out := make([]events.FestTimelineTask, 0, len(rows))
		for _, row := range rows {
			out = append(out, events.FestTimelineTask{
				ID:          row.ID,
				Title:       row.Title,
				Description: row.Description,
				Status:      row.Status,
				Priority:    row.Priority,
				Deadline:    row.Deadline,
				LinkedType:  row.LinkedType,
				LinkedID:    row.LinkedID,
			})
		}
		return out, nil
	})

	// v3 Auth module (Kael for identity, Cadence-owned JWT + refresh tokens, minimal users: id, email, name)
	authRepo := auth.NewRepository(dbPool)
	authService := auth.NewService(authRepo, kaelClient, cfg).
		WithLogger(appLogger).
		WithAuditor(auditRecorder).
		AddOnUserAuthenticated("claim_fest_memberships", festsService.ClaimPendingMemberships).
		AddOnUserAuthenticated("claim_event_allowlist", eventsService.ClaimPendingAllowlist)
	authHandler := auth.NewHandler(authService, cookieManager, cfg)
	authMiddleware := auth.AuthMiddleware(cfg, cookieManager)

	// Scheduled PostgreSQL backups to Cloudflare R2 (disabled when BACKUP_DISABLED=true or R2_* unset)
	backupService, err := backup.New(cfg, appLogger, auditRecorder)
	if err != nil {
		appLogger.Warn("database backup disabled", slog.Any("error", err))
	} else if backupService != nil {
		backupService.Start(ctx)
	} else if cfg.BackupDisabled {
		appLogger.Info("database backup disabled: BACKUP_DISABLED=true")
	} else {
		appLogger.Info("database backup disabled: R2 credentials not configured")
	}

	// Realtime WebSocket Hub, Redis Pub/Sub Broker & single-use Ticket Store
	wsBroker := realtime.NewRedisBroker(redisClient, appLogger)
	wsHub := realtime.NewHub(realtime.HubConfig{
		MaxConns:        cfg.WSMaxConns,
		MaxConnsPerUser: cfg.WSMaxConnsPerUser,
		Logger:          appLogger,
	}, wsBroker)
	wsHub.StartBroker(ctx)

	chatRepo := chat.NewRepository(dbPool, redisClient)

	wsAuthorizer := func(authCtx context.Context, userID, topic string) error {
		prefix, id, ok := realtime.ParseTopic(topic)
		if !ok {
			return fmt.Errorf("invalid topic")
		}
		switch prefix {
		case "user":
			if id != userID {
				return fmt.Errorf("forbidden user topic")
			}
			return nil
		case "fest":
			if _, err := uuid.Parse(id); err != nil {
				return fmt.Errorf("invalid fest topic id")
			}
			var isMember bool
			err := dbPool.QueryRow(authCtx, `
				SELECT EXISTS(
					SELECT 1 FROM fest_members
					WHERE fest_id = $1::uuid AND user_id = $2::uuid
				)
			`, id, userID).Scan(&isMember)
			if err != nil || !isMember {
				return fmt.Errorf("forbidden fest topic")
			}
			return nil
		case "event":
			if _, err := uuid.Parse(id); err != nil {
				return fmt.Errorf("invalid event topic id")
			}
			var isMember bool
			err := dbPool.QueryRow(authCtx, `
				SELECT EXISTS(
					SELECT 1
					FROM events e
					JOIN fest_members fm ON fm.fest_id = e.fest_id
					WHERE e.id = $1::uuid AND fm.user_id = $2::uuid
				)
			`, id, userID).Scan(&isMember)
			if err != nil || !isMember {
				return fmt.Errorf("forbidden event topic")
			}
			return nil
		case "chat":
			if _, err := uuid.Parse(id); err != nil {
				return fmt.Errorf("invalid chat topic id")
			}
			canRead, err := chatRepo.CanReadChannel(authCtx, id, userID)
			if err != nil || !canRead {
				return fmt.Errorf("forbidden chat topic")
			}
			return nil
		default:
			return fmt.Errorf("unsupported topic prefix")
		}
	}

	wsHandler := realtime.NewHandler(
		wsHub,
		realtime.NewRedisTicketStore(redisClient),
		cfg.WSTicketTTL,
		cfg.FrontendURL,
		wsAuthorizer,
		appLogger,
	)

	// Notifications module (persists in Postgres + pushes live over WebSockets)
	notifRepo := notifications.NewRepository(dbPool)
	notifService := notifications.NewService(notifRepo, wsHub, appLogger)
	notifHandler := notifications.NewHandler(notifService)
	notifService.StartDeadlineReminderWorker(ctx, 15*time.Minute)

	tasksService.WithTaskAssignedNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		task *tasks.Task,
		assigneeUserIDs []string,
		assignedBy string,
	) {
		meta := notifications.TaskAssignedMetadata{
			TaskID:     task.ID,
			TaskTitle:  task.Title,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			Priority:   task.Priority,
			Deadline:   task.Deadline,
			AssignedBy: assignedBy,
		}
		for _, targetUserID := range assigneeUserIDs {
			if _, err := notifService.SendTaskAssigned(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send task assigned notification", slog.String("user_id", targetUserID), slog.Any("error", err))
			}
		}
	})

	// Profit & Loss sheet module (strictly scoped via fest.pnl.* permissions, owner-only by default)
	pnlRepo := pnl.NewRepository(dbPool)
	pnlService := pnl.NewService(pnlRepo, festsService)
	pnlHandler := pnl.NewHandler(pnlService)

	tasksService.WithTaskFinanceSync(func(
		syncCtx context.Context,
		fest *fests.Fest,
		task *tasks.Task,
		actorID string,
		proofURL *string,
		note string,
	) {
		entryType := pnl.EntryTypeExpense
		if task.BudgetType != nil && *task.BudgetType != "" {
			entryType = *task.BudgetType
		}
		var actual float64
		if task.ActualAmount != nil {
			actual = *task.ActualAmount
		}
		if err := pnlService.SyncFromTask(syncCtx, fest.ID, task.ID, entryType, task.Title, task.BudgetAmount, actual, proofURL, note, actorID); err != nil {
			appLogger.Warn("failed to sync task finance to P&L sheet", slog.String("task_id", task.ID), slog.Any("error", err))
		}
	})

	tasksService.WithCommentMentionNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		taskID, taskTitle string,
		comment *tasks.Comment,
		mentionedUserIDs []string,
	) {
		snippet := comment.Body
		if len(snippet) > 120 {
			snippet = snippet[:120]
		}
		meta := notifications.TaskCommentMentionMetadata{
			TaskID:     taskID,
			TaskTitle:  taskTitle,
			CommentID:  comment.ID,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			AuthorID:   comment.AuthorID,
			AuthorName: comment.AuthorName,
			Snippet:    snippet,
		}
		for _, targetUserID := range mentionedUserIDs {
			if _, err := notifService.SendTaskCommentMention(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send comment mention notification", slog.String("user_id", targetUserID), slog.Any("error", err))
			}
		}
	})

	// Mini-Discord Chat module (Postgres source of truth, Redis perm cache/PubSub, RabbitMQ mention fan-out)
	chatService := chat.NewService(chatRepo, festsService, mediaStore, limiter, wsHub, appLogger)
	var chatNotifBroker amqpqueue.Broker
	if cfg.RabbitMQURL != "" {
		if b, bErr := amqpqueue.NewAMQPBroker(amqpqueue.Config{
			URL:            cfg.RabbitMQURL,
			QueueName:      chat.NotificationQueueName,
			DLQName:        chat.NotificationDLQName,
			ConsumerPrefix: "api-chat-pub",
			Prefetch:       1,
			MaxRetries:     amqpqueue.DefaultMaxRetries,
			PublishTimeout: 5 * time.Second,
			Logger:         appLogger.With(slog.String("component", "chat_notif_amqp")),
		}); bErr != nil {
			appLogger.Warn("chat notification AMQP publisher unavailable; falling back to async in-process fan-out", slog.Any("error", bErr))
		} else {
			chatNotifBroker = b
		}
	}
	chatService.WithNotificationEnqueuer(func(enqCtx context.Context, job chat.NotificationJob) error {
		if chatNotifBroker != nil && chatNotifBroker.IsHealthy() {
			payload, mErr := json.Marshal(job)
			if mErr != nil {
				return mErr
			}
			return chatNotifBroker.Publish(enqCtx, payload)
		}
		go func() {
			bgCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			recipients, rErr := chatRepo.ResolveMentionRecipients(bgCtx, job)
			if rErr != nil {
				appLogger.Warn("chat mention fallback resolution failed", slog.String("channel_id", job.ChannelID), slog.Any("error", rErr))
				return
			}
			for _, rec := range recipients {
				if rec.UserID == "" || rec.UserID == job.AuthorID {
					continue
				}
				_, _ = notifService.SendChatMention(bgCtx, rec.UserID, job.FestID, notifications.ChatMentionMetadata{
					ChannelID:   job.ChannelID,
					ChannelName: job.ChannelName,
					MessageID:   job.MessageID,
					FestSlug:    job.FestSlug,
					FestName:    job.FestName,
					AuthorID:    job.AuthorID,
					AuthorName:  job.AuthorName,
					MentionKind: rec.Kind,
					Snippet:     job.Snippet,
				})
			}
		}()
		return nil
	})
	chatHandler := chat.NewHandler(chatService)

	router.Route("/api/v3", func(r chi.Router) {
		r.Get("/health", healthHandlerWithState(cfg, dbPool, redisClient, mailQueue, dbState, appLogger))
		r.Group(func(r chi.Router) {
			r.Use(RequireDBMiddleware(dbState))
			r.With(authMiddleware).Post("/ws/ticket", wsHandler.HandleIssueTicket)
			r.Get("/ws", wsHandler.HandleConnect)
			notifications.RegisterRoutes(r, notifHandler, authMiddleware)
			media.RegisterRoutes(r, mediaStore)
			auth.RegisterRoutes(r, authHandler, authMiddleware)
			fests.RegisterRoutes(r, festsHandler, authMiddleware)
			events.RegisterRoutes(r, eventsHandler, authMiddleware)
			tasks.RegisterRoutes(r, tasksHandler, authMiddleware)
			pnl.RegisterRoutes(r, pnlHandler, authMiddleware)
			chat.RegisterRoutes(r, chatHandler, authMiddleware)
		})
	})

	return &Application{
		Config:        cfg,
		DB:            dbPool,
		DBState:       dbState,
		Redis:         redisClient,
		Mailer:        mailClient,
		MailQueue:     mailQueue,
		Limiter:       limiter,
		Realtime:      wsHub,
		Logger:        appLogger,
		Router:        router,
		CookieManager: cookieManager,
		degradedStart: degradedStart,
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
