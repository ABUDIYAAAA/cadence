package judging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"devclubxnst.com/cadence/internal/modules/fests"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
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
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM fest_members fm
			JOIN fest_member_groups mg ON mg.member_id = fm.id
			JOIN fest_permission_groups g ON g.id = mg.group_id
			WHERE fm.fest_id = $1::uuid
			  AND fm.user_id = $2::uuid
			  AND g.is_system = TRUE
			  AND g.name = $3
		)
	`, festID, userID, fests.SystemGroupJudge).Scan(&ok)
	return ok, err
}

func (r *Repository) ListFestJudges(ctx context.Context, festID string) ([]FestJudgeMember, error) {
	rows, err := r.db.Query(ctx, `
		SELECT fm.id::text, fm.user_id::text, COALESCE(NULLIF(fm.name, ''), u.name, ''), fm.email
		FROM fest_members fm
		JOIN fest_member_groups mg ON mg.member_id = fm.id
		JOIN fest_permission_groups g ON g.id = mg.group_id
		LEFT JOIN users u ON u.id = fm.user_id
		WHERE fm.fest_id = $1::uuid
		  AND fm.user_id IS NOT NULL
		  AND g.is_system = TRUE
		  AND g.name = $2
		ORDER BY COALESCE(NULLIF(fm.name, ''), u.name, fm.email) ASC
	`, festID, fests.SystemGroupJudge)
	if err != nil {
		return nil, fmt.Errorf("list fest judges: %w", err)
	}
	defer rows.Close()

	out := make([]FestJudgeMember, 0)
	for rows.Next() {
		var m FestJudgeMember
		if err := rows.Scan(&m.MemberID, &m.UserID, &m.Name, &m.Email); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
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
	if ev.ParticipationMode == "team" {
		rows, err := r.db.Query(ctx, `
			SELECT t.id::text, t.name,
			       COALESCE(lu.email, '') AS leader_email,
			       COALESCE(
			           ARRAY_AGG(DISTINCT LOWER(u.email)) FILTER (WHERE u.email IS NOT NULL),
			           '{}'::text[]
			       ) AS member_emails
			FROM event_registrations er
			JOIN event_teams t ON t.id = er.team_id
			LEFT JOIN users lu ON lu.id = t.leader_user_id
			LEFT JOIN event_team_members tm ON tm.team_id = t.id
			LEFT JOIN users u ON u.id = tm.user_id
			WHERE er.event_id = $1::uuid
			  AND er.status = 'confirmed'
			  AND er.team_id IS NOT NULL
			GROUP BY t.id, t.name, lu.email
			ORDER BY t.created_at ASC, t.name ASC
		`, ev.ID)
		if err != nil {
			return nil, fmt.Errorf("list eligible team entries: %w", err)
		}
		defer rows.Close()

		out := make([]EligibleEntry, 0)
		for rows.Next() {
			var tid, tname, leaderEmail string
			var memberEmails []string
			if err := rows.Scan(&tid, &tname, &leaderEmail, &memberEmails); err != nil {
				return nil, err
			}
			tidCopy := tid
			out = append(out, EligibleEntry{
				TeamID:       &tidCopy,
				TeamName:     tname,
				LeaderEmail:  leaderEmail,
				MemberEmails: memberEmails,
			})
		}
		return out, rows.Err()
	}

	// Solo event
	rows, err := r.db.Query(ctx, `
		SELECT er.user_id::text, COALESCE(u.name, ''), COALESCE(u.email, '')
		FROM event_registrations er
		JOIN users u ON u.id = er.user_id
		WHERE er.event_id = $1::uuid
		  AND er.status = 'confirmed'
		  AND er.user_id IS NOT NULL
		ORDER BY er.created_at ASC, u.email ASC
	`, ev.ID)
	if err != nil {
		return nil, fmt.Errorf("list eligible solo entries: %w", err)
	}
	defer rows.Close()

	out := make([]EligibleEntry, 0)
	for rows.Next() {
		var uid, uname, uemail string
		if err := rows.Scan(&uid, &uname, &uemail); err != nil {
			return nil, err
		}
		uidCopy := uid
		out = append(out, EligibleEntry{
			UserID:       &uidCopy,
			UserName:     uname,
			UserEmail:    uemail,
			MemberEmails: []string{strings.ToLower(uemail)},
		})
	}
	return out, rows.Err()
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
	tag, err := r.db.Exec(ctx, `DELETE FROM event_tracks WHERE event_id = $1::uuid AND id = $2::uuid`, eventID, trackID)
	if err != nil {
		return fmt.Errorf("delete track: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTrackNotFound
	}
	return nil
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

type formResponseRow struct {
	ID              string
	ExternalID      *string
	TeamID          *string
	UserID          *string
	ShortlistStatus string
	Answers         []formAnswer
}

type formAnswer struct {
	FieldID string `json:"fieldId"`
	Status  string `json:"status"`
	Value   any    `json:"value"`
}

func (r *Repository) FormBelongsToFest(ctx context.Context, festID, formID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM canvasflow_forms WHERE fest_id = $1::uuid AND id = $2::uuid)
	`, festID, formID).Scan(&ok)
	return ok, err
}

func (r *Repository) ListFormResponses(ctx context.Context, festID, formID string, onlyShortlisted bool) ([]formResponseRow, error) {
	q := `
		SELECT id::text, external_id, team_id::text, user_id::text, shortlist_status, answers_json
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid
	`
	if onlyShortlisted {
		q += ` AND shortlist_status = 'shortlisted'`
	}
	q += ` ORDER BY submitted_at ASC`

	rows, err := r.db.Query(ctx, q, festID, formID)
	if err != nil {
		return nil, fmt.Errorf("list canvasflow responses for judging: %w", err)
	}
	defer rows.Close()

	out := make([]formResponseRow, 0)
	for rows.Next() {
		var row formResponseRow
		var rawAnswers []byte
		if err := rows.Scan(&row.ID, &row.ExternalID, &row.TeamID, &row.UserID, &row.ShortlistStatus, &rawAnswers); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawAnswers, &row.Answers)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListSubmittedSubjectKeys returns the set of subject keys ("team:<id>" / "user:<id>") that have
// submitted a response to the given CanvasFlow form.
func (r *Repository) ListSubmittedSubjectKeys(ctx context.Context, festID, formID string) (map[string]bool, error) {
	rows, err := r.db.Query(ctx, `
		SELECT external_id, team_id::text, user_id::text
		FROM canvasflow_responses
		WHERE fest_id = $1::uuid AND form_id = $2::uuid
	`, festID, formID)
	if err != nil {
		return nil, fmt.Errorf("list submitted keys: %w", err)
	}
	defer rows.Close()

	out := make(map[string]bool)
	for rows.Next() {
		var extID, teamID, userID *string
		if err := rows.Scan(&extID, &teamID, &userID); err != nil {
			return nil, err
		}
		if teamID != nil && *teamID != "" {
			out["team:"+*teamID] = true
		}
		if userID != nil && *userID != "" {
			out["user:"+*userID] = true
		}
		if extID != nil && *extID != "" {
			ext := strings.TrimSpace(*extID)
			out["team:"+ext] = true
			out["user:"+ext] = true
		}
	}
	return out, rows.Err()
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
	tag, err := r.db.Exec(ctx, `DELETE FROM event_judging_rounds WHERE event_id = $1::uuid AND id = $2::uuid`, eventID, roundID)
	if err != nil {
		return fmt.Errorf("delete round: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRoundNotFound
	}
	return nil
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

	for _, subj := range subjects {
		if err := upsertPanelEntryTx(ctx, tx, festID, eventID, roundID, panelID, subj, via, actorID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (r *Repository) DeletePanelEntry(ctx context.Context, roundID, panelID, entryID string) error {
	tag, err := r.db.Exec(ctx, `
		DELETE FROM judging_panel_entries
		WHERE round_id = $1::uuid AND panel_id = $2::uuid AND id = $3::uuid
	`, roundID, panelID, entryID)
	if err != nil {
		return fmt.Errorf("delete panel entry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEntryNotFound
	}
	return nil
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

	if reset {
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
		_, err := tx.Exec(ctx, `
			INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, team_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7::uuid)
			ON CONFLICT (round_id, team_id) WHERE team_id IS NOT NULL
			DO UPDATE SET panel_id = EXCLUDED.panel_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
		`, festID, eventID, roundID, panelID, *subj.TeamID, via, actorID)
		return err
	}
	if subj.UserID != nil && *subj.UserID != "" {
		_, err := tx.Exec(ctx, `
			INSERT INTO judging_panel_entries (fest_id, event_id, round_id, panel_id, user_id, assigned_via, assigned_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7::uuid)
			ON CONFLICT (round_id, user_id) WHERE user_id IS NOT NULL
			DO UPDATE SET panel_id = EXCLUDED.panel_id, assigned_via = EXCLUDED.assigned_via,
			              assigned_by = EXCLUDED.assigned_by, updated_at = CURRENT_TIMESTAMP
		`, festID, eventID, roundID, panelID, *subj.UserID, via, actorID)
		return err
	}
	return ErrInvalidSubject
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
