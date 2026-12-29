package mailer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"devclubxnst.com/cadence/pkg/amqpqueue"
)

const (
	DefaultEmailQueue = "cadence_emails"

	// maxDeliveryRetries is how many times a failed email is retried before being dropped.
	maxDeliveryRetries = 3
	retryCountHeader   = amqpqueue.DefaultRetryHeader
)

var (
	ErrNilMailer = errors.New("mailer instance cannot be nil")
)

// Job represents a generic email task serialized into RabbitMQ.
type Job struct {
	To          string         `json:"to"`
	Subject     string         `json:"subject"`
	Template    string         `json:"template,omitempty"`
	HTMLBody    string         `json:"html_body,omitempty"`
	Data        map[string]any `json:"data,omitempty"`
	Attachments []Attachment   `json:"attachments,omitempty"`
}

// Queue manages RabbitMQ publishing and background consumer goroutines.
type Queue struct {
	broker amqpqueue.Broker
	mailer *Mailer
	logger *slog.Logger
}

// NewQueue creates and initializes RabbitMQ connection, channel, and declared queue.
func NewQueue(rabbitURL string, mailer *Mailer) (*Queue, error) {
	if mailer == nil {
		return nil, ErrNilMailer
	}

	logger := slog.Default().With(slog.String("component", "mailer"))
	broker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            rabbitURL,
		QueueName:      DefaultEmailQueue,
		ConsumerPrefix: "mailer-worker",
		Prefetch:       1,
		MaxRetries:     maxDeliveryRetries,
		RetryHeader:    retryCountHeader,
		PublishTimeout: 5 * time.Second,
		Logger:         logger,
	})
	if err != nil {
		return nil, fmt.Errorf("init mailer amqp broker: %w", err)
	}

	return &Queue{
		broker: broker,
		mailer: mailer,
		logger: logger,
	}, nil
}

// NewQueueWithBroker builds a mailer Queue backed by any amqpqueue.Broker (e.g. MemoryBroker in tests).
func NewQueueWithBroker(broker amqpqueue.Broker, mailer *Mailer) (*Queue, error) {
	if mailer == nil {
		return nil, ErrNilMailer
	}
	return &Queue{
		broker: broker,
		mailer: mailer,
		logger: slog.Default().With(slog.String("component", "mailer")),
	}, nil
}

// Enqueue publishes an email job to RabbitMQ.
func (q *Queue) Enqueue(ctx context.Context, job Job) error {
	if q == nil || q.broker == nil {
		return amqpqueue.ErrBrokerClosed
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("marshal email job: %w", err)
	}

	if err := q.broker.Publish(ctx, payload); err != nil {
		return fmt.Errorf("publish email to rabbitmq: %w", err)
	}
	return nil
}

// StartConsumers spins up a pool of background goroutines to consume and dispatch email jobs.
func (q *Queue) StartConsumers(ctx context.Context, workers int) {
	if q == nil || q.broker == nil {
		return
	}
	q.broker.StartConsumers(ctx, workers, q.handleDelivery)
}

func (q *Queue) handleDelivery(_ context.Context, msg amqpqueue.Delivery) error {
	var job Job
	if err := json.Unmarshal(msg.Body, &job); err != nil {
		return amqpqueue.Permanent(fmt.Errorf("parse email job: %w", err))
	}

	sendCtx, sendCancel := context.WithTimeout(context.Background(), 15*time.Second)
	var err error
	if strings.TrimSpace(job.HTMLBody) != "" {
		err = q.mailer.SendHTMLWithAttachments(sendCtx, job.To, job.Subject, job.HTMLBody, job.Attachments)
	} else {
		err = q.mailer.SendWithAttachments(sendCtx, job.To, job.Subject, job.Template, job.Data, job.Attachments)
	}
	sendCancel()

	if err != nil {
		q.logger.Warn("Failed to deliver email",
			slog.String("to", job.To),
			slog.Int("attempt", msg.Attempt),
			slog.Any("error", err),
		)
		if errors.Is(err, ErrTemplateNotFound) || errors.Is(err, ErrHeaderInjection) {
			return amqpqueue.Permanent(err)
		}
		return err
	}

	q.logger.Info("Email delivered successfully",
		slog.String("to", job.To),
		slog.String("subject", job.Subject),
	)
	return nil
}

// IsHealthy returns true if the RabbitMQ connection is active and not closed.
func (q *Queue) IsHealthy() bool {
	return q != nil && q.broker != nil && q.broker.IsHealthy()
}

// Close gracefully terminates open channels and connection.
func (q *Queue) Close() error {
	if q == nil || q.broker == nil {
		return nil
	}
	if err := q.broker.Close(); err != nil && !errors.Is(err, amqpqueue.ErrBrokerClosed) {
		return fmt.Errorf("close rabbitmq queue: %w", err)
	}
	return nil
}
