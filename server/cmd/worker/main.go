package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"devclubxnst.com/cadence/internal/backup"
	"devclubxnst.com/cadence/internal/bootstrap"
	"github.com/redis/go-redis/v9"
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

	sharedAMQP, err := amqpqueue.DialAMQPConnection(cfg.RabbitMQURL)
	if err != nil {
		log.Fatalf("Failed to connect shared AMQP connection: %v", err)
	}
	defer func() { _ = sharedAMQP.Close() }()

	auditBroker, err := amqpqueue.NewAMQPBrokerWithConnection(sharedAMQP, amqpqueue.Config{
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

	var mediaUpdaters map[string]media.ImageUpdater
	mediaBroker, err := amqpqueue.NewAMQPBrokerWithConnection(sharedAMQP, amqpqueue.Config{
		URL:            cfg.RabbitMQURL,
		QueueName:      media.QueueName,
		DLQName:        media.DLQName,
		ConsumerPrefix: "media-worker",
		Prefetch:       2,
		MaxRetries:     amqpqueue.DefaultMaxRetries,
		PublishTimeout: 5 * time.Second,
		Logger:         appLogger.With(slog.String("component", "media_amqp")),
		OnTerminalFailure: func(cbCtx context.Context, msg amqpqueue.Delivery, _ error, _ bool) {
			var job media.FestLogoJob
			if err := json.Unmarshal(msg.Body, &job); err != nil {
				return
			}
			kind := job.Kind
			if kind == "" {
				kind = media.KindFestLogo
			}
			updater, ok := mediaUpdaters[kind]
			if !ok || updater == nil {
				return
			}
			entityID := job.EntityID
			if entityID == "" {
				entityID = job.FestID
			}
			if entityID == "" || job.JobID == "" {
				return
			}
			if err := updater.MarkImageFailed(cbCtx, entityID, job.JobID); err != nil {
				appLogger.Warn("failed to mark media job as failed on terminal delivery",
					slog.String("kind", kind),
					slog.String("entity_id", entityID),
					slog.String("job_id", job.JobID),
					slog.Any("error", err),
				)
			}
		},
	})
	if err != nil {
		log.Fatalf("Failed to connect media AMQP broker: %v", err)
	}
	defer func() { _ = mediaBroker.Close() }()

	chatNotifBroker, err := amqpqueue.NewAMQPBrokerWithConnection(sharedAMQP, amqpqueue.Config{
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

	notifFanoutBroker, err := amqpqueue.NewAMQPBrokerWithConnection(sharedAMQP, amqpqueue.Config{
		URL:            cfg.RabbitMQURL,
		QueueName:      notifications.FanoutQueueName,
		DLQName:        notifications.FanoutDLQName,
		ConsumerPrefix: "notif-fanout-worker",
		Prefetch:       10,
		MaxRetries:     amqpqueue.DefaultMaxRetries,
		PublishTimeout: 5 * time.Second,
		Logger:         appLogger.With(slog.String("component", "notif_fanout_amqp")),
	})
	if err != nil {
		log.Fatalf("Failed to connect notification fan-out AMQP broker: %v", err)
	}
	defer func() { _ = notifFanoutBroker.Close() }()

	relayBrokers := map[string]amqpqueue.Broker{
		audit.QueueName:               auditBroker,
		media.QueueName:               mediaBroker,
		chat.NotificationQueueName:    chatNotifBroker,
		notifications.FanoutQueueName: notifFanoutBroker,
	}

	var cfSyncBroker amqpqueue.Broker
	if cfg.CanvasFlowEnabled() {
		cfSyncBroker, err = amqpqueue.NewAMQPBrokerWithConnection(sharedAMQP, amqpqueue.Config{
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
	outboxWriter := outbox.NewWriter(dbPool)
	auditRecorder := audit.NewOutboxRecorder(outboxWriter)
	festsRepo := fests.NewRepository(dbPool, outboxWriter, auditRecorder)
	festsService := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(dbPool, outboxWriter, auditRecorder)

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
	reg.Register(worker.NewRetentionGCWorker(dbPool, 6*time.Hour, appLogger))

	// Publish-only Redis Pub/Sub broker so worker-delivered notifications and auto-archive
	// revocations push live over API WebSockets.
	var (
		notifPublisher notifications.Publisher
		wsBroker       realtime.Broker
		redisClient    *redis.Client
	)
	if cfg.RedisURL != "" {
		rc, rErr := database.NewRedisClientWithOptions(ctx, cfg.RedisURL, database.RedisPoolOptions{
			PoolSize:        5,
			MinIdleConns:    1,
			SkipInitialPing: true,
		})
		if rErr != nil {
			appLogger.Warn("worker redis publisher disabled; notifications will persist without live WS push", slog.Any("error", rErr))
		} else {
			redisClient = rc
			defer func() { _ = redisClient.Close() }()
			wsBroker = realtime.NewRedisBroker(redisClient, appLogger)
			notifPublisher = realtime.NewEnvelopePublisher(wsBroker)
			appLogger.Info("worker realtime Redis publisher enabled")
		}
	}

	chatRepo := chat.NewRepository(dbPool, redisClient).WithAudience(festsRepo, eventsRepo)

	autoArchiveWorker := fests.NewAutoArchiveWorker(festsRepo, time.Hour, appLogger)
	if aa, ok := autoArchiveWorker.(*fests.AutoArchiveWorker); ok {
		aa.WithOnArchived(func(hookCtx context.Context, archived []fests.ArchivedFestInfo) {
			for _, f := range archived {
				if notifPublisher != nil {
					payload, _ := json.Marshal(map[string]any{"fest_id": f.ID, "slug": f.Slug, "status": fests.StatusArchived, "auto": true})
					env := realtime.Envelope{
						Type:    "fest.archived",
						Topic:   "fest:" + f.ID,
						Payload: payload,
						TS:      time.Now().UnixMilli(),
					}
					if err := notifPublisher.Publish(hookCtx, env.Topic, env); err != nil {
						appLogger.Warn("auto-archive fest.archived broadcast failed", slog.String("fest_id", f.ID), slog.Any("error", err))
					}
				}
				for _, uid := range f.MemberUserIDs {
					if redisClient != nil {
						chatRepo.InvalidateAllUserPermCache(hookCtx, uid)
					}
					if wsBroker != nil {
						if err := realtime.PublishRevokeUserFest(hookCtx, wsBroker, uid, f.ID); err != nil {
							appLogger.Warn("auto-archive WS revocation publish failed", slog.String("fest_id", f.ID), slog.String("user_id", uid), slog.Any("error", err))
						}
					}
				}
			}
		})
	}
	reg.Register(autoArchiveWorker)

	notifService := notifications.NewService(notifications.NewRepository(dbPool), notifPublisher, appLogger).
		WithOutbox(outboxWriter).
		WithMemberChecker(festsRepo.IsMemberUser)

	if cfg.CanvasFlowEnabled() && cfSyncBroker != nil {
		_, cfSvc := bootstrap.NewCanvasFlowService(
			cfg,
			dbPool,
			outboxWriter,
			nil, // Redis is only needed for HTTP OAuth state/fill links; keep worker resilient without it.
			festsRepo,
			festsService,
			eventsRepo,
			notifService,
			appLogger,
		)
		if cfSvc.IsConfigured() {
			reg.Register(canvasflow.NewSyncWorker(cfSyncBroker, cfSvc, concurrency, appLogger))
			maintenanceInterval := 24 * time.Hour
			if len(cfg.CanvasFlowWebhookSecretList()) == 0 {
				// No webhooks configured: poll active forms every 5 minutes as a safety net.
				maintenanceInterval = 5 * time.Minute
				appLogger.Info("canvasflow webhooks not configured; enabling 5-minute response reconciliation polling")
			}
			reg.Register(canvasflow.NewMaintenanceWorker(cfSvc, maintenanceInterval, appLogger))
		}
	}

	reg.Register(notifService.NewDeadlineReminderWorker(15 * time.Minute))
	schedWorker := worker.NewScheduledAnnouncementsWorker(dbPool, time.Minute, appLogger).
		WithOnFestPublished(func(cbCtx context.Context, a worker.PublishedAnnouncement) {
			var uids []string
			var err error
			if len(a.TargetRoleIDs) > 0 {
				uids, err = festsRepo.ListRoleMemberUserIDs(cbCtx, a.FestID, a.TargetRoleIDs)
			} else {
				uids, err = festsRepo.ListMemberUserIDs(cbCtx, a.FestID)
			}
			if err != nil {
				appLogger.Warn("failed to resolve scheduled fest announcement recipients", slog.String("announcement_id", a.ID), slog.Any("error", err))
				return
			}
			meta := notifications.FestAnnouncementMetadata{
				AnnouncementID: a.ID,
				FestSlug:       a.FestSlug,
				FestName:       a.FestName,
				Category:       a.Category,
				Title:          a.Title,
			}
			title, body := notifications.FormatFestAnnouncement(meta)
			if err := notifService.EnqueueFanout(cbCtx, a.FestID, notifications.TypeFestAnnouncement, uids, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue scheduled fest announcement notification", slog.String("announcement_id", a.ID), slog.Any("error", err))
			}
		}).
		WithOnEventPublished(func(cbCtx context.Context, a worker.PublishedAnnouncement) {
			uids, err := eventsRepo.ListConfirmedParticipantUserIDs(cbCtx, a.EventID)
			if err != nil {
				appLogger.Warn("failed to resolve scheduled event announcement recipients", slog.String("announcement_id", a.ID), slog.Any("error", err))
				return
			}
			meta := notifications.EventAnnouncementMetadata{
				AnnouncementID: a.ID,
				EventID:        a.EventID,
				EventSlug:      a.EventSlug,
				EventName:      a.EventName,
				FestSlug:       a.FestSlug,
				FestName:       a.FestName,
				Category:       a.Category,
				Title:          a.Title,
			}
			title, body := notifications.FormatEventAnnouncement(meta)
			if err := notifService.EnqueueFanout(cbCtx, a.FestID, notifications.TypeEventAnnouncement, uids, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue scheduled event announcement notification", slog.String("announcement_id", a.ID), slog.Any("error", err))
			}
		})
	reg.Register(schedWorker)
	if backupService, bErr := backup.New(cfg, appLogger, auditRecorder); bErr != nil {
		appLogger.Warn("database backup disabled", slog.Any("error", bErr))
	} else if backupService != nil {
		reg.Register(backupService.WithRedisLock(redisClient).AsWorker())
	}
	reg.Register(notifications.NewWorker(notifFanoutBroker, notifService, concurrency, appLogger))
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
		mediaUpdaters = map[string]media.ImageUpdater{
			media.KindFestLogo:    media.AdaptFestLogoUpdater(festsRepo),
			media.KindSponsorLogo: festsRepo.SponsorLogoUpdater(),
			media.KindEventBanner: eventsRepo.BannerUpdater(),
		}
		reg.Register(media.NewMultiWorker(mediaBroker, mediaStore, mediaUpdaters, concurrency, appLogger))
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
