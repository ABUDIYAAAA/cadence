package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/testinfra"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	pkg "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

func TestAuditPipeline_WithTestcontainers(t *testing.T) {
	stack := testinfra.StartStack(t, testinfra.StackOptions{
		Postgres: true,
		RabbitMQ: true,
	})
	env := struct {
		pgPool    *pgxpool.Pool
		rabbitURL string
	}{
		pgPool:    stack.PGPool,
		rabbitURL: stack.RabbitURL,
	}

	quietLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()

	writer := outbox.NewWriter(env.pgPool)
	recorder := NewOutboxRecorder(writer)
	repo := NewRepository(env.pgPool)

	queueName := "cadence_audit_test_" + uuid.NewString()[:8]
	broker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            env.rabbitURL,
		QueueName:      queueName,
		DLQName:        queueName + ".dlq",
		ConsumerPrefix: "audit-test",
		Prefetch:       10,
		MaxRetries:     2,
		PublishTimeout: 5 * time.Second,
		Logger:         quietLogger,
	})
	if err != nil {
		t.Fatalf("init amqp broker: %v", err)
	}
	defer func() { _ = broker.Close() }()

	// Helper to enqueue against our isolated test queue name.
	enqueueTyped := func(tx bool, ev pkg.Event) (string, error) {
		if err := ev.Normalize(ctx); err != nil {
			return "", err
		}
		if tx {
			dbTx, err := env.pgPool.Begin(ctx)
			if err != nil {
				return "", err
			}
			if err := writer.EnqueueTx(ctx, dbTx, ev.ID, queueName, string(ev.Action), ev); err != nil {
				_ = dbTx.Rollback(ctx)
				return "", err
			}
			// Explicitly test rollback inside subtest below via recorder directly.
			return ev.ID, dbTx.Commit(ctx)
		}
		return ev.ID, writer.Enqueue(ctx, ev.ID, queueName, string(ev.Action), ev)
	}

	// 1. Atomicity: RecordTx inside a rolled-back transaction writes 0 rows.
	t.Run("RecordTx rolls back atomically", func(t *testing.T) {
		ev, err := pkg.NewEvent(pkg.ActionAuthLoginSuccess, pkg.TargetUser, uuid.NewString(), "login", pkg.AuthLoginMetadata{Provider: "kael"})
		if err != nil {
			t.Fatalf("NewEvent: %v", err)
		}
		tx, err := env.pgPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		if err := recorder.RecordTx(ctx, tx, ev); err != nil {
			t.Fatalf("RecordTx: %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatalf("rollback: %v", err)
		}
		var count int
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE id = $1`, ev.ID).Scan(&count); err != nil {
			t.Fatalf("count outbox: %v", err)
		}
		if count != 0 {
			t.Fatalf("expected 0 outbox rows after rollback, got %d", count)
		}
	})

	// 2. End-to-end strongly-typed pipeline: outbox -> Relay -> RabbitMQ -> Audit Worker -> audit_logs.
	t.Run("end-to-end typed outbox to audit_logs", func(t *testing.T) {
		theme := "dark"
		ws := "devclub"
		actorID := uuid.NewString()
		ev, err := pkg.NewEvent(
			pkg.ActionAuthPreferencesSet,
			pkg.TargetPreferences,
			actorID,
			"Updated preferences",
			pkg.PreferencesUpdatedMetadata{Theme: &theme, CurrentWorkspace: &ws},
		)
		if err != nil {
			t.Fatalf("NewEvent: %v", err)
		}
		ev.Actor = pkg.Actor{ID: &actorID, Email: "alice@example.com"}

		evID, err := enqueueTyped(true, ev)
		if err != nil {
			t.Fatalf("enqueue: %v", err)
		}

		relay := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{queueName: broker}, outbox.RelayConfig{
			PollInterval: 50 * time.Millisecond,
			BatchSize:    50,
			Logger:       quietLogger,
		})
		published, err := relay.ProcessBatch(ctx)
		if err != nil || published != 1 {
			t.Fatalf("ProcessBatch: published=%d err=%v, want 1", published, err)
		}

		// Start real audit QueueWorker.
		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()
		go func() {
			_ = worker.Run(wCtx, []worker.Worker{NewWorker(broker, repo, 2, quietLogger)})
		}()

		deadline := time.Now().Add(10 * time.Second)
		var stored pkg.Event
		var rawMeta []byte
		var actorEmail string
		found := false
		for time.Now().Before(deadline) {
			err := env.pgPool.QueryRow(ctx, `
				SELECT id, action, target_type, actor_email, description, metadata
				FROM audit_logs WHERE id = $1
			`, evID).Scan(&stored.ID, &stored.Action, &stored.TargetType, &actorEmail, &stored.Description, &rawMeta)
			if err == nil {
				found = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !found {
			t.Fatalf("timed out waiting for audit event %s in audit_logs", evID)
		}
		stored.Metadata = rawMeta
		decoded, err := pkg.DecodeMetadata(stored)
		if err != nil {
			t.Fatalf("DecodeMetadata: %v", err)
		}
		typed, ok := decoded.(pkg.PreferencesUpdatedMetadata)
		if !ok || typed.Theme == nil || *typed.Theme != "dark" || typed.CurrentWorkspace == nil || *typed.CurrentWorkspace != "devclub" {
			t.Fatalf("unexpected decoded metadata: %#v", decoded)
		}
		if actorEmail != "alice@example.com" {
			t.Fatalf("actor_email = %q, want alice@example.com", actorEmail)
		}

		// 3. Idempotency: inserting the same Event.ID twice keeps exactly 1 row.
		if err := repo.Insert(ctx, stored); err != nil {
			t.Fatalf("duplicate Insert: %v", err)
		}
		var count int
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE id = $1`, evID).Scan(&count); err != nil {
			t.Fatalf("count audit_logs: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected 1 row in audit_logs after duplicate insert, got %d", count)
		}
	})

	// 4. Concurrent relays with FOR UPDATE SKIP LOCKED process batch without blocking/duplicating.
	t.Run("concurrent relays skip locked rows", func(t *testing.T) {
		const total = 10
		for i := 0; i < total; i++ {
			ev := pkg.NewSimpleEvent(pkg.ActionAuthLogout, pkg.TargetSession, uuid.NewString(), fmt.Sprintf("logout %d", i))
			if _, err := enqueueTyped(false, ev); err != nil {
				t.Fatalf("enqueue %d: %v", i, err)
			}
		}

		relay1 := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{queueName: broker}, outbox.RelayConfig{BatchSize: 5, Logger: quietLogger})
		relay2 := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{queueName: broker}, outbox.RelayConfig{BatchSize: 5, Logger: quietLogger})

		var wg sync.WaitGroup
		var pub1, pub2 int
		var err1, err2 error
		wg.Add(2)
		go func() { defer wg.Done(); pub1, err1 = relay1.ProcessBatch(ctx) }()
		go func() { defer wg.Done(); pub2, err2 = relay2.ProcessBatch(ctx) }()
		wg.Wait()
		if err1 != nil || err2 != nil {
			t.Fatalf("concurrent relay errors: err1=%v err2=%v", err1, err2)
		}
		if pub1+pub2 != total {
			// Drain any remaining if one goroutine finished before acquiring locks.
			rem, err := relay1.ProcessBatch(ctx)
			if err != nil {
				t.Fatalf("drain relay: %v", err)
			}
			if pub1+pub2+rem != total {
				t.Fatalf("expected %d total published, got %d", total, pub1+pub2+rem)
			}
		}
	})

	// 5. Poison message (malformed JSON) routes straight to DLQ.
	t.Run("poison message routes to dlq", func(t *testing.T) {
		dlqQueue := "cadence_audit_poison_" + uuid.NewString()[:8]
		pBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
			URL:            env.rabbitURL,
			QueueName:      dlqQueue,
			DLQName:        dlqQueue + ".dlq",
			ConsumerPrefix: "poison-test",
			Prefetch:       1,
			MaxRetries:     1,
			PublishTimeout: 5 * time.Second,
			Logger:         quietLogger,
		})
		if err != nil {
			t.Fatalf("init poison broker: %v", err)
		}
		defer func() { _ = pBroker.Close() }()

		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()
		go func() {
			_ = worker.Run(wCtx, []worker.Worker{NewWorker(pBroker, repo, 1, quietLogger)})
		}()

		if err := pBroker.Publish(ctx, []byte(`{not-valid-json`)); err != nil {
			t.Fatalf("publish poison: %v", err)
		}

		conn, err := amqp.Dial(env.rabbitURL)
		if err != nil {
			t.Fatalf("dial amqp: %v", err)
		}
		defer func() { _ = conn.Close() }()
		ch, err := conn.Channel()
		if err != nil {
			t.Fatalf("open channel: %v", err)
		}
		defer func() { _ = ch.Close() }()

		dlqName := dlqQueue + ".dlq"
		deadline := time.Now().Add(10 * time.Second)
		gotDLQ := false
		for time.Now().Before(deadline) {
			msg, ok, err := ch.Get(dlqName, true)
			if err == nil && ok {
				if !json.Valid(msg.Body) {
					gotDLQ = true
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !gotDLQ {
			t.Fatalf("expected malformed message in DLQ %s", dlqName)
		}
	})

	// 6. Retention prune deletes only published rows older than retention.
	t.Run("retention prune keeps pending and fresh rows", func(t *testing.T) {
		oldID := uuid.NewString()
		freshID := uuid.NewString()
		pendingID := uuid.NewString()

		oldTime := time.Now().UTC().Add(-10 * 24 * time.Hour)
		freshTime := time.Now().UTC().Add(-1 * time.Hour)

		_, err := env.pgPool.Exec(ctx, `
			INSERT INTO outbox_events (id, queue_name, event_type, payload, published_at)
			VALUES
				($1, $4, 'system.backup_recovered', '{}'::jsonb, $5),
				($2, $4, 'system.backup_recovered', '{}'::jsonb, $6),
				($3, $4, 'system.backup_recovered', '{}'::jsonb, NULL)
		`, oldID, freshID, pendingID, queueName, oldTime, freshTime)
		if err != nil {
			t.Fatalf("seed prune rows: %v", err)
		}

		relay := outbox.NewRelay(env.pgPool, nil, outbox.RelayConfig{Logger: quietLogger})
		deleted, err := relay.PrunePublished(ctx, 7*24*time.Hour)
		if err != nil || deleted != 1 {
			t.Fatalf("PrunePublished: deleted=%d err=%v, want 1", deleted, err)
		}

		var remaining int
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE id IN ($1, $2, $3)`, oldID, freshID, pendingID).Scan(&remaining); err != nil {
			t.Fatalf("count remaining: %v", err)
		}
		if remaining != 2 {
			t.Fatalf("expected 2 remaining rows (fresh + pending), got %d", remaining)
		}
	})

	// 7. Failing outbox rows back off and dead-letter without head-of-line blocking healthy events.
	t.Run("failing rows back off and dead-letter without blocking healthy events", func(t *testing.T) {
		poisonID := uuid.NewString()
		healthyEv := pkg.NewSimpleEvent(pkg.ActionAuthLogout, pkg.TargetSession, uuid.NewString(), "healthy behind poison")

		if err := writer.Enqueue(ctx, poisonID, "failing_queue", "bad.event", map[string]string{"x": "1"}); err != nil {
			t.Fatalf("enqueue poison row: %v", err)
		}
		healthyID, err := enqueueTyped(false, healthyEv)
		if err != nil {
			t.Fatalf("enqueue healthy row: %v", err)
		}

		failBroker := &alwaysFailBroker{err: fmt.Errorf("broker unavailable")}
		relay := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{
			queueName:       broker,
			"failing_queue": failBroker,
		}, outbox.RelayConfig{
			BatchSize:   10,
			MaxAttempts: 2,
			BaseBackoff: 30 * time.Millisecond,
			Logger:      quietLogger,
		})

		// First pass: poison row fails (attempts=1, backed off), healthy row still publishes!
		pub, err := relay.ProcessBatch(ctx)
		if err != nil || pub < 1 {
			t.Fatalf("pass 1 ProcessBatch: pub=%d err=%v, want >=1", pub, err)
		}
		var healthyPub *time.Time
		if err := env.pgPool.QueryRow(ctx, `SELECT published_at FROM outbox_events WHERE id = $1`, healthyID).Scan(&healthyPub); err != nil || healthyPub == nil {
			t.Fatalf("expected healthy event to publish despite earlier poison row, published_at=%v err=%v", healthyPub, err)
		}

		// Wait for backoff window, second pass dead-letters the poison row (failed_at != NULL).
		time.Sleep(50 * time.Millisecond)
		if _, err := relay.ProcessBatch(ctx); err != nil {
			t.Fatalf("pass 2 ProcessBatch: %v", err)
		}
		var attempts int
		var failedAt *time.Time
		if err := env.pgPool.QueryRow(ctx, `SELECT attempts, failed_at FROM outbox_events WHERE id = $1`, poisonID).Scan(&attempts, &failedAt); err != nil {
			t.Fatalf("query poison row: %v", err)
		}
		if attempts != 2 || failedAt == nil {
			t.Fatalf("expected poison row dead-lettered (attempts=2, failed_at!=nil), got attempts=%d failed_at=%v", attempts, failedAt)
		}
	})
}

type alwaysFailBroker struct {
	err error
}

func (b *alwaysFailBroker) Publish(_ context.Context, _ []byte, _ ...amqpqueue.PublishOption) error {
	return b.err
}
func (b *alwaysFailBroker) StartConsumers(_ context.Context, _ int, _ amqpqueue.Handler) {}
func (b *alwaysFailBroker) IsHealthy() bool                                              { return false }
func (b *alwaysFailBroker) Close() error                                                 { return nil }
