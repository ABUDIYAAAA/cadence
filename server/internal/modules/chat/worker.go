package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
)

// WorkerName is the registry name for the chat notification fan-out consumer in cmd/worker.
const WorkerName = "chat_notifications"

// MentionNotifier persists and delivers a single resolved chat mention notification.
type MentionNotifier func(ctx context.Context, job NotificationJob, userID, mentionKind string) error

// NewWorker returns a QueueWorker that consumes chat mention NotificationJobs from RabbitMQ,
// resolves @user/@role/@everyone recipients from Postgres, and invokes notifier for each recipient.
// Malformed JSON payloads are marked Permanent so they route straight to the DLQ.
func NewWorker(
	broker amqpqueue.Broker,
	repo *Repository,
	notifier MentionNotifier,
	concurrency int,
	logger *slog.Logger,
) worker.Worker {
	if logger == nil {
		logger = slog.Default()
	}
	wLog := logger.With(slog.String("component", "chat_notifications_worker"))

	handler := func(ctx context.Context, msg amqpqueue.Delivery) error {
		var job NotificationJob
		if err := json.Unmarshal(msg.Body, &job); err != nil {
			return amqpqueue.Permanent(fmt.Errorf("decode chat notification job: %w", err))
		}
		if job.ChannelID == "" || job.MessageID == "" || job.FestID == "" {
			return amqpqueue.Permanent(fmt.Errorf("chat notification job missing required identifiers"))
		}
		recipients, err := repo.ResolveMentionRecipients(ctx, job)
		if err != nil {
			return fmt.Errorf("resolve chat mention recipients: %w", err)
		}
		if notifier == nil {
			return nil
		}
		var (
			attempted int
			failed    int
			firstErr  error
		)
		for _, rec := range recipients {
			if rec.UserID == "" || rec.UserID == job.AuthorID {
				continue
			}
			attempted++
			if err := notifier(ctx, job, rec.UserID, rec.Kind); err != nil {
				failed++
				if firstErr == nil {
					firstErr = err
				}
				wLog.Warn("failed to deliver chat mention notification",
					slog.String("channel_id", job.ChannelID),
					slog.String("message_id", job.MessageID),
					slog.String("user_id", rec.UserID),
					slog.Any("error", err),
				)
			}
		}
		if failed > 0 {
			return fmt.Errorf("%d/%d chat mention deliveries failed for message=%s: %w", failed, attempted, job.MessageID, firstErr)
		}
		return nil
	}

	return worker.NewQueueWorker(WorkerName, broker, handler, concurrency, logger)
}
