package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	pkg "devclubxnst.com/cadence/pkg/audit"
)

// WorkerName is the registry name for the audit consumer worker in cmd/worker.
const WorkerName = "audit"

// NewWorker returns a QueueWorker that consumes audit events from RabbitMQ and writes them
// idempotently to audit_logs. Malformed payloads are marked Permanent so they route straight to DLQ.
func NewWorker(broker amqpqueue.Broker, repo *Repository, concurrency int, logger *slog.Logger) worker.Worker {
	handler := func(ctx context.Context, msg amqpqueue.Delivery) error {
		var event pkg.Event
		if err := json.Unmarshal(msg.Body, &event); err != nil {
			return amqpqueue.Permanent(fmt.Errorf("decode audit event: %w", err))
		}
		if err := event.Normalize(ctx); err != nil {
			return amqpqueue.Permanent(err)
		}
		if err := repo.Insert(ctx, event); err != nil {
			return err
		}
		return nil
	}
	return worker.NewQueueWorker(WorkerName, broker, handler, concurrency, logger)
}
