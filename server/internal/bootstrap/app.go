package bootstrap

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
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

	if cfg.RabbitMQURL != "" {
		rabbitPingCtx, rabbitPingCancel := context.WithTimeout(ctx, 2*time.Second)
		if rabbitErr := pingRabbitMQ(rabbitPingCtx, cfg.RabbitMQURL); rabbitErr != nil {
			degradedStart = true
			appLogger.Warn("RabbitMQ unreachable at startup; running in degraded mode until RabbitMQ is available", slog.Any("error", rabbitErr))
		}
		rabbitPingCancel()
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

	// Global request body size limiter (2 MiB default; only explicit multipart upload routes may exceed 2 MiB).
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.URL.Path != "/api/v3/ws" && !(media.IsMultipartUpload(r) && isAllowedMultipartUploadPath(r.URL.Path)) {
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

	authRepo := auth.NewRepository(dbPool)
	tokenVersionStore := auth.NewTokenVersionStore(redisClient).WithDBLookup(authRepo.GetTokenVersion)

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
		ok, tvErr := tokenVersionStore.CheckToken(ctx, claims.UserID, claims.DeviceID, claims.TokenVersion)
		if tvErr != nil || !ok {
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
	authService := auth.NewService(authRepo, kaelClient, cfg).
		WithLogger(appLogger).
		WithAuditor(auditRecorder).
		WithTokenVersionStore(tokenVersionStore).
		AddOnUserAuthenticated("claim_fest_memberships", festsService.ClaimPendingMemberships).
		AddOnUserAuthenticated("claim_event_allowlist", eventsService.ClaimPendingAllowlist)
	authHandler := auth.NewHandler(authService, cookieManager, cfg)
	authMiddleware := auth.AuthMiddlewareWithStore(cfg, cookieManager, tokenVersionStore)
	optionalAuthMiddleware := auth.OptionalAuthMiddlewareWithStore(cfg, cookieManager, tokenVersionStore)

	// Scheduled PostgreSQL backups and task deadline reminders run in cmd/worker (SYS-MED-02)
	// so multi-replica cmd/api instances never run overlapping pg_dump jobs or duplicate reminder loops.

	// Realtime WebSocket Hub, Redis Pub/Sub Broker & single-use Ticket Store
	wsBroker := realtime.NewRedisBroker(redisClient, appLogger)
	wsHub := realtime.NewHub(realtime.HubConfig{
		MaxConns:        cfg.WSMaxConns,
		MaxConnsPerUser: cfg.WSMaxConnsPerUser,
		Logger:          appLogger,
	}, wsBroker).WithPresenceStore(realtime.NewRedisPresenceStore(redisClient))
	wsHub.StartBroker(ctx)

	chatRepo := chat.NewRepository(dbPool, redisClient).
		WithAudience(festsRepo, eventsRepo).
		WithOutbox(outboxWriter)

	wsAuthorizer := func(authCtx context.Context, userID, topic string) (string, error) {
		prefix, id, ok := realtime.ParseTopic(topic)
		if !ok {
			return "", fmt.Errorf("invalid topic")
		}
		switch prefix {
		case "user":
			if id != userID {
				return "", fmt.Errorf("forbidden user topic")
			}
			return "", nil
		case "fest":
			if _, err := uuid.Parse(id); err != nil {
				return "", fmt.Errorf("invalid fest topic id")
			}
			isMember, err := festsRepo.IsMemberUser(authCtx, id, userID)
			if err != nil || !isMember {
				return "", fmt.Errorf("forbidden fest topic")
			}
			return id, nil
		case "event":
			if _, err := uuid.Parse(id); err != nil {
				return "", fmt.Errorf("invalid event topic id")
			}
			canView, err := eventsService.CanUserViewEvent(authCtx, id, userID)
			if err != nil || !canView {
				return "", fmt.Errorf("forbidden event topic")
			}
			var festID string
			if err := dbPool.QueryRow(authCtx, `SELECT fest_id::text FROM events WHERE id = $1::uuid`, id).Scan(&festID); err != nil {
				return "", fmt.Errorf("resolve event fest id")
			}
			return festID, nil
		case "chat":
			if _, err := uuid.Parse(id); err != nil {
				return "", fmt.Errorf("invalid chat topic id")
			}
			canRead, err := chatRepo.CanReadChannel(authCtx, id, userID)
			if err != nil || !canRead {
				return "", fmt.Errorf("forbidden chat topic")
			}
			var festID string
			if err := dbPool.QueryRow(authCtx, `SELECT fest_id::text FROM chat_channels WHERE id = $1::uuid`, id).Scan(&festID); err != nil {
				return "", fmt.Errorf("resolve chat channel fest id")
			}
			return festID, nil
		default:
			return "", fmt.Errorf("unsupported topic prefix")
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

	// Notifications module (persists in Postgres + pushes live over WebSockets; bulk fan-out via transactional outbox)
	notifRepo := notifications.NewRepository(dbPool)
	notifService := notifications.NewService(notifRepo, wsHub, appLogger).WithOutbox(outboxWriter).WithMemberChecker(festsRepo.IsMemberUser)
	notifHandler := notifications.NewHandler(notifService)

	// Profit & Loss sheet module (strictly scoped via fest.pnl.* permissions, owner-only by default)
	pnlRepo := pnl.NewRepository(dbPool)
	pnlService := pnl.NewService(pnlRepo, festsService).WithAuditor(auditRecorder).WithBudgetReversedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, notice pnl.RevertedBudgetNotice, reason, actorID string) {
			meta := notifications.BudgetItemReviewedMetadata{
				Kind:       notice.Kind,
				EntityID:   notice.EntityID,
				ParentID:   notice.ParentID,
				Title:      notice.Title,
				FestSlug:   fest.Slug,
				FestName:   fest.Name,
				Amount:     notice.Amount,
				Status:     "needs_revision",
				Comment:    reason,
				ReviewedBy: actorID,
			}
			title, body := notifications.FormatBudgetItemReviewed(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeBudgetItemReviewed, []string{notice.CreatedBy}, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue budget reversal notification",
					slog.String("budget_item_id", notice.EntityID),
					slog.Any("error", err),
				)
			}
		},
	)
	pnlHandler := pnl.NewHandler(pnlService)

	notifyApprovers := wireNotificationsAndFinance(festsService, eventsService, tasksService, pnlService, notifService, appLogger)

	// Mini-Discord Chat module (Postgres + transactional outbox for mention fan-out, Redis perm cache/PubSub)
	chatService := chat.NewService(chatRepo, festsService, mediaStore, limiter, wsHub, appLogger).
		WithAuditor(auditRecorder).
		WithChannelRevokeHook(func(revokeCtx context.Context, userID, channelID string) {
			wsHub.RevokeUserTopic(revokeCtx, userID, "chat:"+channelID)
		}).
		WithChannelRevokeAllHook(func(revokeCtx context.Context, channelID string) {
			wsHub.RevokeTopicAll(revokeCtx, "chat:"+channelID)
		})
	chatHandler := chat.NewHandler(chatService)

	// Wire active WebSocket revocation hooks (AUD-015) and chat permission cache invalidation across auth, fests, and events.
	authService.WithUserDisconnectHook(wsHub.DisconnectUser).
		WithUserDeviceDisconnectHook(wsHub.DisconnectUserDevice)
	festsService.WithMemberRemovedHook(func(revokeCtx context.Context, festID, userID string) {
		chatRepo.InvalidateAllUserPermCache(revokeCtx, userID)
		wsHub.RevokeUserFest(revokeCtx, userID, festID)
	})
	festsService.WithMemberAccessChangedHook(func(revokeCtx context.Context, festID, userID string) {
		chatRepo.InvalidateAllUserPermCache(revokeCtx, userID)
		wsHub.RevokeUserFest(revokeCtx, userID, festID)
	})
	eventsService.WithAccessChangedHook(func(revokeCtx context.Context, eventID, userID string) {
		chatRepo.InvalidateAllUserPermCache(revokeCtx, userID)
		var festID string
		if err := dbPool.QueryRow(revokeCtx, `SELECT fest_id::text FROM events WHERE id = $1::uuid`, eventID).Scan(&festID); err == nil && festID != "" {
			wsHub.RevokeUserFest(revokeCtx, userID, festID)
			return
		}
		wsHub.RevokeUserTopic(revokeCtx, userID, "event:"+eventID)
	})
	eventsService.WithChannelArchivedHook(func(revokeCtx context.Context, channelID string) {
		wsHub.RevokeTopicAll(revokeCtx, "chat:"+channelID)
	})

	// CanvasFlow first-class forms integration (OAuth PKCE, AES-256-GCM tokens, fill links, webhooks)
	cfRepo, cfHandler := wireCanvasFlow(cfg, dbPool, outboxWriter, redisClient, festsRepo, festsService, eventsRepo, notifService, appLogger)

	// Fest departments, department heads & task/member analytics
	deptRepo := departments.NewRepository(dbPool)
	deptService := departments.NewService(deptRepo, festsService).WithAuditor(auditRecorder).WithMemberVerifier(festsRepo.IsMemberIDInFest)
	deptHandler := departments.NewHandler(deptService)

	// Fest-wide Check-Ins (expiring HMAC tickets with dedicated secret, live membership check, chained gates, analytics & CSV export)
	if cfg.IsProduction() && cfg.CheckinTicketSecret == "" {
		appLogger.Warn("CHECKIN_TICKET_SECRET not set in production; falling back to domain-separated JWTAccessSecret — configure a dedicated secret")
	}
	checkinsRepo := checkins.NewRepository(dbPool)
	checkinsSigner := checkins.NewTicketSigner(cfg.GetCheckinTicketSecret())
	checkinsService := checkins.NewService(checkinsRepo, festsService, checkinsSigner).WithAuditor(auditRecorder).WithRateLimiter(limiter).WithMemberIDReader(
		festsRepo.GetMemberIDByUser,
	).WithEventOwnershipChecker(
		eventsRepo.EventBelongsToFest,
	).WithEventTeamReaders(
		eventsRepo.FindUserTeamRoster,
		func(listCtx context.Context, festID, eventID string) ([]checkins.EventTeamRoster, error) {
			rosters, err := eventsRepo.ListEventTeamRosters(listCtx, festID, eventID)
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
	judgingRepo, judgingHandler := wireJudging(dbPool, festsRepo, festsService, eventsRepo, cfRepo, notifService, wsHub, auditRecorder, appLogger)

	// Fest Hospitality (guest records, organiser/volunteer POCs, arrival timelines & guest-linked budget items)
	hospRepo := hospitality.NewRepository(dbPool)

	// Wire cross-module unified fest timeline providers (events never imports judging, hospitality, or checkins).
	eventsService.WithFestJudgingRoundsProvider(func(
		rCtx context.Context,
		festID string,
		canReadAll bool,
		organiserEventIDs []string,
		judgeUserID string,
		from, to *time.Time,
	) ([]events.FestTimelineJudgingRound, error) {
		rows, err := judgingRepo.ListRoundsForFestTimeline(rCtx, festID, canReadAll, organiserEventIDs, judgeUserID, from, to)
		if err != nil {
			return nil, err
		}
		out := make([]events.FestTimelineJudgingRound, 0, len(rows))
		for _, row := range rows {
			out = append(out, events.FestTimelineJudgingRound{
				ID:          row.ID,
				EventID:     row.EventID,
				EventSlug:   row.EventSlug,
				EventName:   row.EventName,
				Title:       row.Title,
				Description: row.Description,
				Venue:       row.Venue,
				Venues:      row.Venues,
				StartTime:   row.StartTime,
				EndTime:     row.EndTime,
				Status:      row.Status,
			})
		}
		return out, nil
	}).WithFestHospitalityProvider(func(
		rCtx context.Context,
		festID string,
		onlyForUserID string,
		from, to *time.Time,
	) ([]events.FestTimelineHospitalityItem, error) {
		rows, err := hospRepo.ListItemsForFestTimeline(rCtx, festID, onlyForUserID, from, to)
		if err != nil {
			return nil, err
		}
		out := make([]events.FestTimelineHospitalityItem, 0, len(rows))
		for _, row := range rows {
			lt := "hospitality_guest"
			lid := row.GuestID
			out = append(out, events.FestTimelineHospitalityItem{
				ID:          row.ID,
				Title:       row.Title,
				Description: row.Description,
				Venue:       row.Venue,
				StartTime:   row.StartTime,
				EndTime:     row.EndTime,
				Status:      row.Status,
				LinkedType:  &lt,
				LinkedID:    &lid,
			})
		}
		return out, nil
	}).WithFestCheckinGatesProvider(func(
		rCtx context.Context,
		festID string,
		canReadAll bool,
		organiserEventIDs []string,
		from, to *time.Time,
	) ([]events.FestTimelineCheckinGate, error) {
		rows, err := checkinsRepo.ListGatesForFestTimeline(rCtx, festID, canReadAll, organiserEventIDs, from, to)
		if err != nil {
			return nil, err
		}
		out := make([]events.FestTimelineCheckinGate, 0, len(rows))
		for _, row := range rows {
			out = append(out, events.FestTimelineCheckinGate{
				ID:             row.ID,
				Title:          row.Title,
				Description:    row.Description,
				EventID:        row.EventID,
				TimelineItemID: row.TimelineItemID,
				TaskID:         row.TaskID,
				StartTime:      row.StartTime,
				EndTime:        row.EndTime,
				Status:         row.Status,
			})
		}
		return out, nil
	})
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
		func(mergeCtx context.Context, tx pgx.Tx, festID, entryType, title string, amount float64, reason string, proofURL *string, actorID string) (string, error) {
			return pnlService.CreateFromHospitalityBudgetTx(mergeCtx, tx, festID, entryType, title, amount, reason, proofURL, actorID)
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
	).WithBudgetReviewedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, item *hospitality.BudgetItem, guestID, decision, comment, reviewerID string) {
			if item == nil || item.CreatedBy == nil || *item.CreatedBy == "" {
				return
			}
			meta := notifications.BudgetItemReviewedMetadata{
				Kind:       "hospitality_budget_item",
				EntityID:   item.ID,
				ParentID:   guestID,
				Title:      item.Title,
				FestSlug:   fest.Slug,
				FestName:   fest.Name,
				Amount:     item.Amount,
				Status:     decision,
				Comment:    comment,
				ReviewedBy: reviewerID,
			}
			title, body := notifications.FormatBudgetItemReviewed(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeBudgetItemReviewed, []string{*item.CreatedBy}, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue hospitality budget review notification",
					slog.String("budget_item_id", item.ID),
					slog.Any("error", err),
				)
			}
		},
	)
	hospHandler := hospitality.NewHandler(hospService)

	router.Route("/api/v3", func(r chi.Router) {
		r.Get("/health", healthHandlerWithState(cfg, dbPool, redisClient, dbState, appLogger))
		r.Group(func(r chi.Router) {
			r.Use(RequireDBMiddleware(dbState))
			// Resolve auth claims (when present) before ArchivedFreezeMiddleware so unauthenticated
			// requests never trigger a fest-status DB query or leak 423 vs 401.
			r.Use(optionalAuthMiddleware)
			r.Use(fests.ArchivedFreezeMiddleware(dbPool, fests.ArchivedFreezeConfig{
				FestPathPrefix: "/api/v3/fests/",
				// Only owner restore and post-event respondent submission routes remain writable while archived.
				AllowedRoutes: []fests.ArchivedAllowedRoute{
					{Method: http.MethodPost, Pattern: "/restore"},
					{Method: http.MethodPost, Pattern: "/forms"},
					{Method: http.MethodPost, Pattern: "/forms/*/fill-link"},
					{Method: http.MethodPost, Pattern: "/forms/*/responses/confirm"},
				},
			}))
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
			registerHubRoutes(r, hubDeps{
				festsService:    festsService,
				festsRepo:       festsRepo,
				eventsRepo:      eventsRepo,
				tasksRepo:       tasksRepo,
				judgingRepo:     judgingRepo,
				checkinsRepo:    checkinsRepo,
				checkinsService: checkinsService,
				hospRepo:        hospRepo,
				notifRepo:       notifRepo,
				chatService:     chatService,
				auditRepo:       auditMod.NewRepository(dbPool),
				logger:          appLogger,
			}, authMiddleware)
		})
	})

	return &Application{
		Config:        cfg,
		DB:            dbPool,
		DBState:       dbState,
		Redis:         redisClient,
		Limiter:       limiter,
		Realtime:      wsHub,
		Logger:        appLogger,
		Router:        router,
		CookieManager: cookieManager,
		degradedStart: degradedStart,
	}, nil
}

// isAllowedMultipartUploadPath strictly allowlists routes that genuinely accept multipart uploads
// so spoofing Content-Type: multipart/form-data cannot bypass the global 2 MiB JSON body limit.
func isAllowedMultipartUploadPath(p string) bool {
	trimmed := strings.TrimSuffix(p, "/")
	for _, suffix := range []string{"/logo", "/banner", "/files", "/messages", "/import", "/import-csv", "/import-single", "/import-multi"} {
		if strings.HasSuffix(trimmed, suffix) {
			return true
		}
	}
	return false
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
