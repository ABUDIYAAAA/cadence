package events

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// DashboardRegistration is a compact registration projection for the participant hub.
type DashboardRegistration struct {
	ID         string
	EventID    string
	EventSlug  string
	EventName  string
	TeamID     *string
	TeamName   *string
	Status     string
	Attended   bool
	AttendedAt *time.Time
}

// DashboardTeam is a compact team projection for the participant hub.
type DashboardTeam struct {
	ID        string
	EventID   string
	EventSlug string
	EventName string
	Name      string
	JoinCode  string
	IsLeader  bool
	IsLocked  bool
}

// PendingEventApproval represents an event awaiting publish approval.
type PendingEventApproval struct {
	ID          string
	Name        string
	Slug        string
	Status      string
	RequestedBy *string
	CreatedAt   time.Time
}

// PendingAnnouncementApproval represents an event announcement awaiting approval.
type PendingAnnouncementApproval struct {
	ID          string
	Title       string
	EventName   string
	EventID     string
	Status      string
	RequestedBy *string
	CreatedAt   time.Time
}

// EventReadinessSnapshot holds event-owned fields needed for the operational readiness checklist.
type EventReadinessSnapshot struct {
	EventID       string
	EventName     string
	Status        string
	BannerURL     *string
	RegStart      *time.Time
	RegEnd        *time.Time
	TimelineCount int
	POCCount      int
}

// EventSearchResult is a compact event projection returned by global search.
type EventSearchResult struct {
	ID    string
	Slug  string
	Name  string
	Venue string
}

// ListUserDashboardRegistrations returns event registrations owned by userID or one of their teams.
func (r *Repository) ListUserDashboardRegistrations(ctx context.Context, festID, userID string) ([]DashboardRegistration, error) {
	rows, err := r.db.Query(ctx, `
		SELECT er.id::text, er.event_id::text, e.slug, e.name,
		       er.team_id::text, COALESCE(t.name, er.team_name_snapshot),
		       er.status, er.attended, er.attended_at
		FROM event_registrations er
		JOIN events e ON e.id = er.event_id
		LEFT JOIN event_teams t ON t.id = er.team_id
		WHERE e.fest_id = $1::uuid
		  AND (
		      er.user_id = $2::uuid
		      OR er.team_id IN (SELECT team_id FROM event_team_members WHERE user_id = $2::uuid)
		  )
		ORDER BY er.created_at DESC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list user dashboard registrations: %w", err)
	}
	defer rows.Close()

	out := make([]DashboardRegistration, 0)
	for rows.Next() {
		var item DashboardRegistration
		if err := rows.Scan(
			&item.ID, &item.EventID, &item.EventSlug, &item.EventName,
			&item.TeamID, &item.TeamName,
			&item.Status, &item.Attended, &item.AttendedAt,
		); err != nil {
			return nil, fmt.Errorf("scan user dashboard registration: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user dashboard registrations: %w", err)
	}
	return out, nil
}

// ListUserDashboardTeams returns teams in festID that userID belongs to.
// leader_id is nullable for lazy-imported teams (migration 000023), so COALESCE is required.
func (r *Repository) ListUserDashboardTeams(ctx context.Context, festID, userID string) ([]DashboardTeam, error) {
	rows, err := r.db.Query(ctx, `
		SELECT t.id::text, t.event_id::text, e.slug, e.name,
		       t.name, t.join_code, COALESCE(t.leader_id = $2::uuid, FALSE) AS is_leader, t.is_locked
		FROM event_teams t
		JOIN events e ON e.id = t.event_id
		JOIN event_team_members tm ON tm.team_id = t.id
		WHERE e.fest_id = $1::uuid AND tm.user_id = $2::uuid
		ORDER BY t.created_at DESC
	`, festID, userID)
	if err != nil {
		return nil, fmt.Errorf("list user dashboard teams: %w", err)
	}
	defer rows.Close()

	out := make([]DashboardTeam, 0)
	for rows.Next() {
		var item DashboardTeam
		if err := rows.Scan(
			&item.ID, &item.EventID, &item.EventSlug, &item.EventName,
			&item.Name, &item.JoinCode, &item.IsLeader, &item.IsLocked,
		); err != nil {
			return nil, fmt.Errorf("scan user dashboard team: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user dashboard teams: %w", err)
	}
	return out, nil
}

// ListPendingEventApprovals returns events awaiting publish approval in festID.
func (r *Repository) ListPendingEventApprovals(ctx context.Context, festID string) ([]PendingEventApproval, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id::text, name, slug, status, publish_requested_by::text, COALESCE(publish_requested_at, created_at)
		FROM events
		WHERE fest_id = $1::uuid AND status = 'pending_approval'
		ORDER BY COALESCE(publish_requested_at, created_at) ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending event approvals: %w", err)
	}
	defer rows.Close()

	out := make([]PendingEventApproval, 0)
	for rows.Next() {
		var it PendingEventApproval
		if err := rows.Scan(&it.ID, &it.Name, &it.Slug, &it.Status, &it.RequestedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pending event approval: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending event approvals: %w", err)
	}
	return out, nil
}

// ListPendingAnnouncementApprovals returns event announcements awaiting approval in festID.
func (r *Repository) ListPendingAnnouncementApprovals(ctx context.Context, festID string) ([]PendingAnnouncementApproval, error) {
	rows, err := r.db.Query(ctx, `
		SELECT a.id::text, a.title, e.name, a.event_id::text, a.status, a.created_by::text, a.created_at
		FROM event_announcements a
		JOIN events e ON e.id = a.event_id
		WHERE e.fest_id = $1::uuid AND a.status = 'pending_approval'
		ORDER BY a.created_at ASC
	`, festID)
	if err != nil {
		return nil, fmt.Errorf("list pending event announcement approvals: %w", err)
	}
	defer rows.Close()

	out := make([]PendingAnnouncementApproval, 0)
	for rows.Next() {
		var it PendingAnnouncementApproval
		if err := rows.Scan(&it.ID, &it.Title, &it.EventName, &it.EventID, &it.Status, &it.RequestedBy, &it.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan pending event announcement approval: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending event announcement approvals: %w", err)
	}
	return out, nil
}

// GetEventReadinessSnapshot fetches event-owned readiness metadata, timeline count, and POC count.
func (r *Repository) GetEventReadinessSnapshot(ctx context.Context, festID, eventSlug string) (*EventReadinessSnapshot, error) {
	var snap EventReadinessSnapshot
	err := r.db.QueryRow(ctx, `
		SELECT e.id::text, e.name, e.status, e.banner_url, e.reg_start, e.reg_end,
		       (SELECT COUNT(*)::int FROM event_timeline_items ti WHERE ti.event_id = e.id),
		       (SELECT COUNT(*)::int FROM event_pocs ep WHERE ep.event_id = e.id)
		FROM events e
		WHERE e.fest_id = $1::uuid AND e.slug = $2
	`, festID, strings.ToLower(strings.TrimSpace(eventSlug))).Scan(
		&snap.EventID, &snap.EventName, &snap.Status, &snap.BannerURL, &snap.RegStart, &snap.RegEnd,
		&snap.TimelineCount, &snap.POCCount,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEventNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get event readiness snapshot: %w", err)
	}
	return &snap, nil
}

// SearchVisibleEvents searches events in festID while enforcing the same status, restricted-visibility
// allowlist/role, and event-organiser/department-head access rules as resolveEventForViewer.
func (r *Repository) SearchVisibleEvents(ctx context.Context, festID, userID, userEmail, pattern string, canReadAll bool, limit int) ([]EventSearchResult, error) {
	rows, err := r.db.Query(ctx, `
		SELECT e.id::text, e.slug, e.name, COALESCE(e.venue, '')
		FROM events e
		WHERE e.fest_id = $1::uuid
		  AND (e.name ILIKE $2 ESCAPE '\' OR e.description ILIKE $2 ESCAPE '\' OR e.venue ILIKE $2 ESCAPE '\')
		  AND (
		      $3::boolean
		      OR EXISTS (
		          SELECT 1
		          FROM event_organisers eo
		          JOIN fest_members fm ON fm.id = eo.member_id
		          WHERE eo.event_id = e.id AND fm.fest_id = $1::uuid AND fm.user_id = $4::uuid
		      )
		      OR (
		          e.department_id IS NOT NULL AND EXISTS (
		              SELECT 1
		              FROM fest_department_members dm
		              JOIN fest_members fm ON fm.id = dm.member_id
		              WHERE dm.department_id = e.department_id AND dm.is_head = TRUE
		                AND fm.fest_id = $1::uuid AND fm.user_id = $4::uuid
		          )
		      )
		      OR (
		          e.status = 'published'
		          AND (
		              e.visibility <> 'restricted'
		              OR EXISTS (
		                  SELECT 1 FROM event_allowed_users au
		                  WHERE au.event_id = e.id
		                    AND (au.user_id = $4::uuid OR LOWER(au.email) = LOWER($5))
		              )
		              OR EXISTS (
		                  SELECT 1
		                  FROM fest_members fm
		                  JOIN fest_member_groups mg ON mg.member_id = fm.id
		                  JOIN event_allowed_roles ar ON ar.group_id = mg.group_id
		                  WHERE ar.event_id = e.id
		                    AND fm.fest_id = $1::uuid
		                    AND fm.user_id = $4::uuid
		              )
		          )
		      )
		  )
		ORDER BY e.start_time ASC
		LIMIT $6
	`, festID, pattern, canReadAll, userID, strings.ToLower(strings.TrimSpace(userEmail)), limit)
	if err != nil {
		return nil, fmt.Errorf("search visible events: %w", err)
	}
	defer rows.Close()

	out := make([]EventSearchResult, 0)
	for rows.Next() {
		var it EventSearchResult
		if err := rows.Scan(&it.ID, &it.Slug, &it.Name, &it.Venue); err != nil {
			return nil, fmt.Errorf("scan event search result: %w", err)
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate event search results: %w", err)
	}
	return out, nil
}
