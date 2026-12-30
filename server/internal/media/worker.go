package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
)

const (
	QueueName  = "cadence_media_jobs"
	DLQName    = "cadence_media_jobs.dlq"
	WorkerName = "media"

	immutableCacheControl = "public, max-age=31536000, immutable"
)

// FestLogoJob is the outbox/RabbitMQ payload for asynchronous fest logo WebP conversion.
type FestLogoJob struct {
	JobID           string `json:"job_id"`
	FestID          string `json:"fest_id"`
	RawKey          string `json:"raw_key"`
	PreviousLogoKey string `json:"previous_logo_key,omitempty"`
}

// FestLogoUpdater persists the final logo URL/key or failure status on the fest row.
type FestLogoUpdater interface {
	MarkLogoReady(ctx context.Context, festID, logoURL, logoKey string) error
	MarkLogoFailed(ctx context.Context, festID string) error
}

// NewWorker returns a QueueWorker that downloads staged raw logos from R2, converts them
// to WebP in pure Go, uploads the final asset to R2, updates the fest row, and deletes raw staging files.
func NewWorker(
	broker amqpqueue.Broker,
	store storage.ObjectStore,
	updater FestLogoUpdater,
	concurrency int,
	logger *slog.Logger,
) worker.Worker {
	if logger == nil {
		logger = slog.Default()
	}
	log := logger.With(slog.String("component", "media_worker"))

	handler := func(ctx context.Context, msg amqpqueue.Delivery) error {
		var job FestLogoJob
		if err := json.Unmarshal(msg.Body, &job); err != nil {
			return amqpqueue.Permanent(fmt.Errorf("decode fest logo job: %w", err))
		}
		if job.JobID == "" || job.FestID == "" || job.RawKey == "" {
			return amqpqueue.Permanent(errors.New("media: incomplete fest logo job payload"))
		}

		reader, err := store.Get(ctx, job.RawKey)
		if err != nil {
			return fmt.Errorf("download raw logo %q: %w", job.RawKey, err)
		}
		webpBytes, convErr := ConvertToWebP(reader, MaxLogoDim)
		_ = reader.Close()
		if convErr != nil {
			if errors.Is(convErr, ErrUnsupportedImage) {
				_ = updater.MarkLogoFailed(ctx, job.FestID)
				_ = store.Delete(ctx, job.RawKey)
				return amqpqueue.Permanent(convErr)
			}
			return convErr
		}

		finalKey := fmt.Sprintf("fests/%s/logo-%s.webp", job.FestID, job.JobID)
		if err := store.Put(ctx, finalKey, bytes.NewReader(webpBytes), int64(len(webpBytes)), "image/webp", immutableCacheControl); err != nil {
			return fmt.Errorf("upload webp logo %q: %w", finalKey, err)
		}

		publicURL := store.PublicURL(finalKey)
		if err := updater.MarkLogoReady(ctx, job.FestID, publicURL, finalKey); err != nil {
			return fmt.Errorf("mark fest logo ready: %w", err)
		}

		// Best-effort cleanup of raw staged file and superseded logo.
		if err := store.Delete(ctx, job.RawKey); err != nil {
			log.Warn("failed to delete staged raw logo", slog.String("key", job.RawKey), slog.Any("error", err))
		}
		if job.PreviousLogoKey != "" && job.PreviousLogoKey != finalKey {
			if err := store.Delete(ctx, job.PreviousLogoKey); err != nil {
				log.Warn("failed to delete previous logo", slog.String("key", job.PreviousLogoKey), slog.Any("error", err))
			}
		}

		log.Info("processed fest logo",
			slog.String("fest_id", job.FestID),
			slog.String("key", finalKey),
			slog.Int("bytes", len(webpBytes)),
		)
		return nil
	}

	return worker.NewQueueWorker(WorkerName, broker, handler, concurrency, logger)
}
