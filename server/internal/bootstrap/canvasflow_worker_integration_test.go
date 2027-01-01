package bootstrap_test

import (
	"context"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/canvasflow"
)

func TestP2009_CanvasFlowFormFilteringAndSyncedIdempotency(t *testing.T) {
	dsn := startEphemeralPostgres(t)
	runAllMigrations(t, dsn)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := database.NewPoolWithOptions(ctx, dsn, database.PoolOptions{MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatalf("connect postgres pool: %v", err)
	}
	defer pool.Close()

	now := time.Now().UTC()
	past := now.Add(-1 * time.Hour)
	future := now.Add(24 * time.Hour)

	var ownerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'owner-p2009@example.com', 'Owner')
		RETURNING id::text
	`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	var festActiveID, festInactiveID, festExpiredID string
	for _, f := range []struct {
		slug string
		dst  *string
	}{
		{"cf-active-p2009", &festActiveID},
		{"cf-inactive-p2009", &festInactiveID},
		{"cf-expired-p2009", &festExpiredID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO fests (slug, name, owner_id, start_date, end_date)
			VALUES ($1, $1, $2::uuid, $3, $4)
			RETURNING id::text
		`, f.slug, ownerID, now, future).Scan(f.dst); err != nil {
			t.Fatalf("seed fest %s: %v", f.slug, err)
		}
	}

	var connID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO canvasflow_connections (
			scope, owner_user_id, canvasflow_user_id,
			access_token_enc, refresh_token_enc, expires_at, status
		)
		VALUES ('user', $1::uuid, 'cf-user-1', '\x01'::bytea, '\x02'::bytea, $2, 'active')
		RETURNING id::text
	`, ownerID, future).Scan(&connID); err != nil {
		t.Fatalf("seed connection: %v", err)
	}

	cfRepo := canvasflow.NewRepository(pool, nil)

	const remoteFormID = "rm-form-p2009"
	activeForm, err := cfRepo.CreateForm(ctx, canvasflow.Form{
		FestID:         festActiveID,
		ConnectionID:   connID,
		RemoteFormID:   remoteFormID,
		Title:          "Active Form",
		Purpose:        "registration",
		AccessMode:     canvasflow.AccessModeSignedIn,
		IsActive:       true,
		Deadline:       &future,
		AutoSyncAction: canvasflow.AutoSyncAddFestMember,
		CreatedBy:      &ownerID,
	})
	if err != nil {
		t.Fatalf("create active form: %v", err)
	}
	if _, err := cfRepo.CreateForm(ctx, canvasflow.Form{
		FestID:         festInactiveID,
		ConnectionID:   connID,
		RemoteFormID:   remoteFormID,
		Title:          "Inactive Form",
		Purpose:        "registration",
		AccessMode:     canvasflow.AccessModeSignedIn,
		IsActive:       false,
		AutoSyncAction: canvasflow.AutoSyncAddFestMember,
		CreatedBy:      &ownerID,
	}); err != nil {
		t.Fatalf("create inactive form: %v", err)
	}
	if _, err := cfRepo.CreateForm(ctx, canvasflow.Form{
		FestID:         festExpiredID,
		ConnectionID:   connID,
		RemoteFormID:   remoteFormID,
		Title:          "Expired Form",
		Purpose:        "registration",
		AccessMode:     canvasflow.AccessModeSignedIn,
		IsActive:       true,
		Deadline:       &past,
		AutoSyncAction: canvasflow.AutoSyncAddFestMember,
		CreatedBy:      &ownerID,
	}); err != nil {
		t.Fatalf("create expired form: %v", err)
	}

	t.Run("GetFormsByRemoteID excludes inactive and past-deadline forms", func(t *testing.T) {
		got, err := cfRepo.GetFormsByRemoteID(ctx, remoteFormID)
		if err != nil {
			t.Fatalf("GetFormsByRemoteID failed: %v", err)
		}
		if len(got) != 1 || got[0].ID != activeForm.ID {
			t.Fatalf("expected only active form %s, got %+v", activeForm.ID, got)
		}
	})

	t.Run("ListActiveFormsForReconcile excludes inactive and past-deadline forms", func(t *testing.T) {
		got, err := cfRepo.ListActiveFormsForReconcile(ctx)
		if err != nil {
			t.Fatalf("ListActiveFormsForReconcile failed: %v", err)
		}
		if len(got) != 1 || got[0].ID != activeForm.ID {
			t.Fatalf("expected only active form %s, got %+v", activeForm.ID, got)
		}
	})

	t.Run("UpsertResponse preserves synced status on conflict", func(t *testing.T) {
		rec, err := cfRepo.UpsertResponse(ctx, canvasflow.ResponseRecord{
			FormID:           activeForm.ID,
			FestID:           festActiveID,
			RemoteResponseID: "resp-1",
			AnswersJSON:      []byte(`[]`),
			FilesJSON:        []byte(`[]`),
			ShortlistStatus:  canvasflow.ShortlistPending,
			SyncStatus:       canvasflow.SyncStatusSkipped,
			SubmittedAt:      now,
		})
		if err != nil {
			t.Fatalf("initial UpsertResponse failed: %v", err)
		}
		if err := cfRepo.UpdateResponseSyncStatus(ctx, rec.ID, canvasflow.SyncStatusSynced, nil, &ownerID); err != nil {
			t.Fatalf("mark synced failed: %v", err)
		}

		// Re-upsert (simulating reconcile poll 5m later) must keep sync_status = synced.
		reup, err := cfRepo.UpsertResponse(ctx, canvasflow.ResponseRecord{
			FormID:           activeForm.ID,
			FestID:           festActiveID,
			RemoteResponseID: "resp-1",
			AnswersJSON:      []byte(`[]`),
			FilesJSON:        []byte(`[]`),
			ShortlistStatus:  canvasflow.ShortlistPending,
			SyncStatus:       canvasflow.SyncStatusSkipped,
			SubmittedAt:      now,
		})
		if err != nil {
			t.Fatalf("re-upsert failed: %v", err)
		}
		if reup.SyncStatus != canvasflow.SyncStatusSynced {
			t.Fatalf("expected sync_status to remain %q, got %q", canvasflow.SyncStatusSynced, reup.SyncStatus)
		}
	})
}
