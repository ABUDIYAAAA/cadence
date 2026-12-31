package main

import (
	"context"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/canvasflow"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	"devclubxnst.com/cadence/pkg/logger"
)

func main() {
	workerFlag := flag.String("worker", "", "Comma-separated worker names to run (e.g. outbox,audit,media) or 'all'")
	concurrencyFlag := flag.Int("concurrency", 0, "Number of concurrent consumers per queue worker")
	flag.Parse()

	cfg, err := config.NewConfig()
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	appLogger := logger.NewLogger(cfg.IsProduction())

	workerSpec := *workerFlag
	if workerSpec == "" {
		workerSpec = cfg.WorkerTypes
	}
	concurrency := *concurrencyFlag
	if concurrency <= 0 {
		concurrency = cfg.WorkerConcurrency
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dbPool, err := database.NewPoolWithOptions(ctx, cfg.DatabaseURL, database.PoolOptions{
		MaxConns: cfg.PGMaxConns,
		MinConns: cfg.PGMinConns,
	})
	if err != nil {
		log.Fatalf("Failed to connect to postgres: %v", err)
	}
	defer dbPool.Close()

	auditBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            cfg.RabbitMQURL,
		QueueName:      audit.QueueName,
		DLQName:        audit.DLQName,
		ConsumerPrefix: "audit-worker",
		Prefetch:       10,
		MaxRetries:     amqpqueue.DefaultMaxRetries,
		PublishTimeout: 5 * time.Second,
		Logger:         appLogger.With(slog.String("component", "audit_amqp")),
	})
	if err != nil {
		log.Fatalf("Failed to connect audit AMQP broker: %v", err)
	}
	defer func() { _ = auditBroker.Close() }()

	mediaBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            cfg.RabbitMQURL,
		QueueName:      media.QueueName,
		DLQName:        media.DLQName,
		ConsumerPrefix: "media-worker",
		Prefetch:       2,
		MaxRetries:     amqpqueue.DefaultMaxRetries,
		PublishTimeout: 5 * time.Second,
		Logger:         appLogger.With(slog.String("component", "media_amqp")),
	})
	if err != nil {
		log.Fatalf("Failed to connect media AMQP broker: %v", err)
	}
	defer func() { _ = mediaBroker.Close() }()

	chatNotifBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            cfg.RabbitMQURL,
		QueueName:      chat.NotificationQueueName,
		DLQName:        chat.NotificationDLQName,
		ConsumerPrefix: "chat-notif-worker",
		Prefetch:       10,
		MaxRetries:     amqpqueue.DefaultMaxRetries,
		PublishTimeout: 5 * time.Second,
		Logger:         appLogger.With(slog.String("component", "chat_notif_amqp")),
	})
	if err != nil {
		log.Fatalf("Failed to connect chat notification AMQP broker: %v", err)
	}
	defer func() { _ = chatNotifBroker.Close() }()

	relayBrokers := map[string]amqpqueue.Broker{
		audit.QueueName:            auditBroker,
		media.QueueName:            mediaBroker,
		chat.NotificationQueueName: chatNotifBroker,
	}

	var cfSyncBroker amqpqueue.Broker
	if cfg.CanvasFlowEnabled() {
		cfSyncBroker, err = amqpqueue.NewAMQPBroker(amqpqueue.Config{
			URL:            cfg.RabbitMQURL,
			QueueName:      canvasflow.SyncQueueName,
			DLQName:        canvasflow.SyncDLQName,
			ConsumerPrefix: "canvasflow-sync-worker",
			Prefetch:       5,
			MaxRetries:     amqpqueue.DefaultMaxRetries,
			PublishTimeout: 5 * time.Second,
			Logger:         appLogger.With(slog.String("component", "canvasflow_sync_amqp")),
		})
		if err != nil {
			log.Fatalf("Failed to connect canvasflow sync AMQP broker: %v", err)
		}
		defer func() { _ = cfSyncBroker.Close() }()
		relayBrokers[canvasflow.SyncQueueName] = cfSyncBroker
	}

	reg := worker.NewRegistry()
	reg.Register(outbox.NewRelay(
		dbPool,
		relayBrokers,
		outbox.RelayConfig{
			PollInterval: cfg.OutboxPollInterval,
			BatchSize:    cfg.OutboxBatchSize,
			Retention:    cfg.OutboxRetention,
			Logger:       appLogger.With(slog.String("component", "outbox_relay")),
		},
	))
	reg.Register(audit.NewWorker(auditBroker, audit.NewRepository(dbPool), concurrency, appLogger))
	reg.Register(fests.NewAutoArchiveWorker(fests.NewRepository(dbPool, nil, nil), time.Hour, appLogger))

	if cfg.CanvasFlowEnabled() && cfSyncBroker != nil {
		cfCipher, cErr := canvasflow.NewTokenCipher(cfg.CanvasFlowTokenEncryptionKey())
		if cErr != nil {
			log.Fatalf("Failed to init canvasflow token cipher: %v", cErr)
		}
		cfClient := canvasflow.NewClient(cfg.GetCanvasFlowAPIOrigin(), cfg.CanvasFlowClientID, cfg.CanvasFlowClientSecret)
		cfTokens := canvasflow.NewTokenManager(dbPool, cfClient, cfCipher)
		cfFestsRepo := fests.NewRepository(dbPool, nil, nil)
		cfFestsSvc := fests.NewService(cfFestsRepo, nil)
		cfSvc := canvasflow.NewService(
			canvasflow.NewRepository(dbPool, nil),
			cfClient,
			cfTokens,
			cfCipher,
			cfFestsSvc,
			nil,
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
				m, err := cfFestsSvc.AddMember(hookCtx, festSlug, actorUserID, fests.AddMemberRequest{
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
		})
		reg.Register(canvasflow.NewSyncWorker(cfSyncBroker, cfSvc, concurrency, appLogger))
		maintenanceInterval := 24 * time.Hour
		if len(cfg.CanvasFlowWebhookSecretList()) == 0 {
			// No webhooks configured: poll active forms every 5 minutes as a safety net.
			maintenanceInterval = 5 * time.Minute
			appLogger.Info("canvasflow webhooks not configured; enabling 5-minute response reconciliation polling")
		}
		reg.Register(canvasflow.NewMaintenanceWorker(cfSvc, maintenanceInterval, appLogger))
	}

	chatFestsRepo := fests.NewRepository(dbPool, nil, nil)
	chatEventsRepo := events.NewRepository(dbPool, nil, nil)
	chatRepo := chat.NewRepository(dbPool, nil).WithAudience(chatFestsRepo, chatEventsRepo)

	// Publish-only Redis Pub/Sub broker so worker-delivered notifications push live over API WebSockets.
	var notifPublisher notifications.Publisher
	if cfg.RedisURL != "" {
		redisClient, rErr := database.NewRedisClientWithOptions(ctx, cfg.RedisURL, database.RedisPoolOptions{
			PoolSize:        5,
			MinIdleConns:    1,
			SkipInitialPing: true,
		})
		if rErr != nil {
			appLogger.Warn("worker redis publisher disabled; notifications will persist without live WS push", slog.Any("error", rErr))
		} else {
			defer func() { _ = redisClient.Close() }()
			notifPublisher = realtime.NewEnvelopePublisher(realtime.NewRedisBroker(redisClient, appLogger))
			appLogger.Info("worker realtime Redis publisher enabled")
		}
	}

	notifService := notifications.NewService(notifications.NewRepository(dbPool), notifPublisher, appLogger)
	reg.Register(chat.NewWorker(
		chatNotifBroker,
		chatRepo,
		func(notifyCtx context.Context, job chat.NotificationJob, userID, mentionKind string) error {
			_, sendErr := notifService.SendChatMention(notifyCtx, userID, job.FestID, notifications.ChatMentionMetadata{
				ChannelID:   job.ChannelID,
				ChannelName: job.ChannelName,
				MessageID:   job.MessageID,
				FestSlug:    job.FestSlug,
				FestName:    job.FestName,
				AuthorID:    job.AuthorID,
				AuthorName:  job.AuthorName,
				MentionKind: mentionKind,
				Snippet:     job.Snippet,
			})
			return sendErr
		},
		concurrency,
		appLogger,
	))

	if cfg.MediaStorageEnabled() {
		mediaStore, err := storage.NewR2Store(storage.R2Config{
			Endpoint:        cfg.MediaEndpoint(),
			AccessKeyID:     cfg.MediaAccessKeyID(),
			SecretAccessKey: cfg.MediaSecretAccessKey(),
			Bucket:          cfg.R2MediaBucket,
			PublicBaseURL:   cfg.GetR2MediaPublicURL(),
			UseSSL:          cfg.R2MediaUseSSL,
		})
		if err != nil {
			log.Fatalf("Failed to init media R2 store: %v", err)
		}
		festsRepo := fests.NewRepository(dbPool, nil, nil)
		eventsRepo := events.NewRepository(dbPool, nil, nil)
		reg.Register(media.NewMultiWorker(mediaBroker, mediaStore, map[string]media.ImageUpdater{
			media.KindFestLogo:    media.AdaptFestLogoUpdater(festsRepo),
			media.KindSponsorLogo: festsRepo.SponsorLogoUpdater(),
			media.KindEventBanner: eventsRepo.BannerUpdater(),
		}, concurrency, appLogger))
	} else {
		appLogger.Info("media worker not registered: R2_MEDIA_BUCKET not configured")
	}

	selected, err := reg.Resolve(workerSpec)
	if err != nil {
		log.Fatalf("Invalid worker selection: %v", err)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-sigCh
		appLogger.Info("shutdown signal received", slog.String("signal", sig.String()))
		cancel()
	}()

	names := make([]string, 0, len(selected))
	for _, w := range selected {
		names = append(names, w.Name())
	}
	appLogger.Info("worker process started", slog.Any("workers", names), slog.Int("concurrency", concurrency))

	if err := worker.Run(ctx, selected); err != nil {
		log.Fatalf("Worker terminated with error: %v", err)
	}
	appLogger.Info("worker process exited cleanly")
}
