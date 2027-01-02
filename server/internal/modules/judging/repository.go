package judging

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ExternalSeamReaders injects authoritative read adapters owned by fests, events, and canvasflow
// so judging never executes raw SQL against tables owned by other modules.
type ExternalSeamReaders struct {
	IsFestJudge              func(ctx context.Context, festID, userID string) (bool, error)
	ListFestJudges           func(ctx context.Context, festID string) ([]FestJudgeMember, error)
	ListEligibleEntries      func(ctx context.Context, ev *EventInfo) ([]EligibleEntry, error)
	ListTeamMembersMap       func(ctx context.Context, eventID string) (map[string][]TeamMemberContact, error)
	ListUserTeamIDsInEvent   func(ctx context.Context, eventID, userID string) (map[string]bool, error)
	FormBelongsToFest        func(ctx context.Context, festID, formID string) (bool, error)
	FormBelongsToEvent       func(ctx context.Context, festID, eventID, formID string) (bool, error)
	ListFormResponses        func(ctx context.Context, festID, formID string, onlyShortlisted bool) ([]FormResponseSnapshot, error)
	ListSubmittedSubjectKeys func(ctx context.Context, festID, formID string) (map[string]bool, error)
}

type Repository struct {
	db      *pgxpool.Pool
	readers ExternalSeamReaders
	auditor pkgAudit.Recorder
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) WithAuditor(rec pkgAudit.Recorder) *Repository {
	r.auditor = rec
	return r
}

func (r *Repository) recordAuditTx(ctx context.Context, tx pgx.Tx, festID, actorID string, action pkgAudit.Action, targetType pkgAudit.TargetType, targetID, desc string, meta pkgAudit.JudgingMetadata) error {
	if r.auditor == nil {
		return nil
	}
	ev, err := pkgAudit.NewEvent(action, targetType, targetID, desc, meta)
	if err != nil {
		return err
	}
	if festID != "" {
		ev.FestID = &festID
	}
	if actorID != "" {
		ev.Actor.ID = &actorID
	}
	return r.auditor.RecordTx(ctx, tx, ev)
}

func (r *Repository) WithExternalReaders(readers ExternalSeamReaders) *Repository {
	r.readers = readers
	return r
}

// --- Event & Judge Lookups ---

func (r *Repository) GetEventBySlug(ctx context.Context, festID, eventSlug string) (*EventInfo, error) {
	var ev EventInfo
	err := r.db.QueryRow(ctx, `
		SELECT id::text, fest_id::text, slug, name, participation_mode
		FROM events
		WHERE fest_id = $1::uuid AND slug = $2
	`, festID, fests.NormalizeSlug(eventSlug)).Scan(
		&ev.ID, &ev.FestID, &ev.Slug, &ev.Name, &ev.ParticipationMode,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEventNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lookup event by slug: %w", err)
	}
	return &ev, nil
}

// IsFestJudge reports whether userID is a fest member holding the `judge` system role.
func (r *Repository) IsFestJudge(ctx context.Context, festID, userID string) (bool, error) {
	if r.readers.IsFestJudge != nil {
		return r.readers.IsFestJudge(ctx, festID, userID)
	}
	return false, errors.New("judging: IsFestJudge seam reader not wired")
}

func (r *Repository) ListFestJudges(ctx context.Context, festID string) ([]FestJudgeMember, error) {
	if r.readers.ListFestJudges != nil {
		return r.readers.ListFestJudges(ctx, festID)
	}
	return nil, errors.New("judging: ListFestJudges seam reader not wired")
}

func (r *Repository) ListJudgePanels(ctx context.Context, festID, userID string) ([]JudgeAssignedPanel, error) {
	rows, err := r.db.Query(ctx, `
		SELECT e.id::text, e.slug, e.name,
		       rd.track_id::text, COALESCE(tr.name, ''),
		       rd.id::text, rd.name, rd.round_type, rd.status,
		       p.id::text, p.name, p.venue,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.panel_id = p.id) AS entry_count
		FROM judging_panel_judges pj
		JOIN judging_panels p ON p.id = pj.panel_id
		JOIN event_judging_rounds rd ON rd.id = p.round_id
		JOIN events e ON e.id = p.event_id
		LEFT JOIN event_tracks tr ON tr.id = rd.track_id
		WHERE p.fest_id = $1::uuid
		  AND pj.user_id = $2::uuid
		  AND rd.status <> 'draft'
		ORDER BY e.name ASC, rd.round_order ASC, p.sort_order ASC, p.name ASC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list judge panels: %w", err)
	}
	defer rows.Close()

	out := make([]JudgeAssignedPanel, 0)
	for rows.Next() {
		var item JudgeAssignedPanel
		if err := rows.Scan(
			&item.EventID, &item.EventSlug, &item.EventName,
			&item.TrackID, &item.TrackName,
			&item.RoundID, &item.RoundName, &item.RoundType, &item.RoundStatus,
			&item.PanelID, &item.PanelName, &item.Venue,
			&item.EntryCount,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (r *Repository) IsJudgeOnPanel(ctx context.Context, panelID, userID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM judging_panel_judges WHERE panel_id = $1::uuid AND user_id = $2::uuid
		)
	`, panelID, userID).Scan(&ok)
	return ok, err
}

// --- Eligible Confirmed Event Entries ---

func (r *Repository) ListEligibleEntries(ctx context.Context, ev *EventInfo) ([]EligibleEntry, error) {
	if r.readers.ListEligibleEntries != nil {
		return r.readers.ListEligibleEntries(ctx, ev)
	}
	return nil, errors.New("judging: ListEligibleEntries seam reader not wired")
}

// --- Tracks ---

func (r *Repository) ListTracks(ctx context.Context, eventID string) ([]Track, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id::text, t.fest_id::text, t.event_id::text, t.name, t.description, t.waiting_room, t.sort_order,
		       (SELECT COUNT(*) FROM event_track_entries te WHERE te.track_id = t.id) AS entry_count,
		       t.created_by::text, t.created_at, t.updated_at
		FROM event_tracks t
		WHERE t.event_id = $1::uuid
		ORDER BY t.sort_order ASC, t.created_at ASC
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("list tracks: %w", err)
	}
	defer rows.Close()

	out := make([]Track, 0)
	for rows.Next() {
		var tr Track
		if err := rows.Scan(
			&tr.ID, &tr.FestID, &tr.EventID, &tr.Name, &tr.Description, &tr.WaitingRoom, &tr.SortOrder,
			&tr.EntryCount, &tr.CreatedBy, &tr.CreatedAt, &tr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, tr)
	}
	return out, rows.Err()
}

func (r *Repository) GetTrackByID(ctx context.Context, eventID, trackID string) (*Track, error) {
	var tr Track
	err := r.db.QueryRow(ctx, `
		SELECT t.id::text, t.fest_id::text, t.event_id::text, t.name, t.description, t.waiting_room, t.sort_order,
		       (SELECT COUNT(*) FROM event_track_entries te WHERE te.track_id = t.id) AS entry_count,
		       t.created_by::text, t.created_at, t.updated_at
		FROM event_tracks t
		WHERE t.event_id = $1::uuid AND t.id = $2::uuid
	`, eventID, trackID).Scan(
		&tr.ID, &tr.FestID, &tr.EventID, &tr.Name, &tr.Description, &tr.WaitingRoom, &tr.SortOrder,
		&tr.EntryCount, &tr.CreatedBy, &tr.CreatedAt, &tr.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTrackNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get track: %w", err)
	}
	return &tr, nil
}

func (r *Repository) CreateTrack(ctx context.Context, tr Track) (*Track, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO event_tracks (fest_id, event_id, name, description, waiting_room, sort_order, created_by)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::uuid)
		RETURNING id::text
	`, tr.FestID, tr.EventID, tr.Name, tr.Description, tr.WaitingRoom, tr.SortOrder, tr.CreatedBy).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateTrackName
		}
		return nil, fmt.Errorf("create track: %w", err)
	}
	return r.GetTrackByID(ctx, tr.EventID, id)
}

func (r *Repository) UpdateTrack(ctx context.Context, tr Track) (*Track, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE event_tracks
		SET name = $3, description = $4, waiting_room = $5, sort_order = $6, updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, tr.EventID, tr.ID, tr.Name, tr.Description, tr.WaitingRoom, tr.SortOrder)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateTrackName
		}
		return nil, fmt.Errorf("update track: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrTrackNotFound
	}
	return r.GetTrackByID(ctx, tr.EventID, tr.ID)
}

func (r *Repository) DeleteTrack(ctx context.Context, eventID, trackID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM event_tracks
		WHERE event_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, eventID, trackID).Scan(&exists); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTrackNotFound
		}
		return fmt.Errorf("lock track for delete: %w", err)
	}

	var hasLockedRound bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM event_judging_rounds rd
			WHERE rd.track_id = $1::uuid
			  AND (
			      rd.scores_locked = TRUE
			      OR EXISTS (
			          SELECT 1 FROM judging_panel_entries pe
			          WHERE pe.round_id = rd.id AND pe.scores_locked = TRUE
			      )
			  )
		)
	`, trackID).Scan(&hasLockedRound); err != nil {
		return fmt.Errorf("check locked rounds for track delete: %w", err)
	}
	if hasLockedRound {
		return ErrScoresLocked
	}

	if _, err := tx.Exec(ctx, `DELETE FROM event_tracks WHERE event_id = $1::uuid AND id = $2::uuid`, eventID, trackID); err != nil {
		return fmt.Errorf("delete track: %w", err)
	}
	return tx.Commit(ctx)
}

func (r *Repository) ListTrackEntries(ctx context.Context, eventID, trackID string) ([]TrackEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT te.id::text, te.track_id::text, tr.name,
		       te.team_id::text, COALESCE(t.name, ''),
		       te.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       te.assigned_via, te.assigned_by::text, te.created_at, te.updated_at
		FROM event_track_entries te
		JOIN event_tracks tr ON tr.id = te.track_id
		LEFT JOIN event_teams t ON t.id = te.team_id
		LEFT JOIN users u ON u.id = te.user_id
		WHERE te.event_id = $1::uuid AND te.track_id = $2::uuid
		ORDER BY COALESCE(t.name, u.name, u.email) ASC
	`, eventID, trackID)
	if err != nil {
		return nil, fmt.Errorf("list track entries: %w", err)
	}
	defer rows.Close()

	out := make([]TrackEntry, 0)
	for rows.Next() {
		var item TrackEntry
		if err := rows.Scan(
			&item.ID, &item.TrackID, &item.TrackName,
			&item.TeamID, &item.TeamName,
			&item.UserID, &item.UserName, &item.UserEmail,
			&item.AssignedVia, &item.AssignedBy, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetEventTrackEntryMap returns a map of subject.Key() -> current track_id for all assigned entries in the event.
func (r *Repository) GetEventTrackEntryMap(ctx context.Context, eventID string) (map[string]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT track_id::text, team_id::text, user_id::text
		FROM event_track_entries
		WHERE event_id = $1::uuid
	`, eventID)
	if err != nil {
		return nil, fmt.Errorf("get event track entry map: %w", err)
	}
	defer rows.Close()

	m := make(map[string]string)
	for rows.Next() {
		var trackID string
		var teamID, userID *string
		if err := rows.Scan(&trackID, &teamID, &userID); err != nil {
			return nil, err
		}
		key := EntrySubject{TeamID: teamID, UserID: userID}.Key()
		if key != "" {
			m[key] = trackID
		}
	}
	return m, rows.Err()
}

// UpsertTrackEntry assigns or moves a single entry to trackID (1:1 per event).
func (r *Repository) UpsertTrackEntry(ctx context.Context, festID, eventID, trackID string, subj EntrySubject, via, actorID string) error {
	if subj.TeamID != nil && *subj.TeamID != "" {
		_, err := r.db.Exec(ctx, `
			INSERT INTO event_track_entries (fest_id, event_id, track_id, team_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid)
			ON CONFLICT (event_id, team_id) WHERE team_id IS NOT NULL
			DO UPDATE SET track_id = EXCLUDED.track_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
		`, festID, eventID, trackID, *subj.TeamID, via, actorID)
		return err
	}
	if subj.UserID != nil && *subj.UserID != "" {
		_, err := r.db.Exec(ctx, `
			INSERT INTO event_track_entries (fest_id, event_id, track_id, user_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::uuid)
			ON CONFLICT (event_id, user_id) WHERE user_id IS NOT NULL
			DO UPDATE SET track_id = EXCLUDED.track_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
		`, festID, eventID, trackID, *subj.UserID, via, actorID)
		return err
	}
	return ErrInvalidSubject
}

func (r *Repository) DeleteTrackEntry(ctx context.Context, eventID, trackID, entryID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM event_track_entries
		WHERE event_id = $1::uuid AND track_id = $2::uuid AND id = $3::uuid
	`, eventID, trackID, entryID)
	if err != nil {
		return fmt.Errorf("delete track entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEntryNotFound
	}
	return nil
}

// --- CanvasFlow Form Responses Lookup ---

// FormResponseSnapshot is the narrow CanvasFlow response record consumed by judging.
type FormResponseSnapshot struct {
	ID              string
	ExternalID      *string
	TeamID          *string
	UserID          *string
	ShortlistStatus string
	Answers         []FormAnswer
}

// FormAnswer is a single field answer returned by the CanvasFlow response seam.
type FormAnswer struct {
	FieldID string `json:"fieldId"`
	Status  string `json:"status"`
	Value   any    `json:"value"`
}

func (r *Repository) FormBelongsToEvent(ctx context.Context, festID, eventID, formID string) (bool, error) {
	if r.readers.FormBelongsToEvent != nil {
		return r.readers.FormBelongsToEvent(ctx, festID, eventID, formID)
	}
	return false, errors.New("judging: FormBelongsToEvent seam reader not wired")
}

func (r *Repository) FormBelongsToFest(ctx context.Context, festID, formID string) (bool, error) {
	if r.readers.FormBelongsToFest != nil {
		return r.readers.FormBelongsToFest(ctx, festID, formID)
	}
	return false, errors.New("judging: FormBelongsToFest seam reader not wired")
}

func (r *Repository) ListFormResponses(ctx context.Context, festID, formID string, onlyShortlisted bool) ([]FormResponseSnapshot, error) {
	if r.readers.ListFormResponses != nil {
		return r.readers.ListFormResponses(ctx, festID, formID, onlyShortlisted)
	}
	return nil, errors.New("judging: ListFormResponses seam reader not wired")
}

// ListSubmittedSubjectKeys returns the set of subject keys ("team:<id>" / "user:<id>") that have
// submitted a response to the given CanvasFlow form.
func (r *Repository) ListSubmittedSubjectKeys(ctx context.Context, festID, formID string) (map[string]bool, error) {
	if r.readers.ListSubmittedSubjectKeys != nil {
		return r.readers.ListSubmittedSubjectKeys(ctx, festID, formID)
	}
	return nil, errors.New("judging: ListSubmittedSubjectKeys seam reader not wired")
}

// --- Rounds ---

func (r *Repository) ListRounds(ctx context.Context, eventID string, trackID *string) ([]Round, error) {
	q := `
		SELECT rd.id::text, rd.fest_id::text, rd.event_id::text,
		       rd.track_id::text, COALESCE(tr.name, ''), COALESCE(tr.waiting_room, ''),
		       rd.form_id::text, COALESCE(cf.title, ''),
		       rd.previous_round_id::text,
		       rd.name, rd.description, rd.round_type, rd.round_order, rd.status,
		       rd.start_time, rd.end_time, rd.submission_deadline,
		       rd.expected_minutes_per_team, rd.on_call_count, rd.waiting_room,
		       rd.lineup_published, rd.leaderboard_visibility, rd.leaderboard_live,
		       rd.ranking_metric, rd.tie_breaker_mode, rd.public_leaderboard_token,
		       rd.scores_locked, rd.scores_locked_by::text, rd.scores_locked_at,
		       (SELECT COUNT(*) FROM judging_panels p WHERE p.round_id = rd.id) AS panel_count,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.round_id = rd.id) AS assigned_entry_count,
		       rd.created_by::text, rd.created_at, rd.updated_at
		FROM event_judging_rounds rd
		LEFT JOIN event_tracks tr ON tr.id = rd.track_id
		LEFT JOIN canvasflow_forms cf ON cf.id = rd.form_id
		WHERE rd.event_id = $1::uuid
	`
	args := []any{eventID}
	if trackID != nil && strings.TrimSpace(*trackID) != "" {
		q += ` AND rd.track_id = $2::uuid`
		args = append(args, strings.TrimSpace(*trackID))
	}
	q += ` ORDER BY rd.round_order ASC, rd.created_at ASC`

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list rounds: %w", err)
	}
	defer rows.Close()

	out := make([]Round, 0)
	for rows.Next() {
		var rd Round
		if err := rows.Scan(
			&rd.ID, &rd.FestID, &rd.EventID,
			&rd.TrackID, &rd.TrackName, &rd.TrackWaitingRoom,
			&rd.FormID, &rd.FormTitle,
			&rd.PreviousRoundID,
			&rd.Name, &rd.Description, &rd.RoundType, &rd.RoundOrder, &rd.Status,
			&rd.StartTime, &rd.EndTime, &rd.SubmissionDeadline,
			&rd.ExpectedMinutesPerTeam, &rd.OnCallCount, &rd.WaitingRoom,
			&rd.LineupPublished, &rd.LeaderboardVisibility, &rd.LeaderboardLive,
			&rd.RankingMetric, &rd.TieBreakerMode, &rd.PublicLeaderboardToken,
			&rd.ScoresLocked, &rd.ScoresLockedBy, &rd.ScoresLockedAt,
			&rd.PanelCount, &rd.AssignedEntryCount,
			&rd.CreatedBy, &rd.CreatedAt, &rd.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, rd)
	}
	return out, rows.Err()
}

func (r *Repository) GetRoundByID(ctx context.Context, eventID, roundID string) (*Round, error) {
	var rd Round
	err := r.db.QueryRow(ctx, `
		SELECT rd.id::text, rd.fest_id::text, rd.event_id::text,
		       rd.track_id::text, COALESCE(tr.name, ''), COALESCE(tr.waiting_room, ''),
		       rd.form_id::text, COALESCE(cf.title, ''),
		       rd.previous_round_id::text,
		       rd.name, rd.description, rd.round_type, rd.round_order, rd.status,
		       rd.start_time, rd.end_time, rd.submission_deadline,
		       rd.expected_minutes_per_team, rd.on_call_count, rd.waiting_room,
		       rd.lineup_published, rd.leaderboard_visibility, rd.leaderboard_live,
		       rd.ranking_metric, rd.tie_breaker_mode, rd.public_leaderboard_token,
		       rd.scores_locked, rd.scores_locked_by::text, rd.scores_locked_at,
		       (SELECT COUNT(*) FROM judging_panels p WHERE p.round_id = rd.id) AS panel_count,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.round_id = rd.id) AS assigned_entry_count,
		       rd.created_by::text, rd.created_at, rd.updated_at
		FROM event_judging_rounds rd
		LEFT JOIN event_tracks tr ON tr.id = rd.track_id
		LEFT JOIN canvasflow_forms cf ON cf.id = rd.form_id
		WHERE rd.event_id = $1::uuid AND rd.id = $2::uuid
	`, eventID, roundID).Scan(
		&rd.ID, &rd.FestID, &rd.EventID,
		&rd.TrackID, &rd.TrackName, &rd.TrackWaitingRoom,
		&rd.FormID, &rd.FormTitle,
		&rd.PreviousRoundID,
		&rd.Name, &rd.Description, &rd.RoundType, &rd.RoundOrder, &rd.Status,
		&rd.StartTime, &rd.EndTime, &rd.SubmissionDeadline,
		&rd.ExpectedMinutesPerTeam, &rd.OnCallCount, &rd.WaitingRoom,
		&rd.LineupPublished, &rd.LeaderboardVisibility, &rd.LeaderboardLive,
		&rd.RankingMetric, &rd.TieBreakerMode, &rd.PublicLeaderboardToken,
		&rd.ScoresLocked, &rd.ScoresLockedBy, &rd.ScoresLockedAt,
		&rd.PanelCount, &rd.AssignedEntryCount,
		&rd.CreatedBy, &rd.CreatedAt, &rd.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrRoundNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get round: %w", err)
	}
	return &rd, nil
}

func (r *Repository) CreateRound(ctx context.Context, rd Round) (*Round, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO event_judging_rounds (
			fest_id, event_id, track_id, form_id, previous_round_id,
			name, description, round_type, round_order, status,
			start_time, end_time, submission_deadline,
			expected_minutes_per_team, on_call_count, waiting_room,
			lineup_published, leaderboard_visibility, leaderboard_live,
			ranking_metric, tie_breaker_mode, created_by
		)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22::uuid)
		RETURNING id::text
	`, rd.FestID, rd.EventID, rd.TrackID, rd.FormID, rd.PreviousRoundID,
		rd.Name, rd.Description, rd.RoundType, rd.RoundOrder, rd.Status,
		rd.StartTime, rd.EndTime, rd.SubmissionDeadline,
		rd.ExpectedMinutesPerTeam, rd.OnCallCount, rd.WaitingRoom,
		rd.LineupPublished, rd.LeaderboardVisibility, rd.LeaderboardLive,
		rd.RankingMetric, rd.TieBreakerMode, rd.CreatedBy,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("create round: %w", err)
	}
	return r.GetRoundByID(ctx, rd.EventID, id)
}

func (r *Repository) UpdateRound(ctx context.Context, rd Round) (*Round, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE event_judging_rounds
		SET track_id = $3::uuid, form_id = $4::uuid, previous_round_id = $5::uuid,
		    name = $6, description = $7, round_type = $8, round_order = $9, status = $10,
		    start_time = $11, end_time = $12, submission_deadline = $13,
		    expected_minutes_per_team = $14, on_call_count = $15, waiting_room = $16,
		    lineup_published = $17, leaderboard_visibility = $18, leaderboard_live = $19,
		    ranking_metric = $20, tie_breaker_mode = $21, updated_at = CURRENT_TIMESTAMP
		WHERE event_id = $1::uuid AND id = $2::uuid
	`, rd.EventID, rd.ID, rd.TrackID, rd.FormID, rd.PreviousRoundID,
		rd.Name, rd.Description, rd.RoundType, rd.RoundOrder, rd.Status,
		rd.StartTime, rd.EndTime, rd.SubmissionDeadline,
		rd.ExpectedMinutesPerTeam, rd.OnCallCount, rd.WaitingRoom,
		rd.LineupPublished, rd.LeaderboardVisibility, rd.LeaderboardLive,
		rd.RankingMetric, rd.TieBreakerMode,
	)
	if err != nil {
		return nil, fmt.Errorf("update round: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrRoundNotFound
	}
	return r.GetRoundByID(ctx, rd.EventID, rd.ID)
}

func (r *Repository) DeleteRound(ctx context.Context, eventID, roundID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE event_id = $1::uuid AND id = $2::uuid
		FOR UPDATE
	`, eventID, roundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoundNotFound
		}
		return fmt.Errorf("lock round for delete: %w", err)
	}
	if roundLocked {
		return ErrScoresLocked
	}

	var hasLockedOrScored bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM judging_panel_entries WHERE round_id = $1::uuid AND scores_locked = TRUE
		) OR EXISTS (
			SELECT 1 FROM judging_scorecards WHERE round_id = $1::uuid
		)
	`, roundID).Scan(&hasLockedOrScored); err != nil {
		return fmt.Errorf("check round lock/scorecards for delete: %w", err)
	}
	if hasLockedOrScored {
		return ErrScoresLocked
	}

	if _, err := tx.Exec(ctx, `DELETE FROM event_judging_rounds WHERE event_id = $1::uuid AND id = $2::uuid`, eventID, roundID); err != nil {
		return fmt.Errorf("delete round: %w", err)
	}
	return tx.Commit(ctx)
}

// --- Panels & Judges ---

func (r *Repository) ListPanels(ctx context.Context, roundID string) ([]Panel, error) {
	rows, err := r.db.Query(ctx, `
		SELECT p.id::text, p.fest_id::text, p.event_id::text, p.round_id::text,
		       p.name, p.venue, p.description, p.sort_order,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.panel_id = p.id) AS entry_count,
		       p.created_by::text, p.created_at, p.updated_at
		FROM judging_panels p
		WHERE p.round_id = $1::uuid
		ORDER BY p.sort_order ASC, p.created_at ASC
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("list panels: %w", err)
	}
	defer rows.Close()

	panels := make([]Panel, 0)
	byID := make(map[string]int)
	for rows.Next() {
		var p Panel
		p.Judges = []PanelJudge{}
		if err := rows.Scan(
			&p.ID, &p.FestID, &p.EventID, &p.RoundID,
			&p.Name, &p.Venue, &p.Description, &p.SortOrder,
			&p.EntryCount, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
		); err != nil {
			return nil, err
		}
		byID[p.ID] = len(panels)
		panels = append(panels, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(panels) == 0 {
		return panels, nil
	}

	jRows, err := r.db.Query(ctx, `
		SELECT pj.panel_id::text, pj.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       pj.assigned_by::text, pj.created_at
		FROM judging_panel_judges pj
		JOIN judging_panels p ON p.id = pj.panel_id
		JOIN users u ON u.id = pj.user_id
		WHERE p.round_id = $1::uuid
		ORDER BY pj.created_at ASC
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("list panel judges: %w", err)
	}
	defer jRows.Close()

	for jRows.Next() {
		var pid string
		var j PanelJudge
		if err := jRows.Scan(&pid, &j.UserID, &j.Name, &j.Email, &j.AssignedBy, &j.AssignedAt); err != nil {
			return nil, err
		}
		if idx, ok := byID[pid]; ok {
			panels[idx].Judges = append(panels[idx].Judges, j)
		}
	}
	return panels, jRows.Err()
}

func (r *Repository) GetPanelByID(ctx context.Context, roundID, panelID string) (*Panel, error) {
	var p Panel
	p.Judges = []PanelJudge{}
	err := r.db.QueryRow(ctx, `
		SELECT p.id::text, p.fest_id::text, p.event_id::text, p.round_id::text,
		       p.name, p.venue, p.description, p.sort_order,
		       (SELECT COUNT(*) FROM judging_panel_entries pe WHERE pe.panel_id = p.id) AS entry_count,
		       p.created_by::text, p.created_at, p.updated_at
		FROM judging_panels p
		WHERE p.round_id = $1::uuid AND p.id = $2::uuid
	`, roundID, panelID).Scan(
		&p.ID, &p.FestID, &p.EventID, &p.RoundID,
		&p.Name, &p.Venue, &p.Description, &p.SortOrder,
		&p.EntryCount, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrPanelNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get panel: %w", err)
	}

	jRows, err := r.db.Query(ctx, `
		SELECT pj.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       pj.assigned_by::text, pj.created_at
		FROM judging_panel_judges pj
		JOIN users u ON u.id = pj.user_id
		WHERE pj.panel_id = $1::uuid
		ORDER BY pj.created_at ASC
	`, p.ID)
	if err != nil {
		return nil, fmt.Errorf("list panel judges: %w", err)
	}
	defer jRows.Close()
	for jRows.Next() {
		var j PanelJudge
		if err := jRows.Scan(&j.UserID, &j.Name, &j.Email, &j.AssignedBy, &j.AssignedAt); err != nil {
			return nil, err
		}
		p.Judges = append(p.Judges, j)
	}
	return &p, jRows.Err()
}

func (r *Repository) CreatePanel(ctx context.Context, p Panel) (*Panel, error) {
	var id string
	err := r.db.QueryRow(ctx, `
		INSERT INTO judging_panels (fest_id, event_id, round_id, name, venue, description, sort_order, created_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::uuid)
		RETURNING id::text
	`, p.FestID, p.EventID, p.RoundID, p.Name, p.Venue, p.Description, p.SortOrder, p.CreatedBy).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicatePanelName
		}
		return nil, fmt.Errorf("create panel: %w", err)
	}
	return r.GetPanelByID(ctx, p.RoundID, id)
}

func (r *Repository) UpdatePanel(ctx context.Context, p Panel) (*Panel, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE judging_panels
		SET name = $3, venue = $4, description = $5, sort_order = $6, updated_at = CURRENT_TIMESTAMP
		WHERE round_id = $1::uuid AND id = $2::uuid
	`, p.RoundID, p.ID, p.Name, p.Venue, p.Description, p.SortOrder)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicatePanelName
		}
		return nil, fmt.Errorf("update panel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil, ErrPanelNotFound
	}
	return r.GetPanelByID(ctx, p.RoundID, p.ID)
}

func (r *Repository) DeletePanel(ctx context.Context, roundID, panelID string) error {
	tag, err := r.db.Exec(ctx, `DELETE FROM judging_panels WHERE round_id = $1::uuid AND id = $2::uuid`, roundID, panelID)
	if err != nil {
		return fmt.Errorf("delete panel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrPanelNotFound
	}
	return nil
}

func (r *Repository) AddPanelJudges(ctx context.Context, panelID string, userIDs []string, actorID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, uid := range userIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO judging_panel_judges (panel_id, user_id, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid)
			ON CONFLICT (panel_id, user_id) DO NOTHING
		`, panelID, uid, actorID); err != nil {
			return fmt.Errorf("add panel judge: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) RemovePanelJudge(ctx context.Context, panelID, userID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM judging_panel_judges WHERE panel_id = $1::uuid AND user_id = $2::uuid
	`, panelID, userID)
	if err != nil {
		return fmt.Errorf("remove panel judge: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEntryNotFound
	}
	return nil
}

// CopyPanelsFromRound duplicates panels and their assigned judges from sourceRoundID into targetRoundID.
func (r *Repository) CopyPanelsFromRound(ctx context.Context, festID, eventID, sourceRoundID, targetRoundID, actorID string) ([]Panel, error) {
	sourcePanels, err := r.ListPanels(ctx, sourceRoundID)
	if err != nil {
		return nil, err
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, sp := range sourcePanels {
		var newPanelID string
		err := tx.QueryRow(ctx, `
			INSERT INTO judging_panels (fest_id, event_id, round_id, name, venue, description, sort_order, created_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8::uuid)
			ON CONFLICT (round_id, LOWER(name))
			DO UPDATE SET venue = EXCLUDED.venue, description = EXCLUDED.description,
			              sort_order = EXCLUDED.sort_order, updated_at = CURRENT_TIMESTAMP
			RETURNING id::text
		`, festID, eventID, targetRoundID, sp.Name, sp.Venue, sp.Description, sp.SortOrder, actorID).Scan(&newPanelID)
		if err != nil {
			return nil, fmt.Errorf("copy panel %q: %w", sp.Name, err)
		}
		for _, j := range sp.Judges {
			if _, err := tx.Exec(ctx, `
				INSERT INTO judging_panel_judges (panel_id, user_id, assigned_by)
				VALUES ($1::uuid, $2::uuid, $3::uuid)
				ON CONFLICT (panel_id, user_id) DO NOTHING
			`, newPanelID, j.UserID, actorID); err != nil {
				return nil, fmt.Errorf("copy panel judge: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return r.ListPanels(ctx, targetRoundID)
}

// --- Panel Entries & Distribution ---

func (r *Repository) ListPanelEntries(ctx context.Context, roundID, panelID string) ([]PanelEntry, error) {
	rows, err := r.db.Query(ctx, `
		SELECT pe.id::text, pe.round_id::text, pe.panel_id::text, p.name,
		       pe.team_id::text, COALESCE(t.name, ''),
		       pe.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, ''),
		       pe.queue_position, pe.queue_status, pe.started_at, pe.completed_at,
		       pe.scores_locked, pe.scores_locked_reason, pe.scores_locked_by::text, pe.scores_locked_at,
		       pe.assigned_via, pe.assigned_by::text, pe.created_at, pe.updated_at
		FROM judging_panel_entries pe
		JOIN judging_panels p ON p.id = pe.panel_id
		LEFT JOIN event_teams t ON t.id = pe.team_id
		LEFT JOIN users u ON u.id = pe.user_id
		WHERE pe.round_id = $1::uuid AND pe.panel_id = $2::uuid
		ORDER BY pe.queue_position ASC, pe.created_at ASC
	`, roundID, panelID)
	if err != nil {
		return nil, fmt.Errorf("list panel entries: %w", err)
	}
	defer rows.Close()

	out := make([]PanelEntry, 0)
	for rows.Next() {
		var item PanelEntry
		if err := rows.Scan(
			&item.ID, &item.RoundID, &item.PanelID, &item.PanelName,
			&item.TeamID, &item.TeamName,
			&item.UserID, &item.UserName, &item.UserEmail,
			&item.QueuePosition, &item.QueueStatus, &item.StartedAt, &item.CompletedAt,
			&item.ScoresLocked, &item.ScoresLockedReason, &item.ScoresLockedBy, &item.ScoresLockedAt,
			&item.AssignedVia, &item.AssignedBy, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// GetRoundPanelAssignments returns subject.Key() -> panel_id for all entries currently assigned in roundID.
func (r *Repository) GetRoundPanelAssignments(ctx context.Context, roundID string) (map[string]string, error) {
	rows, err := r.db.Query(ctx, `
		SELECT panel_id::text, team_id::text, user_id::text
		FROM judging_panel_entries
		WHERE round_id = $1::uuid
	`, roundID)
	if err != nil {
		return nil, fmt.Errorf("get round panel assignments: %w", err)
	}
	defer rows.Close()

	m := make(map[string]string)
	for rows.Next() {
		var panelID string
		var teamID, userID *string
		if err := rows.Scan(&panelID, &teamID, &userID); err != nil {
			return nil, err
		}
		key := EntrySubject{TeamID: teamID, UserID: userID}.Key()
		if key != "" {
			m[key] = panelID
		}
	}
	return m, rows.Err()
}

func (r *Repository) UpsertPanelEntries(ctx context.Context, festID, eventID, roundID, panelID string, subjects []EntrySubject, via, actorID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR SHARE
	`, roundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoundNotFound
		}
		return fmt.Errorf("lock round for panel entry upsert: %w", err)
	}
	if roundLocked {
		return ErrScoresLocked
	}

	for _, subj := range subjects {
		if err := upsertPanelEntryTx(ctx, tx, festID, eventID, roundID, panelID, subj, via, actorID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) DeletePanelEntry(ctx context.Context, roundID, panelID, entryID string) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR SHARE
	`, roundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoundNotFound
		}
		return fmt.Errorf("lock round for panel entry delete: %w", err)
	}
	if roundLocked {
		return ErrScoresLocked
	}

	var entryLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM judging_panel_entries
		WHERE round_id = $1::uuid AND panel_id = $2::uuid AND id = $3::uuid
		FOR UPDATE
	`, roundID, panelID, entryID).Scan(&entryLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEntryNotFound
		}
		return fmt.Errorf("lock panel entry for delete: %w", err)
	}
	if entryLocked {
		return ErrScoresLocked
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM judging_panel_entries
		WHERE round_id = $1::uuid AND panel_id = $2::uuid AND id = $3::uuid
	`, roundID, panelID, entryID); err != nil {
		return fmt.Errorf("delete panel entry: %w", err)
	}
	return tx.Commit(ctx)
}

// ApplyDistributionPlan writes a computed panel->subjects map inside one transaction (optionally clearing first).
func (r *Repository) ApplyDistributionPlan(
	ctx context.Context,
	festID, eventID, roundID string,
	reset bool,
	assignments map[string][]EntrySubject,
	actorID string,
) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var roundLocked bool
	if err := tx.QueryRow(ctx, `
		SELECT scores_locked FROM event_judging_rounds
		WHERE id = $1::uuid
		FOR UPDATE
	`, roundID).Scan(&roundLocked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRoundNotFound
		}
		return fmt.Errorf("lock round for distribution: %w", err)
	}
	if roundLocked {
		return ErrScoresLocked
	}

	if reset {
		var hasLockedOrScored bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM judging_panel_entries WHERE round_id = $1::uuid AND scores_locked = TRUE
			) OR EXISTS (
				SELECT 1 FROM judging_scorecards WHERE round_id = $1::uuid
			)
		`, roundID).Scan(&hasLockedOrScored); err != nil {
			return fmt.Errorf("check round lock/scorecards for reset: %w", err)
		}
		if hasLockedOrScored {
			return ErrScoresLocked
		}
		if _, err := tx.Exec(ctx, `DELETE FROM judging_panel_entries WHERE round_id = $1::uuid`, roundID); err != nil {
			return fmt.Errorf("clear round panel entries: %w", err)
		}
	}
	for panelID, subjects := range assignments {
		for _, subj := range subjects {
			if err := upsertPanelEntryTx(ctx, tx, festID, eventID, roundID, panelID, subj, AssignedViaAuto, actorID); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

func upsertPanelEntryTx(ctx context.Context, tx pgx.Tx, festID, eventID, roundID, panelID string, subj EntrySubject, via, actorID string) error {
	if subj.TeamID != nil && *subj.TeamID != "" {
		tag, err := tx.Exec(ctx, `
			INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, team_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7::uuid)
			ON CONFLICT (round_id, team_id) WHERE team_id IS NOT NULL
			DO UPDATE SET panel_id = EXCLUDED.panel_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
			WHERE judging_panel_entries.scores_locked = FALSE
		`, festID, eventID, roundID, panelID, *subj.TeamID, via, actorID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrScoresLocked
		}
		return nil
	}
	if subj.UserID != nil && *subj.UserID != "" {
		tag, err := tx.Exec(ctx, `
			INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, user_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7::uuid)
			ON CONFLICT (round_id, user_id) WHERE user_id IS NOT NULL
			DO UPDATE SET panel_id = EXCLUDED.panel_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
			WHERE judging_panel_entries.scores_locked = FALSE
		`, festID, eventID, roundID, panelID, *subj.UserID, via, actorID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrScoresLocked
		}
		return nil
	}
	return ErrInvalidSubject
}

// TimelineRoundRow is a narrow judging round projection for the fest-level unified timeline.
type TimelineRoundRow struct {
	ID          string
	EventID     string
	EventSlug   string
	EventName   string
	Title       string
	Description string
	Venue       string
	Venues      []string
	StartTime   time.Time
	EndTime     *time.Time
	Status      string
}

// ListRoundsForFestTimeline returns scheduled judging rounds (and their panel/waiting-room venues)
// scoped to festID. When !canReadAll, only rounds belonging to eventIDs OR non-draft rounds where
// judgeUserID is assigned to a panel are returned; panel venues are likewise restricted for judges.
func (r *Repository) ListRoundsForFestTimeline(
	ctx context.Context,
	festID string,
	canReadAll bool,
	eventIDs []string,
	judgeUserID string,
	from, to *time.Time,
) ([]TimelineRoundRow, error) {
	if !canReadAll && len(eventIDs) == 0 && judgeUserID == "" {
		return []TimelineRoundRow{}, nil
	}
	where := []string{
		"rd.fest_id = $1::uuid",
		"rd.start_time IS NOT NULL",
	}
	args := []any{festID}
	idx := 2

	panelFilter := "TRUE"
	if !canReadAll {
		var visClauses []string
		eventParam := ""
		judgeParam := ""
		if len(eventIDs) > 0 {
			eventParam = fmt.Sprintf("$%d::uuid[]", idx)
			args = append(args, eventIDs)
			idx++
			visClauses = append(visClauses, fmt.Sprintf("rd.event_id = ANY(%s)", eventParam))
		}
		if judgeUserID != "" {
			judgeParam = fmt.Sprintf("$%d::uuid", idx)
			args = append(args, judgeUserID)
			idx++
			visClauses = append(visClauses, fmt.Sprintf(
				"(rd.status <> 'draft' AND EXISTS (SELECT 1 FROM judging_panels jp JOIN judging_panel_judges jpj ON jpj.panel_id = jp.id WHERE jp.round_id = rd.id AND jpj.user_id = %s))",
				judgeParam,
			))
		}
		where = append(where, "("+strings.Join(visClauses, " OR ")+")")

		if eventParam != "" && judgeParam != "" {
			panelFilter = fmt.Sprintf("(rd.event_id = ANY(%s) OR EXISTS (SELECT 1 FROM judging_panel_judges jpj WHERE jpj.panel_id = p.id AND jpj.user_id = %s))", eventParam, judgeParam)
		} else if judgeParam != "" {
			panelFilter = fmt.Sprintf("EXISTS (SELECT 1 FROM judging_panel_judges jpj WHERE jpj.panel_id = p.id AND jpj.user_id = %s)", judgeParam)
		}
	}
	if from != nil {
		where = append(where, fmt.Sprintf("COALESCE(rd.end_time, rd.start_time) >= $%d", idx))
		args = append(args, *from)
		idx++
	}
	if to != nil {
		where = append(where, fmt.Sprintf("rd.start_time <= $%d", idx))
		args = append(args, *to)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT rd.id::text, rd.event_id::text, e.slug, e.name,
		       rd.name, COALESCE(rd.description, ''), COALESCE(rd.waiting_room, ''),
		       rd.start_time, rd.end_time, rd.status,
		       COALESCE(
		           (SELECT array_agg(DISTINCT NULLIF(TRIM(p.venue), ''))
		            FROM judging_panels p
		            WHERE p.round_id = rd.id AND NULLIF(TRIM(p.venue), '') IS NOT NULL AND %s),
		           ARRAY[]::text[]
		       ) AS panel_venues
		FROM event_judging_rounds rd
		JOIN events e ON e.id = rd.event_id
		WHERE %s
		ORDER BY rd.start_time ASC, rd.round_order ASC
	`, panelFilter, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list judging rounds for fest timeline: %w", err)
	}
	defer rows.Close()

	out := make([]TimelineRoundRow, 0)
	for rows.Next() {
		var row TimelineRoundRow
		var waitingRoom string
		var panelVenues []string
		if err := rows.Scan(
			&row.ID, &row.EventID, &row.EventSlug, &row.EventName,
			&row.Title, &row.Description, &waitingRoom,
			&row.StartTime, &row.EndTime, &row.Status, &panelVenues,
		); err != nil {
			return nil, fmt.Errorf("scan judging round for fest timeline: %w", err)
		}
		if strings.TrimSpace(waitingRoom) != "" {
			row.Venue = strings.TrimSpace(waitingRoom)
		} else if len(panelVenues) > 0 {
			row.Venue = strings.Join(panelVenues, ", ")
		}
		row.Venues = panelVenues
		out = append(out, row)
	}
	return out, rows.Err()
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
