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
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/outbox"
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

	reg := worker.NewRegistry()
	reg.Register(outbox.NewRelay(
		dbPool,
		map[string]amqpqueue.Broker{
			audit.QueueName: auditBroker,
			media.QueueName: mediaBroker,
		},
		outbox.RelayConfig{
			PollInterval: cfg.OutboxPollInterval,
			BatchSize:    cfg.OutboxBatchSize,
			Retention:    cfg.OutboxRetention,
			Logger:       appLogger.With(slog.String("component", "outbox_relay")),
		},
	))
	reg.Register(audit.NewWorker(auditBroker, audit.NewRepository(dbPool), concurrency, appLogger))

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

	notifService := notifications.NewService(notifications.NewRepository(dbPool), nil, appLogger)
	reg.Register(chat.NewWorker(
		chatNotifBroker,
		chat.NewRepository(dbPool, nil),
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
