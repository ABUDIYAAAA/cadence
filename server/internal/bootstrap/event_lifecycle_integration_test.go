package bootstrap_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/outbox"
)

func TestSYSHIGH15_EventCancelAndCompleteLifecycle(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	outboxWriter := outbox.NewWriter(pool)
	auditor := audit.NewOutboxRecorder(outboxWriter)
	festsRepo := fests.NewRepository(pool, outboxWriter, auditor)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(pool, outboxWriter, auditor)
	eventsSvc := events.NewService(eventsRepo, festsSvc, nil)
	judgingRepo := judging.NewRepository(pool)

	var (
		mu               sync.Mutex
		archivedChannels []string
		notifiedRegs     []string
	)
	eventsSvc.WithChannelArchivedHook(func(_ context.Context, chID string) {
		mu.Lock()
		archivedChannels = append(archivedChannels, chID)
		mu.Unlock()
	})
	eventsSvc.WithRegistrationStatusNotifier(func(_ context.Context, _ *fests.Fest, _ *events.Event, reg *events.Registration, status string, _ *string, _ []string) {
		if status == events.RegStatusCancelled {
			mu.Lock()
			notifiedRegs = append(notifiedRegs, reg.ID)
			mu.Unlock()
		}
	})

	now := time.Now().UTC()
	future := now.Add(48 * time.Hour)

	var ownerID, orgID, partID, festID, connID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'owner-h15@example.com', 'Owner') RETURNING id::text`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'org-h15@example.com', 'Org') RETURNING id::text`).Scan(&orgID); err != nil {
		t.Fatalf("seed org: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (id, email, name) VALUES (gen_random_uuid(), 'part-h15@example.com', 'Participant') RETURNING id::text`).Scan(&partID); err != nil {
		t.Fatalf("seed participant: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date, status)
		VALUES ('h15-fest', 'H15 Fest', $1::uuid, $2, $3, 'active')
		RETURNING id::text
	`, ownerID, now, future).Scan(&festID); err != nil {
		t.Fatalf("seed fest: %v", err)
	}
	// Add owner, organiser, participant memberships.
	var ownerGroupID, orgGroupID, partGroupID string
	if err := pool.QueryRow(ctx, `INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser) VALUES ($1::uuid, 'owner', TRUE, TRUE) RETURNING id::text`, festID).Scan(&ownerGroupID); err != nil {
		t.Fatalf("seed owner group: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser) VALUES ($1::uuid, 'organiser', TRUE, TRUE) RETURNING id::text`, festID).Scan(&orgGroupID); err != nil {
		t.Fatalf("seed org group: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO fest_permission_groups (fest_id, name, is_system, is_organiser) VALUES ($1::uuid, 'participant', TRUE, FALSE) RETURNING id::text`, festID).Scan(&partGroupID); err != nil {
		t.Fatalf("seed part group: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO fest_group_permissions (group_id, permission_key) VALUES ($1::uuid, $2)`, orgGroupID, fests.PermFestEventsUpdate); err != nil {
		t.Fatalf("grant org perm: %v", err)
	}
	addMember := func(uid, email, groupID string) {
		var mid string
		if err := pool.QueryRow(ctx, `INSERT INTO fest_members (fest_id, user_id, email) VALUES ($1::uuid, $2::uuid, $3) RETURNING id::text`, festID, uid, email).Scan(&mid); err != nil {
			t.Fatalf("seed member %s: %v", email, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1::uuid, $2::uuid)`, mid, groupID); err != nil {
			t.Fatalf("seed member group %s: %v", email, err)
		}
	}
	addMember(ownerID, "owner-h15@example.com", ownerGroupID)
	addMember(orgID, "org-h15@example.com", orgGroupID)
	addMember(partID, "part-h15@example.com", partGroupID)

	if err := pool.QueryRow(ctx, `
		INSERT INTO canvasflow_connections (
			scope, fest_id, owner_user_id, canvasflow_user_id,
			access_token_enc, refresh_token_enc, expires_at, status
		)
		VALUES ('fest', $1::uuid, $2::uuid, 'cf-h15', '\x01'::bytea, '\x02'::bytea, $3, 'active')
		RETURNING id::text
	`, festID, ownerID, future).Scan(&connID); err != nil {
		t.Fatalf("seed cf conn: %v", err)
	}

	seedEventGraph := func(slug, pubToken string) (evID, gateID, roundID, regFormID, fbFormID, chID string) {
		if err := pool.QueryRow(ctx, `
			INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
			VALUES ($1::uuid, $2, $3, 'published', 'public', 'solo', $4, $5, $6::uuid)
			RETURNING id::text
		`, festID, slug, slug, now, future, ownerID).Scan(&evID); err != nil {
			t.Fatalf("seed event %s: %v", slug, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO event_registrations (event_id, user_id, participant_email, status, registered_by)
			VALUES ($1::uuid, $2::uuid, 'part-h15@example.com', 'confirmed', $2::uuid)
		`, evID, partID); err != nil {
			t.Fatalf("seed reg: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO checkin_gates (fest_id, event_id, name, is_active, created_by)
			VALUES ($1::uuid, $2::uuid, $3, TRUE, $4::uuid)
			RETURNING id::text
		`, festID, evID, "Gate "+slug, ownerID).Scan(&gateID); err != nil {
			t.Fatalf("seed gate: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, status, public_leaderboard_token, leaderboard_visibility, leaderboard_live, scores_locked, created_by)
			VALUES ($1::uuid, $2::uuid, 'Round 1', 1, 'active', $3, 'public', TRUE, TRUE, $4::uuid)
			RETURNING id::text
		`, festID, evID, pubToken, ownerID).Scan(&roundID); err != nil {
			t.Fatalf("seed round: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO canvasflow_forms (fest_id, event_id, connection_id, remote_form_id, title, purpose, is_active)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'Reg Form', 'registration', TRUE)
			RETURNING id::text
		`, festID, evID, connID, "rm-reg-"+slug).Scan(&regFormID); err != nil {
			t.Fatalf("seed reg form: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO canvasflow_forms (fest_id, event_id, connection_id, remote_form_id, title, purpose, is_active)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'Feedback Form', 'feedback', TRUE)
			RETURNING id::text
		`, festID, evID, connID, "rm-fb-"+slug).Scan(&fbFormID); err != nil {
			t.Fatalf("seed fb form: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO chat_channels (fest_id, event_id, slug, name, scope_type, is_archived, created_by)
			VALUES ($1::uuid, $2::uuid, $3, $3, 'event', FALSE, $4::uuid)
			RETURNING id::text
		`, festID, evID, "ch-"+slug, ownerID).Scan(&chID); err != nil {
			t.Fatalf("seed chat channel: %v", err)
		}
		return
	}

	evCancelID, gateCancelID, roundCancelID, regFormCancelID, fbFormCancelID, chCancelID := seedEventGraph("cancel-me", "tok-cancel-h15")
	evCompID, gateCompID, roundCompID, regFormCompID, fbFormCompID, chCompID := seedEventGraph("complete-me", "tok-complete-h15")

	// Non-owner organiser MUST be forbidden from cancelling or completing.
	if _, err := eventsSvc.CancelEvent(ctx, "h15-fest", "cancel-me", orgID, nil); !errors.Is(err, events.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-owner CancelEvent, got %v", err)
	}
	if _, err := eventsSvc.CompleteEvent(ctx, "h15-fest", "complete-me", orgID); !errors.Is(err, events.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-owner CompleteEvent, got %v", err)
	}

	// Owner cannot bypass dedicated endpoints via PATCH.
	stCancelled := events.StatusCancelled
	if _, err := eventsSvc.UpdateEvent(ctx, "h15-fest", "cancel-me", ownerID, events.UpdateEventRequest{Status: &stCancelled}); !errors.Is(err, events.ErrInvalidEventTransition) {
		t.Fatalf("expected ErrInvalidEventTransition via PATCH status=cancelled, got %v", err)
	}

	// --- Cancel event ---
	reason := "Venue flooded"
	cancelRes, err := eventsSvc.CancelEvent(ctx, "h15-fest", "cancel-me", ownerID, &reason)
	if err != nil {
		t.Fatalf("owner CancelEvent failed: %v", err)
	}
	if cancelRes.Event.Status != events.StatusCancelled || cancelRes.CancelledRegistrations != 1 || cancelRes.DeactivatedGates != 1 || cancelRes.ClosedRounds != 1 || cancelRes.DeactivatedForms != 2 || cancelRes.ArchivedChannels != 1 {
		t.Fatalf("unexpected cancel result: %+v", cancelRes)
	}
	if cancelRes.Event.CancellationReason == nil || *cancelRes.Event.CancellationReason != reason {
		t.Fatalf("expected cancellation reason %q, got %v", reason, cancelRes.Event.CancellationReason)
	}
	// Verify DB propagation for cancel.
	var regStatus, roundStatus string
	var gateActive, regFormActive, fbFormActive, chArchived bool
	_ = pool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE event_id = $1::uuid`, evCancelID).Scan(&regStatus)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM checkin_gates WHERE id = $1::uuid`, gateCancelID).Scan(&gateActive)
	_ = pool.QueryRow(ctx, `SELECT status FROM event_judging_rounds WHERE id = $1::uuid`, roundCancelID).Scan(&roundStatus)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM canvasflow_forms WHERE id = $1::uuid`, regFormCancelID).Scan(&regFormActive)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM canvasflow_forms WHERE id = $1::uuid`, fbFormCancelID).Scan(&fbFormActive)
	_ = pool.QueryRow(ctx, `SELECT is_archived FROM chat_channels WHERE id = $1::uuid`, chCancelID).Scan(&chArchived)
	if regStatus != "cancelled" || gateActive || roundStatus != "closed" || regFormActive || fbFormActive || !chArchived {
		t.Fatalf("cancel propagation mismatch: reg=%s gate=%v round=%s regForm=%v fbForm=%v chArchived=%v", regStatus, gateActive, roundStatus, regFormActive, fbFormActive, chArchived)
	}
	// Verify transactional notification outbox row and channel archive hook fired.
	var notifOutboxCount int
	if err := pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM outbox_events
		WHERE queue_name = 'notifications.fanout' AND payload::text LIKE '%' || $1 || '%'
	`, evCancelID).Scan(&notifOutboxCount); err != nil {
		t.Fatalf("query notification outbox: %v", err)
	}
	if notifOutboxCount != 1 {
		t.Fatalf("expected 1 transactional notifications.fanout outbox row, got %d", notifOutboxCount)
	}
	if len(archivedChannels) != 1 || archivedChannels[0] != chCancelID {
		t.Fatalf("expected cancel channel archive hook to fire, channels=%v", archivedChannels)
	}
	// Cancelled event cannot be reopened or completed.
	if _, err := eventsSvc.CompleteEvent(ctx, "h15-fest", "cancel-me", ownerID); !errors.Is(err, events.ErrInvalidEventTransition) {
		t.Fatalf("expected ErrInvalidEventTransition completing cancelled event, got %v", err)
	}
	stPub := events.StatusPublished
	if _, err := eventsSvc.UpdateEvent(ctx, "h15-fest", "cancel-me", ownerID, events.UpdateEventRequest{Status: &stPub}); !errors.Is(err, events.ErrInvalidEventTransition) {
		t.Fatalf("expected ErrInvalidEventTransition reopening cancelled event, got %v", err)
	}
	// Public leaderboard stays readable for cancelled event.
	if _, err := judgingRepo.GetRoundByPublicToken(ctx, "tok-cancel-h15"); err != nil {
		t.Fatalf("expected public leaderboard to remain readable for cancelled event, got %v", err)
	}

	// --- Complete event ---
	compRes, err := eventsSvc.CompleteEvent(ctx, "h15-fest", "complete-me", ownerID)
	if err != nil {
		t.Fatalf("owner CompleteEvent failed: %v", err)
	}
	if compRes.Event.Status != events.StatusCompleted || compRes.DeactivatedGates != 1 || compRes.ClosedRounds != 1 || compRes.DeactivatedForms != 1 || compRes.ArchivedChannels != 1 {
		t.Fatalf("unexpected complete result: %+v", compRes)
	}
	_ = pool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE event_id = $1::uuid`, evCompID).Scan(&regStatus)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM checkin_gates WHERE id = $1::uuid`, gateCompID).Scan(&gateActive)
	_ = pool.QueryRow(ctx, `SELECT status FROM event_judging_rounds WHERE id = $1::uuid`, roundCompID).Scan(&roundStatus)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM canvasflow_forms WHERE id = $1::uuid`, regFormCompID).Scan(&regFormActive)
	_ = pool.QueryRow(ctx, `SELECT is_active FROM canvasflow_forms WHERE id = $1::uuid`, fbFormCompID).Scan(&fbFormActive)
	_ = pool.QueryRow(ctx, `SELECT is_archived FROM chat_channels WHERE id = $1::uuid`, chCompID).Scan(&chArchived)
	if regStatus != "confirmed" || gateActive || roundStatus != "closed" || regFormActive || !fbFormActive || !chArchived {
		t.Fatalf("complete propagation mismatch: reg=%s gate=%v round=%s regForm=%v fbForm=%v chArchived=%v", regStatus, gateActive, roundStatus, regFormActive, fbFormActive, chArchived)
	}
	// Public leaderboard stays readable for completed event.
	if _, err := judgingRepo.GetRoundByPublicToken(ctx, "tok-complete-h15"); err != nil {
		t.Fatalf("expected public leaderboard to remain readable for completed event, got %v", err)
	}

	// Non-organisers see neither cancelled nor completed events.
	visible, _, _, err := eventsSvc.ListEvents(ctx, "h15-fest", partID, "part-h15@example.com", "", 50, 0)
	if err != nil {
		t.Fatalf("list events for participant: %v", err)
	}
	if len(visible) != 0 {
		t.Fatalf("expected 0 visible events for participant after cancel/complete, got %d", len(visible))
	}

	// Cancelled/completed events may still transition to archived by owner.
	stArch := events.StatusArchived
	archivedEv, err := eventsSvc.UpdateEvent(ctx, "h15-fest", "complete-me", ownerID, events.UpdateEventRequest{Status: &stArch})
	if err != nil || archivedEv.Status != events.StatusArchived {
		t.Fatalf("expected completed -> archived to succeed, got ev=%v err=%v", archivedEv, err)
	}
}
