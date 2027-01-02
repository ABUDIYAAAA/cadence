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

	KindFestLogo      = "fest_logo"
	KindSponsorLogo   = "sponsor_logo"
	KindEventBanner   = "event_banner"
	KindDeleteObjects = "delete_objects"

	immutableCacheControl = "public, max-age=31536000, immutable"
)

// FestLogoJob is the outbox/RabbitMQ payload for asynchronous WebP image conversion
// (fest logos, sponsor logos, event banners) and R2 object cleanup on entity delete.
type FestLogoJob struct {
	JobID           string   `json:"job_id"`
	Kind            string   `json:"kind,omitempty"`
	FestID          string   `json:"fest_id,omitempty"`
	EntityID        string   `json:"entity_id,omitempty"`
	RawKey          string   `json:"raw_key,omitempty"`
	PreviousLogoKey string   `json:"previous_logo_key,omitempty"`
	DeleteKeys      []string `json:"delete_keys,omitempty"`
}

// ImageUpdater persists the final public URL/key or failure status for a processed image entity.
// MarkImageReady returns applied=false if a newer upload superseded jobID.
type ImageUpdater interface {
	MarkImageReady(ctx context.Context, entityID, jobID, publicURL, key string) (applied bool, err error)
	MarkImageFailed(ctx context.Context, entityID, jobID string) error
}

// FestLogoUpdater persists the final logo URL/key or failure status on the fest row.
type FestLogoUpdater interface {
	MarkLogoReady(ctx context.Context, festID, jobID, logoURL, logoKey string) (bool, error)
	MarkLogoFailed(ctx context.Context, festID, jobID string) error
}

type festLogoAdapter struct {
	u FestLogoUpdater
}

func (a festLogoAdapter) MarkImageReady(ctx context.Context, entityID, jobID, publicURL, key string) (bool, error) {
	return a.u.MarkLogoReady(ctx, entityID, jobID, publicURL, key)
}

func (a festLogoAdapter) MarkImageFailed(ctx context.Context, entityID, jobID string) error {
	return a.u.MarkLogoFailed(ctx, entityID, jobID)
}

// AdaptFestLogoUpdater wraps a FestLogoUpdater as a generic ImageUpdater.
func AdaptFestLogoUpdater(u FestLogoUpdater) ImageUpdater {
	return festLogoAdapter{u: u}
}

// NewWorker returns a QueueWorker handling fest logo jobs (convenience wrapper over NewMultiWorker).
func NewWorker(
	broker amqpqueue.Broker,
	store storage.ObjectStore,
	updater FestLogoUpdater,
	concurrency int,
	logger *slog.Logger,
) worker.Worker {
	return NewMultiWorker(broker, store, map[string]ImageUpdater{
		KindFestLogo: AdaptFestLogoUpdater(updater),
	}, concurrency, logger)
}

// NewMultiWorker returns a QueueWorker that handles fest logos, sponsor logos, event banners,
// and R2 object cleanup jobs on the shared media queue.
func NewMultiWorker(
	broker amqpqueue.Broker,
	store storage.ObjectStore,
	updaters map[string]ImageUpdater,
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
			return amqpqueue.Permanent(fmt.Errorf("decode media job: %w", err))
		}
		kind := job.Kind
		if kind == "" {
			kind = KindFestLogo
		}

		// Handle asynchronous R2 object cleanup on entity delete.
		if kind == KindDeleteObjects {
			var (
				failed   int
				firstErr error
			)
			for _, key := range job.DeleteKeys {
				if key == "" {
					continue
				}
				if err := store.Delete(ctx, key); err != nil {
					failed++
					if firstErr == nil {
						firstErr = err
					}
					log.Warn("failed to delete orphaned R2 object", slog.String("key", key), slog.Any("error", err))
				}
			}
			if failed > 0 {
				return fmt.Errorf("media: failed to delete %d R2 object(s): %w", failed, firstErr)
			}
			return nil
		}

		entityID := job.EntityID
		if entityID == "" {
			entityID = job.FestID
		}
		if job.JobID == "" || job.FestID == "" || entityID == "" || job.RawKey == "" {
			return amqpqueue.Permanent(errors.New("media: incomplete media job payload"))
		}

		updater, ok := updaters[kind]
		if !ok || updater == nil {
			return amqpqueue.Permanent(fmt.Errorf("media: no updater registered for kind %q", kind))
		}

		var (
			maxDim   int
			finalKey string
		)
		switch kind {
		case KindFestLogo:
			maxDim = MaxLogoDim
			finalKey = fmt.Sprintf("fests/%s/logo-%s.webp", job.FestID, job.JobID)
		case KindSponsorLogo:
			maxDim = MaxLogoDim
			finalKey = fmt.Sprintf("fests/%s/sponsors/%s/logo-%s.webp", job.FestID, entityID, job.JobID)
		case KindEventBanner:
			maxDim = MaxBannerDim
			finalKey = fmt.Sprintf("fests/%s/events/%s/banner-%s.webp", job.FestID, entityID, job.JobID)
		default:
			return amqpqueue.Permanent(fmt.Errorf("media: unknown job kind %q", kind))
		}

		reader, err := store.Get(ctx, job.RawKey)
		if err != nil {
			return fmt.Errorf("download raw image %q: %w", job.RawKey, err)
		}
		webpBytes, convErr := ConvertToWebP(reader, maxDim)
		_ = reader.Close()
		if convErr != nil {
			if errors.Is(convErr, ErrUnsupportedImage) {
				_ = updater.MarkImageFailed(ctx, entityID, job.JobID)
				_ = store.Delete(ctx, job.RawKey)
				return amqpqueue.Permanent(convErr)
			}
			return convErr
		}

		if err := store.Put(ctx, finalKey, bytes.NewReader(webpBytes), int64(len(webpBytes)), "image/webp", immutableCacheControl); err != nil {
			return fmt.Errorf("upload webp image %q: %w", finalKey, err)
		}

		publicURL := store.PublicURL(finalKey)
		applied, err := updater.MarkImageReady(ctx, entityID, job.JobID, publicURL, finalKey)
		if err != nil {
			return fmt.Errorf("mark %s ready: %w", kind, err)
		}

		// Best-effort cleanup of raw staged file.
		if err := store.Delete(ctx, job.RawKey); err != nil {
			log.Warn("failed to delete staged raw image", slog.String("key", job.RawKey), slog.Any("error", err))
		}

		if !applied {
			// A newer upload superseded this job — delete our stale output instead of leaving an orphan!
			if err := store.Delete(ctx, finalKey); err != nil {
				log.Warn("failed to delete superseded webp output", slog.String("key", finalKey), slog.Any("error", err))
			}
			log.Info("discarded superseded media job",
				slog.String("kind", kind),
				slog.String("entity_id", entityID),
				slog.String("job_id", job.JobID),
			)
			return nil
		}

		if job.PreviousLogoKey != "" && job.PreviousLogoKey != finalKey {
			if err := store.Delete(ctx, job.PreviousLogoKey); err != nil {
				log.Warn("failed to delete previous image", slog.String("key", job.PreviousLogoKey), slog.Any("error", err))
			}
		}

		log.Info("processed media image",
			slog.String("kind", kind),
			slog.String("fest_id", job.FestID),
			slog.String("entity_id", entityID),
			slog.String("key", finalKey),
			slog.Int("bytes", len(webpBytes)),
		)
		return nil
	}

	return worker.NewQueueWorker(WorkerName, broker, handler, concurrency, logger)
}
