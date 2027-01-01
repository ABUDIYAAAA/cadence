package bootstrap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/judging"
)

func TestP2006_CopyRubricRespectsLockAndExistingScorecards(t *testing.T) {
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

	var ownerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name)
		VALUES (gen_random_uuid(), 'owner-p2006@example.com', 'Owner')
		RETURNING id::text
	`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}

	var festID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO fests (slug, name, owner_id, start_date, end_date)
		VALUES ('fest-p2006', 'Fest P2006', $1::uuid, $2, $3)
		RETURNING id::text
	`, ownerID, now, now.Add(48*time.Hour)).Scan(&festID); err != nil {
		t.Fatalf("seed fest: %v", err)
	}

	var eventID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO events (fest_id, slug, name, status, visibility, participation_mode, start_time, end_time, created_by)
		VALUES ($1::uuid, 'evt-p2006', 'Event P2006', 'published', 'public', 'solo', $2, $3, $4::uuid)
		RETURNING id::text
	`, festID, now, now.Add(6*time.Hour), ownerID).Scan(&eventID); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	var sourceRoundID, lockedRoundID, scoredRoundID, emptyRoundID string
	for _, rd := range []struct {
		name   string
		order  int
		locked bool
		dst    *string
	}{
		{"Source Round", 1, false, &sourceRoundID},
		{"Locked Round", 2, true, &lockedRoundID},
		{"Scored Round", 3, false, &scoredRoundID},
		{"Empty Round", 4, false, &emptyRoundID},
	} {
		if err := pool.QueryRow(ctx, `
			INSERT INTO event_judging_rounds (fest_id, event_id, name, round_order, status, scores_locked, created_by)
			VALUES ($1::uuid, $2::uuid, $3, $4, 'active', $5, $6::uuid)
			RETURNING id::text
		`, festID, eventID, rd.name, rd.order, rd.locked, ownerID).Scan(rd.dst); err != nil {
			t.Fatalf("seed round %s: %v", rd.name, err)
		}
	}

	festsRepo := fests.NewRepository(pool, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	judgingRepo := judging.NewRepository(pool)
	judgingSvc := judging.NewService(judgingRepo, festsSvc)

	// Seed source rubric on sourceRoundID.
	_, err = judgingRepo.UpsertRubric(ctx, judging.Rubric{
		FestID:         festID,
		EventID:        eventID,
		RoundID:        sourceRoundID,
		ScoringMode:    judging.ScoringModeWeighted,
		TargetMaxScore: 100,
		Criteria: []judging.RubricCriterion{
			{Name: "Impact", MaxScore: 50, Weight: 1, SortOrder: 1},
		},
		CreatedBy: &ownerID,
	})
	if err != nil {
		t.Fatalf("seed source rubric: %v", err)
	}

	// Seed a rubric + scorecard + criterion score on scoredRoundID.
	scoredRub, err := judgingRepo.UpsertRubric(ctx, judging.Rubric{
		FestID:         festID,
		EventID:        eventID,
		RoundID:        scoredRoundID,
		ScoringMode:    judging.ScoringModeWeighted,
		TargetMaxScore: 100,
		Criteria: []judging.RubricCriterion{
			{Name: "Execution", MaxScore: 100, Weight: 1, SortOrder: 1},
		},
		CreatedBy: &ownerID,
	})
	if err != nil {
		t.Fatalf("seed scored rubric: %v", err)
	}

	var panelID, entryID, scorecardID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Panel 1', $4::uuid)
		RETURNING id::text
	`, festID, eventID, scoredRoundID, ownerID).Scan(&panelID); err != nil {
		t.Fatalf("seed panel: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, user_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid)
		RETURNING id::text
	`, festID, eventID, scoredRoundID, panelID, ownerID).Scan(&entryID); err != nil {
		t.Fatalf("seed panel entry: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO judging_scorecards (fest_id, event_id, round_id, panel_id, panel_entry_id, judge_user_id, total_score, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid, 85, 'submitted')
		RETURNING id::text
	`, festID, eventID, scoredRoundID, panelID, entryID, ownerID).Scan(&scorecardID); err != nil {
		t.Fatalf("seed scorecard: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO judging_criterion_scores (scorecard_id, criterion_id, raw_value, effective_value)
		VALUES ($1::uuid, $2::uuid, 85, 85)
	`, scorecardID, scoredRub.Criteria[0].ID); err != nil {
		t.Fatalf("seed criterion score: %v", err)
	}

	t.Run("rejects copying rubric into locked round", func(t *testing.T) {
		_, err := judgingSvc.CopyRubricFromRound(ctx, "fest-p2006", "evt-p2006", lockedRoundID, sourceRoundID, ownerID)
		if !errors.Is(err, judging.ErrScoresLocked) {
			t.Fatalf("expected ErrScoresLocked for locked target round, got %v", err)
		}
	})

	t.Run("blocks destructive rubric overwrite when scorecards exist", func(t *testing.T) {
		_, err := judgingSvc.CopyRubricFromRound(ctx, "fest-p2006", "evt-p2006", scoredRoundID, sourceRoundID, ownerID)
		if !errors.Is(err, judging.ErrScoresLocked) {
			t.Fatalf("expected ErrScoresLocked for scored target round, got %v", err)
		}

		var count int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM judging_criterion_scores WHERE scorecard_id = $1::uuid`, scorecardID).Scan(&count); err != nil {
			t.Fatalf("count criterion scores: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected criterion score to remain intact (count=1), got %d", count)
		}
	})

	t.Run("allows copying rubric into unlocked empty round", func(t *testing.T) {
		copied, err := judgingSvc.CopyRubricFromRound(ctx, "fest-p2006", "evt-p2006", emptyRoundID, sourceRoundID, ownerID)
		if err != nil {
			t.Fatalf("expected copy to empty round to succeed, got %v", err)
		}
		if len(copied.Criteria) != 1 || copied.Criteria[0].Name != "Impact" {
			t.Fatalf("unexpected copied criteria: %+v", copied.Criteria)
		}
	})
}
