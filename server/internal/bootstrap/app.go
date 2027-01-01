package bootstrap

import (
	"context"
	"crypto/subtle"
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
	"devclubxnst.com/cadence/internal/modules/canvasflow"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/departments"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/pnl"
	"devclubxnst.com/cadence/internal/modules/tasks"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/internal/storage"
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
	optionalAuthMiddleware := auth.OptionalAuthMiddleware(cfg, cookieManager)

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

	chatRepo := chat.NewRepository(dbPool, redisClient).
		WithAudience(festsRepo, eventsRepo).
		WithOutbox(outboxWriter)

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
			isMember, err := festsRepo.IsMemberUser(authCtx, id, userID)
			if err != nil || !isMember {
				return fmt.Errorf("forbidden fest topic")
			}
			return nil
		case "event":
			if _, err := uuid.Parse(id); err != nil {
				return fmt.Errorf("invalid event topic id")
			}
			isMember, err := eventsRepo.IsUserMemberOfEventFest(authCtx, id, userID)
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

	festsService.WithAnnouncementNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		a *fests.Announcement,
		memberUserIDs []string,
	) {
		meta := notifications.FestAnnouncementMetadata{
			AnnouncementID: a.ID,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			Category:       a.Category,
			Title:          a.Title,
		}
		for _, targetUserID := range memberUserIDs {
			if _, err := notifService.SendFestAnnouncement(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send fest announcement notification",
					slog.String("user_id", targetUserID),
					slog.String("announcement_id", a.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	eventsService.WithAnnouncementNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		a *events.Announcement,
		participantUserIDs []string,
	) {
		meta := notifications.EventAnnouncementMetadata{
			AnnouncementID: a.ID,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			EventName:      ev.Name,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			Category:       a.Category,
			Title:          a.Title,
		}
		for _, targetUserID := range participantUserIDs {
			if _, err := notifService.SendEventAnnouncement(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send event announcement notification",
					slog.String("user_id", targetUserID),
					slog.String("announcement_id", a.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	eventsService.WithRegistrationStatusNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		reg *events.Registration,
		status string,
		reason *string,
		targetUserIDs []string,
	) {
		teamID := ""
		if reg.TeamID != nil {
			teamID = *reg.TeamID
		}
		teamName := ""
		if reg.TeamName != nil {
			teamName = *reg.TeamName
		}
		reasonStr := ""
		if reason != nil {
			reasonStr = *reason
		}
		meta := notifications.EventRegistrationStatusMetadata{
			RegistrationID: reg.ID,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			EventName:      ev.Name,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			TeamID:         teamID,
			TeamName:       teamName,
			Status:         status,
			Reason:         reasonStr,
		}
		for _, targetUserID := range targetUserIDs {
			if _, err := notifService.SendEventRegistrationStatus(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send registration status notification",
					slog.String("user_id", targetUserID),
					slog.String("registration_id", reg.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	notifyApprovers := func(notifyCtx context.Context, fest *fests.Fest, meta notifications.ApprovalRequestedMetadata) {
		userIDs, err := festsService.ListOwnerAndOrganiserUserIDs(notifyCtx, fest.ID)
		if err != nil {
			appLogger.Warn("failed to resolve fest approvers for notification",
				slog.String("fest_id", fest.ID),
				slog.String("kind", meta.Kind),
				slog.Any("error", err),
			)
			return
		}
		for _, targetUserID := range userIDs {
			if targetUserID == meta.RequestedBy {
				continue
			}
			if _, err := notifService.SendApprovalRequested(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send approval requested notification",
					slog.String("user_id", targetUserID),
					slog.String("kind", meta.Kind),
					slog.String("entity_id", meta.EntityID),
					slog.Any("error", err),
				)
			}
		}
	}

	festsService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, kind, entityID, title, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        kind,
			EntityID:    entityID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			RequestedBy: requestedBy,
		})
	})

	eventsService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, ev *events.Event, kind, entityID, title, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        kind,
			EntityID:    entityID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			EventSlug:   ev.Slug,
			EventName:   ev.Name,
			RequestedBy: requestedBy,
		})
	})

	tasksService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, taskID, itemID, title string, amount float64, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        "budget_item",
			EntityID:    itemID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			TaskID:      taskID,
			Amount:      amount,
			RequestedBy: requestedBy,
		})
	})

	eventsService.WithEventAccessNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		addedUserIDs []string,
	) {
		meta := notifications.EventAccessGrantedMetadata{
			EventID:    ev.ID,
			EventSlug:  ev.Slug,
			EventName:  ev.Name,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			Visibility: ev.Visibility,
		}
		for _, targetUserID := range addedUserIDs {
			if _, err := notifService.SendEventAccessGranted(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send event access granted notification",
					slog.String("user_id", targetUserID),
					slog.String("event_id", ev.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	// Profit & Loss sheet module (strictly scoped via fest.pnl.* permissions, owner-only by default)
	pnlRepo := pnl.NewRepository(dbPool)
	pnlService := pnl.NewService(pnlRepo, festsService).WithAuditor(auditRecorder)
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

	tasksService.WithBudgetPnLMerger(func(
		mergeCtx context.Context,
		festID, taskID, entryType, title string,
		amount float64,
		reason string,
		proofURL *string,
		actorID string,
	) (string, error) {
		return pnlService.CreateFromBudgetItem(mergeCtx, festID, taskID, entryType, title, amount, reason, proofURL, actorID)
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

	// Mini-Discord Chat module (Postgres + transactional outbox for mention fan-out, Redis perm cache/PubSub)
	chatService := chat.NewService(chatRepo, festsService, mediaStore, limiter, wsHub, appLogger).WithAuditor(auditRecorder)
	chatHandler := chat.NewHandler(chatService)

	// CanvasFlow first-class forms integration (OAuth PKCE, AES-256-GCM tokens, fill links, webhooks)
	cfRepo := canvasflow.NewRepository(dbPool, outboxWriter)
	var cfClient *canvasflow.Client
	var cfTokens *canvasflow.TokenManager
	var cfCipher *canvasflow.TokenCipher
	if cfg.CanvasFlowEnabled() {
		var cErr error
		cfCipher, cErr = canvasflow.NewTokenCipher(cfg.CanvasFlowTokenEncryptionKey())
		if cErr != nil {
			appLogger.Warn("canvasflow disabled: invalid token encryption key", slog.Any("error", cErr))
		} else {
			cfClient = canvasflow.NewClient(cfg.GetCanvasFlowAPIOrigin(), cfg.CanvasFlowClientID, cfg.CanvasFlowClientSecret)
			cfTokens = canvasflow.NewTokenManager(dbPool, cfClient, cfCipher)
		}
	}
	cfService := canvasflow.NewService(
		cfRepo,
		cfClient,
		cfTokens,
		cfCipher,
		festsService,
		redisClient,
		cfg.GetCanvasFlowRedirectURI(),
		cfg.FrontendURL,
		cfg.CanvasFlowWebhookSecretList(),
		appLogger,
	).WithAutoSyncHooks(canvasflow.AutoSyncHooks{
		FestSlugByID: func(hookCtx context.Context, festID string) (string, error) {
			var slug string
			if err := dbPool.QueryRow(hookCtx, `SELECT slug FROM fests WHERE id = $1::uuid`, festID).Scan(&slug); err != nil {
				return "", err
			}
			return slug, nil
		},
		AddFestMember: func(hookCtx context.Context, festSlug, actorUserID, email, name, roleID string) (*string, error) {
			groupIDs := []string{}
			if roleID != "" {
				groupIDs = []string{roleID}
			}
			nameCopy := name
			m, err := festsService.AddMember(hookCtx, festSlug, actorUserID, fests.AddMemberRequest{
				Email:    email,
				Name:     &nameCopy,
				GroupIDs: groupIDs,
			})
			if err != nil {
				if err == fests.ErrMemberAlreadyExists {
					return nil, nil
				}
				return nil, err
			}
			return m.UserID, nil
		},
		IsEventOrganiser: func(hookCtx context.Context, festID, eventID, userID string) (bool, error) {
			return eventsRepo.IsEventOrganiser(hookCtx, festID, eventID, userID)
		},
		GetEventCapacity: func(hookCtx context.Context, festID, eventID string) (*canvasflow.EventCapacitySnapshot, error) {
			info, err := eventsRepo.GetEventCapacityInfo(hookCtx, festID, eventID)
			if err != nil {
				return nil, err
			}
			return &canvasflow.EventCapacitySnapshot{
				EventID:           info.EventID,
				EventSlug:         info.EventSlug,
				ParticipationMode: info.ParticipationMode,
				MaxCapacity:       info.MaxCapacity,
				ConfirmedCount:    info.ConfirmedCount,
			}, nil
		},
		RegisterSoloWithMode: func(hookCtx context.Context, festID, eventID, actorUserID, email, name, status string) (*string, error) {
			var slug string
			if err := dbPool.QueryRow(hookCtx, `SELECT slug FROM fests WHERE id = $1::uuid`, festID).Scan(&slug); err != nil {
				return nil, err
			}
			nameCopy := name
			var resolvedUID *string
			if m, mErr := festsService.AddMember(hookCtx, slug, actorUserID, fests.AddMemberRequest{
				Email: email,
				Name:  &nameCopy,
			}); mErr == nil && m != nil {
				resolvedUID = m.UserID
			}
			if err := eventsRepo.UpsertSoloRegistrationFromImport(hookCtx, eventID, resolvedUID, email, status); err != nil {
				return nil, err
			}
			return resolvedUID, nil
		},
		SyncEventRegEnd: func(hookCtx context.Context, festID, eventID string, regEnd *time.Time) error {
			return eventsRepo.SyncEventRegEnd(hookCtx, festID, eventID, regEnd)
		},
	})
	cfHandler := canvasflow.NewHandler(cfService, cfg.FrontendURL)

	// Fest departments, department heads & task/member analytics
	deptRepo := departments.NewRepository(dbPool)
	deptService := departments.NewService(deptRepo, festsService).WithAuditor(auditRecorder).WithMemberVerifier(festsRepo.IsMemberIDInFest)
	deptHandler := departments.NewHandler(deptService)

	// Fest-wide Check-Ins (HMAC tickets, chained gates, team-leader scans, self check-in codes, analytics & CSV export)
	checkinsRepo := checkins.NewRepository(dbPool)
	checkinsSigner := checkins.NewTicketSigner(cfg.JWTAccessSecret)
	checkinsService := checkins.NewService(checkinsRepo, festsService, checkinsSigner).WithAuditor(auditRecorder).WithMemberIDReader(
		festsRepo.GetMemberIDByUser,
	).WithEventTeamReaders(
		eventsRepo.FindUserTeamRoster,
		func(listCtx context.Context, eventID string) ([]checkins.EventTeamRoster, error) {
			rosters, err := eventsRepo.ListEventTeamRosters(listCtx, eventID)
			if err != nil {
				return nil, err
			}
			out := make([]checkins.EventTeamRoster, 0, len(rosters))
			for _, tr := range rosters {
				out = append(out, checkins.EventTeamRoster{
					TeamID:        tr.TeamID,
					TeamName:      tr.TeamName,
					MemberUserIDs: tr.MemberUserIDs,
				})
			}
			return out, nil
		},
	)
	checkinsHandler := checkins.NewHandler(checkinsService)

	// Event Judging (tracks, rounds, rubrics, judge panels, queue/ETA, scoring, locking, CSV import, exports, audit & live leaderboards)
	judgingRepo := judging.NewRepository(dbPool).WithExternalReaders(judging.ExternalSeamReaders{
		IsFestJudge: func(rCtx context.Context, festID, userID string) (bool, error) {
			return festsRepo.UserHasSystemRole(rCtx, festID, userID, fests.SystemGroupJudge)
		},
		ListFestJudges: func(rCtx context.Context, festID string) ([]judging.FestJudgeMember, error) {
			members, err := festsRepo.ListMembersBySystemRole(rCtx, festID, fests.SystemGroupJudge)
			if err != nil {
				return nil, err
			}
			out := make([]judging.FestJudgeMember, 0, len(members))
			for _, m := range members {
				out = append(out, judging.FestJudgeMember{
					MemberID: m.MemberID,
					UserID:   m.UserID,
					Name:     m.Name,
					Email:    m.Email,
				})
			}
			return out, nil
		},
		ListEligibleEntries: func(rCtx context.Context, ev *judging.EventInfo) ([]judging.EligibleEntry, error) {
			snaps, err := eventsRepo.ListConfirmedEntrySnapshots(rCtx, ev.ID, ev.ParticipationMode)
			if err != nil {
				return nil, err
			}
			out := make([]judging.EligibleEntry, 0, len(snaps))
			for _, s := range snaps {
				out = append(out, judging.EligibleEntry{
					TeamID:       s.TeamID,
					TeamName:     s.TeamName,
					UserID:       s.UserID,
					UserName:     s.UserName,
					UserEmail:    s.UserEmail,
					LeaderEmail:  s.LeaderEmail,
					MemberEmails: s.MemberEmails,
				})
			}
			return out, nil
		},
		ListTeamMembersMap: func(rCtx context.Context, eventID string) (map[string][]judging.TeamMemberContact, error) {
			snaps, err := eventsRepo.ListTeamContactSnapshots(rCtx, eventID)
			if err != nil {
				return nil, err
			}
			out := make(map[string][]judging.TeamMemberContact, len(snaps))
			for tid, list := range snaps {
				for _, c := range list {
					out[tid] = append(out[tid], judging.TeamMemberContact{
						UserID:   c.UserID,
						Name:     c.Name,
						Email:    c.Email,
						IsLeader: c.IsLeader,
					})
				}
			}
			return out, nil
		},
		ListUserTeamIDsInEvent:   eventsRepo.ListUserTeamIDs,
		FormBelongsToFest:        cfRepo.FormBelongsToFest,
		ListSubmittedSubjectKeys: cfRepo.ListSubmittedSubjectKeys,
		ListFormResponses: func(rCtx context.Context, festID, formID string, onlyShortlisted bool) ([]judging.FormResponseSnapshot, error) {
			rows, err := cfRepo.ListResponsesForMatching(rCtx, festID, formID, onlyShortlisted)
			if err != nil {
				return nil, err
			}
			out := make([]judging.FormResponseSnapshot, 0, len(rows))
			for _, row := range rows {
				answers := make([]judging.FormAnswer, 0, len(row.Answers))
				for _, a := range row.Answers {
					answers = append(answers, judging.FormAnswer{
						FieldID: a.FieldID,
						Status:  a.Status,
						Value:   a.Value,
					})
				}
				out = append(out, judging.FormResponseSnapshot{
					ID:              row.ID,
					ExternalID:      row.ExternalID,
					TeamID:          row.TeamID,
					UserID:          row.UserID,
					ShortlistStatus: row.ShortlistStatus,
					Answers:         answers,
				})
			}
			return out, nil
		},
	})
	judgingService := judging.NewService(judgingRepo, festsService).WithEventOrganiserChecker(
		func(checkCtx context.Context, festID, eventID, userID string) (bool, error) {
			return eventsRepo.IsEventOrganiser(checkCtx, festID, eventID, userID)
		},
	).WithRealtimePublisher(wsHub).WithAuditor(auditRecorder).WithPanelsReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, recipients []judging.PanelsReleasedRecipient) {
			for _, rec := range recipients {
				meta := notifications.JudgingReleaseMetadata{
					FestSlug:  fest.Slug,
					FestName:  fest.Name,
					EventID:   ev.ID,
					EventSlug: ev.Slug,
					EventName: ev.Name,
					RoundID:   round.ID,
					RoundName: round.Name,
					PanelName: rec.PanelName,
					Venue:     rec.Venue,
					ETA:       rec.ETA,
					Role:      rec.Role,
				}
				if round.TrackID != nil {
					meta.TrackID = *round.TrackID
					meta.TrackName = round.TrackName
				}
				if _, err := notifService.SendJudgingPanelsReleased(notifyCtx, rec.UserID, fest.ID, meta); err != nil {
					appLogger.Warn("failed to send judging panels released notification", slog.String("user_id", rec.UserID), slog.Any("error", err))
				}
			}
		},
	).WithLeaderboardReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, userIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
			}
			if round.TrackID != nil {
				meta.TrackID = *round.TrackID
				meta.TrackName = round.TrackName
			}
			for _, uid := range userIDs {
				if _, err := notifService.SendJudgingLeaderboardReleased(notifyCtx, uid, fest.ID, meta); err != nil {
					appLogger.Warn("failed to send judging leaderboard released notification", slog.String("user_id", uid), slog.Any("error", err))
				}
			}
		},
	).WithSubmissionFormReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, userIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
			}
			if round.TrackID != nil {
				meta.TrackID = *round.TrackID
				meta.TrackName = round.TrackName
			}
			if round.FormID != nil {
				meta.FormID = *round.FormID
			}
			for _, uid := range userIDs {
				if _, err := notifService.SendJudgingSubmissionFormReleased(notifyCtx, uid, fest.ID, meta); err != nil {
					appLogger.Warn("failed to send judging submission form released notification", slog.String("user_id", uid), slog.Any("error", err))
				}
			}
		},
	)
	judgingHandler := judging.NewHandler(judgingService)

	// Fest Hospitality (guest records, organiser/volunteer POCs, arrival timelines & guest-linked budget items)
	hospRepo := hospitality.NewRepository(dbPool)
	hospService := hospitality.NewService(hospRepo, festsService).WithAuditor(auditRecorder).WithMemberResolver(
		func(rCtx context.Context, festID, memberID string) (*hospitality.MemberSnapshot, error) {
			m, err := festsRepo.ResolveEligibleMember(rCtx, festID, memberID)
			if err != nil {
				return nil, err
			}
			return &hospitality.MemberSnapshot{
				MemberID:    m.MemberID,
				UserID:      m.UserID,
				Name:        m.Name,
				Email:       m.Email,
				IsOrganiser: m.IsOrganiser,
			}, nil
		},
	).WithBudgetPnLMerger(
		func(mergeCtx context.Context, festID, entryType, title string, amount float64, reason string, proofURL *string, actorID string) (string, error) {
			return pnlService.CreateFromHospitalityBudget(mergeCtx, festID, entryType, title, amount, reason, proofURL, actorID)
		},
	).WithApprovalNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, guestID, itemID, title string, amount float64, requestedBy string) {
			notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
				Kind:        "hospitality_budget_item",
				EntityID:    itemID,
				Title:       title,
				FestSlug:    fest.Slug,
				FestName:    fest.Name,
				Amount:      amount,
				RequestedBy: requestedBy,
			})
		},
	)
	hospHandler := hospitality.NewHandler(hospService)

	router.Route("/api/v3", func(r chi.Router) {
		r.Get("/health", healthHandlerWithState(cfg, dbPool, redisClient, mailQueue, dbState, appLogger))
		r.Group(func(r chi.Router) {
			r.Use(RequireDBMiddleware(dbState))
			r.Use(fests.ArchivedFreezeMiddleware(dbPool))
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
			canvasflow.RegisterRoutes(r, cfHandler, authMiddleware, optionalAuthMiddleware)
			departments.RegisterRoutes(r, deptHandler, authMiddleware)
			checkins.RegisterRoutes(r, checkinsHandler, authMiddleware)
			judging.RegisterRoutes(r, judgingHandler, authMiddleware)
			hospitality.RegisterRoutes(r, hospHandler, authMiddleware)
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
