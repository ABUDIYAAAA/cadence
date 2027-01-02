package canvasflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
)

const (
	SyncWorkerName        = "canvasflow_sync"
	MaintenanceWorkerName = "canvasflow_maintenance"
)

// NewSyncWorker returns a QueueWorker consuming canvasflow_sync outbox jobs from RabbitMQ,
// fetching each full response from CanvasFlow, persisting it, and running configured auto-sync pipelines.
func NewSyncWorker(broker amqpqueue.Broker, svc *Service, concurrency int, logger *slog.Logger) worker.Worker {
	handler := func(ctx context.Context, msg amqpqueue.Delivery) error {
		var job SyncJob
		if err := json.Unmarshal(msg.Body, &job); err != nil {
			return amqpqueue.Permanent(fmt.Errorf("decode canvasflow sync job: %w", err))
		}
		if job.RemoteFormID == "" || job.RemoteResponseID == "" {
			return amqpqueue.Permanent(fmt.Errorf("canvasflow sync job missing remote_form_id or remote_response_id"))
		}
		if err := svc.SyncRemoteResponse(ctx, job); err != nil {
			if errors.Is(err, ErrNeedsReconnect) || errors.Is(err, ErrFormInactive) || errors.Is(err, ErrFormClosed) {
				return amqpqueue.Permanent(err)
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.Status == 403 || apiErr.Status == 404) {
				return amqpqueue.Permanent(err)
			}
			return err
		}
		return nil
	}
	return worker.NewQueueWorker(SyncWorkerName, broker, handler, concurrency, logger)
}

// MaintenanceWorker runs daily to (1) refresh CanvasFlow connections idle >30 days so the 90-day
// inactivity timeout never cuts off a live fest, and (2) reconcile any missed webhook responses.
type MaintenanceWorker struct {
	svc      *Service
	interval time.Duration
	logger   *slog.Logger
}

func NewMaintenanceWorker(svc *Service, interval time.Duration, logger *slog.Logger) *MaintenanceWorker {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &MaintenanceWorker{
		svc:      svc,
		interval: interval,
		logger:   logger.With(slog.String("worker", MaintenanceWorkerName)),
	}
}

func (w *MaintenanceWorker) Name() string {
	return MaintenanceWorkerName
}

func (w *MaintenanceWorker) Run(ctx context.Context) error {
	w.logger.Info("canvasflow maintenance worker started", slog.Duration("interval", w.interval))
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			w.logger.Info("canvasflow maintenance worker stopping")
			return nil
		case <-ticker.C:
			w.svc.RunKeepaliveAndReconcile(ctx)
		}
	}
}
