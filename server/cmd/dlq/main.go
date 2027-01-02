package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/media"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/canvasflow"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/pkg/amqpqueue"
)

type queuePair struct {
	Queue string
	DLQ   string
}

var knownQueues = []queuePair{
	{Queue: audit.QueueName, DLQ: audit.DLQName},
	{Queue: media.QueueName, DLQ: media.DLQName},
	{Queue: chat.NotificationQueueName, DLQ: chat.NotificationDLQName},
	{Queue: notifications.FanoutQueueName, DLQ: notifications.FanoutDLQName},
	{Queue: canvasflow.SyncQueueName, DLQ: canvasflow.SyncDLQName},
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage:\n  dlq inspect\n  dlq replay -queue <queue-name|dlq-name|outbox> [-limit 100]\n")
		os.Exit(2)
	}

	cfg, err := config.NewConfig()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	cmd := strings.ToLower(strings.TrimSpace(os.Args[1]))
	switch cmd {
	case "inspect":
		if err := runInspect(cfg); err != nil {
			log.Fatalf("inspect failed: %v", err)
		}
	case "replay":
		fs := flag.NewFlagSet("replay", flag.ExitOnError)
		queueName := fs.String("queue", "", "Queue name, DLQ name, or 'outbox'")
		limit := fs.Int("limit", 100, "Maximum number of messages/rows to replay")
		_ = fs.Parse(os.Args[2:])
		if strings.TrimSpace(*queueName) == "" {
			log.Fatal("-queue is required")
		}
		if *limit <= 0 {
			log.Fatal("-limit must be positive")
		}
		if err := runReplay(cfg, strings.TrimSpace(*queueName), *limit); err != nil {
			log.Fatalf("replay failed: %v", err)
		}
	default:
		log.Fatalf("unknown subcommand %q (expected 'inspect' or 'replay')", cmd)
	}
}

func runInspect(cfg *config.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	fmt.Println("=== RabbitMQ DLQs ===")
	if cfg.RabbitMQURL != "" {
		shared, err := amqpqueue.DialAMQPConnection(cfg.RabbitMQURL)
		if err != nil {
			return fmt.Errorf("connect rabbitmq: %w", err)
		}
		defer func() { _ = shared.Close() }()
		conn, err := shared.EnsureConnection()
		if err != nil {
			return err
		}
		ch, err := conn.Channel()
		if err != nil {
			return fmt.Errorf("open channel: %w", err)
		}
		defer func() { _ = ch.Close() }()
		for _, qp := range knownQueues {
			q, err := ch.QueueInspect(qp.DLQ)
			if err != nil {
				fmt.Printf("  %-32s error: %v\n", qp.DLQ, err)
				continue
			}
			fmt.Printf("  %-32s messages=%d\n", qp.DLQ, q.Messages)
		}
	} else {
		fmt.Println("  (RABBITMQ_URL not set)")
	}

	fmt.Println("\n=== Failed Outbox Events (outbox_events.failed_at IS NOT NULL) ===")
	pool, err := database.NewPoolWithOptions(ctx, cfg.DatabaseURL, database.PoolOptions{MaxConns: 2, MinConns: 1})
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	rows, err := pool.Query(ctx, `
		SELECT queue_name, COUNT(*)::int
		FROM outbox_events
		WHERE failed_at IS NOT NULL
		GROUP BY queue_name
		ORDER BY queue_name ASC
	`)
	if err != nil {
		return fmt.Errorf("query failed outbox events: %w", err)
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var qn string
		var cnt int
		if err := rows.Scan(&qn, &cnt); err != nil {
			return err
		}
		fmt.Printf("  %-32s rows=%d\n", qn, cnt)
		total += cnt
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if total == 0 {
		fmt.Println("  (none)")
	}
	return nil
}

func runReplay(cfg *config.Config, target string, limit int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if strings.EqualFold(target, "outbox") {
		pool, err := database.NewPoolWithOptions(ctx, cfg.DatabaseURL, database.PoolOptions{MaxConns: 2, MinConns: 1})
		if err != nil {
			return fmt.Errorf("connect postgres: %w", err)
		}
		defer pool.Close()

		tag, err := pool.Exec(ctx, `
			UPDATE outbox_events
			SET failed_at = NULL,
			    attempts = 0,
			    next_attempt_at = CURRENT_TIMESTAMP,
			    locked_until = NULL,
			    last_error = NULL
			WHERE id IN (
				SELECT id FROM outbox_events
				WHERE failed_at IS NOT NULL
				ORDER BY failed_at ASC
				LIMIT $1
			)
		`, limit)
		if err != nil {
			return fmt.Errorf("replay failed outbox events: %w", err)
		}
		fmt.Printf("Requeued %d failed outbox events\n", tag.RowsAffected())
		return nil
	}

	var pair *queuePair
	for i := range knownQueues {
		if knownQueues[i].Queue == target || knownQueues[i].DLQ == target {
			pair = &knownQueues[i]
			break
		}
	}
	if pair == nil {
		return fmt.Errorf("unknown queue %q (expected 'outbox' or one of the known queues/DLQs)", target)
	}

	shared, err := amqpqueue.DialAMQPConnection(cfg.RabbitMQURL)
	if err != nil {
		return fmt.Errorf("connect rabbitmq: %w", err)
	}
	defer func() { _ = shared.Close() }()
	conn, err := shared.EnsureConnection()
	if err != nil {
		return err
	}
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer func() { _ = ch.Close() }()
	if err := ch.Confirm(false); err != nil {
		return fmt.Errorf("enable publisher confirms: %w", err)
	}

	replayed := 0
	for i := 0; i < limit; i++ {
		msg, ok, err := ch.Get(pair.DLQ, false)
		if err != nil {
			return fmt.Errorf("get from %s: %w", pair.DLQ, err)
		}
		if !ok {
			break
		}
		headers := amqp.Table{}
		for k, v := range msg.Headers {
			headers[k] = v
		}
		headers[amqpqueue.DefaultRetryHeader] = int32(0)
		delete(headers, amqpqueue.DefaultErrorHeader)

		confirm, err := ch.PublishWithDeferredConfirmWithContext(
			ctx,
			"",
			pair.Queue,
			true,
			false,
			amqp.Publishing{
				DeliveryMode: amqp.Persistent,
				ContentType:  msg.ContentType,
				Timestamp:    time.Now(),
				Headers:      headers,
				Body:         msg.Body,
			},
		)
		if err != nil || confirm == nil || !confirm.Wait() {
			_ = msg.Nack(false, true)
			return fmt.Errorf("failed to confirm replay publish to %s: %w", pair.Queue, err)
		}
		if err := msg.Ack(false); err != nil {
			return fmt.Errorf("ack dlq message: %w", err)
		}
		replayed++
	}
	fmt.Printf("Replayed %d messages from %s -> %s\n", replayed, pair.DLQ, pair.Queue)
	return nil
}
