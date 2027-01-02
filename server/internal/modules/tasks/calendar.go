package tasks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const maxCalendarRange = 366 * 24 * time.Hour

var (
	ErrInvalidDateRange = errors.New("invalid date range: from must be before to and span at most 366 days")
	ErrInvalidTimezone  = errors.New("invalid timezone; expected an IANA timezone name like UTC or Asia/Kolkata")
)

type CalendarFilter struct {
	From               time.Time
	To                 time.Time
	Timezone           string
	Status             string
	Priority           string
	LinkedType         string
	LinkedID           string
	AssigneeMemberID   string
	MineOnly           bool
	IncludeUnscheduled bool
}

type CalendarDayResponse struct {
	Date  string         `json:"date"`
	Count int            `json:"count"`
	Tasks []TaskResponse `json:"tasks"`
}

type TaskCalendarResponse struct {
	From             time.Time             `json:"from"`
	To               time.Time             `json:"to"`
	Timezone         string                `json:"timezone"`
	TotalScheduled   int                   `json:"total_scheduled"`
	UnscheduledCount int                   `json:"unscheduled_count"`
	Days             []CalendarDayResponse `json:"days"`
	Unscheduled      []TaskResponse        `json:"unscheduled,omitempty"`
}

// TimelineTaskProjection is a lightweight task projection exported for cross-module fest timelines.
type TimelineTaskProjection struct {
	ID          string
	Title       string
	Description string
	Status      string
	Priority    string
	Deadline    *time.Time
	LinkedType  *string
	LinkedID    *string
}

// --- Repository ---

func (r *Repository) ListTasksForCalendar(
	ctx context.Context,
	festID string,
	f CalendarFilter,
	onlyUserID string,
) (scheduled []Task, unscheduled []Task, unscheduledCount int, err error) {
	baseWhere := []string{"t.fest_id = $1"}
	baseArgs := []any{festID}
	idx := 2

	if f.Status != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("t.status = $%d", idx))
		baseArgs = append(baseArgs, f.Status)
		idx++
	}
	if f.Priority != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("t.priority = $%d", idx))
		baseArgs = append(baseArgs, f.Priority)
		idx++
	}
	if f.LinkedType != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("t.linked_type = $%d", idx))
		baseArgs = append(baseArgs, f.LinkedType)
		idx++
	}
	if f.LinkedID != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("t.linked_id = $%d::uuid", idx))
		baseArgs = append(baseArgs, f.LinkedID)
		idx++
	}
	if f.AssigneeMemberID != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("EXISTS(SELECT 1 FROM fest_task_assignees ta WHERE ta.task_id = t.id AND ta.member_id = $%d::uuid)", idx))
		baseArgs = append(baseArgs, f.AssigneeMemberID)
		idx++
	}
	if onlyUserID != "" {
		baseWhere = append(baseWhere, fmt.Sprintf("EXISTS(SELECT 1 FROM fest_task_assignees ta JOIN fest_members fm ON fm.id = ta.member_id WHERE ta.task_id = t.id AND fm.user_id = $%d::uuid)", idx))
		baseArgs = append(baseArgs, onlyUserID)
		idx++
	}

	// 1. Scheduled tasks within [From, To] (capped at 500 for safety).
	schedWhere := append(append([]string(nil), baseWhere...),
		fmt.Sprintf("t.deadline IS NOT NULL AND t.deadline >= $%d AND t.deadline <= $%d", idx, idx+1))
	schedArgs := append(append([]any(nil), baseArgs...), f.From, f.To)

	schedQ := fmt.Sprintf(`
		SELECT t.id, t.fest_id, t.title, t.description, t.status, t.priority, t.deadline,
		       t.linked_type, t.linked_id, t.completed_at, t.completed_by, COALESCE(t.created_by::text, ''), t.created_at, t.updated_at
		FROM fest_tasks t
		WHERE %s
		ORDER BY t.deadline ASC, t.created_at ASC
		LIMIT 500
	`, strings.Join(schedWhere, " AND "))

	rows, err := r.db.Query(ctx, schedQ, schedArgs...)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("list calendar scheduled tasks: %w", err)
	}
	scheduled = make([]Task, 0)
	for rows.Next() {
		var t Task
		if err := rows.Scan(
			&t.ID, &t.FestID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.Deadline,
			&t.LinkedType, &t.LinkedID, &t.CompletedAt, &t.CompletedBy, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			rows.Close()
			return nil, nil, 0, fmt.Errorf("scan calendar scheduled task: %w", err)
		}
		scheduled = append(scheduled, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}
	if len(scheduled) > 0 {
		if err := r.batchHydrateTasks(ctx, scheduled); err != nil {
			return nil, nil, 0, err
		}
	}

	// 2. Count unscheduled tasks matching the same filters.
	unschedWhere := append(append([]string(nil), baseWhere...), "t.deadline IS NULL")
	countQ := fmt.Sprintf(`SELECT COUNT(*) FROM fest_tasks t WHERE %s`, strings.Join(unschedWhere, " AND "))
	if err := r.db.QueryRow(ctx, countQ, baseArgs...).Scan(&unscheduledCount); err != nil {
		return nil, nil, 0, fmt.Errorf("count unscheduled calendar tasks: %w", err)
	}

	if f.IncludeUnscheduled && unscheduledCount > 0 {
		unschedQ := fmt.Sprintf(`
			SELECT t.id, t.fest_id, t.title, t.description, t.status, t.priority, t.deadline,
			       t.linked_type, t.linked_id, t.completed_at, t.completed_by, COALESCE(t.created_by::text, ''), t.created_at, t.updated_at
			FROM fest_tasks t
			WHERE %s
			ORDER BY (t.status = 'done') ASC, t.created_at DESC
			LIMIT 200
		`, strings.Join(unschedWhere, " AND "))
		uRows, err := r.db.Query(ctx, unschedQ, baseArgs...)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("list unscheduled calendar tasks: %w", err)
		}
		unscheduled = make([]Task, 0)
		for uRows.Next() {
			var t Task
			if err := uRows.Scan(
				&t.ID, &t.FestID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.Deadline,
				&t.LinkedType, &t.LinkedID, &t.CompletedAt, &t.CompletedBy, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
			); err != nil {
				uRows.Close()
				return nil, nil, 0, fmt.Errorf("scan unscheduled calendar task: %w", err)
			}
			unscheduled = append(unscheduled, t)
		}
		uRows.Close()
		if err := uRows.Err(); err != nil {
			return nil, nil, 0, err
		}
		if len(unscheduled) > 0 {
			if err := r.batchHydrateTasks(ctx, unscheduled); err != nil {
				return nil, nil, 0, err
			}
		}
	}

	return scheduled, unscheduled, unscheduledCount, nil
}

// ListTasksForFestTimeline fetches task projections visible to userID for the fest-level unified timeline.
func (r *Repository) ListTasksForFestTimeline(
	ctx context.Context,
	festID, userID string,
	canReadAllTasks bool,
	organiserEventIDs, organiserItemIDs []string,
	from, to *time.Time,
	includeUnscheduled bool,
) ([]TimelineTaskProjection, error) {
	where := []string{"t.fest_id = $1"}
	args := []any{festID}
	idx := 2

	if !canReadAllTasks {
		vis := []string{
			fmt.Sprintf("EXISTS(SELECT 1 FROM fest_task_assignees ta JOIN fest_members fm ON fm.id = ta.member_id WHERE ta.task_id = t.id AND fm.fest_id = $1 AND fm.user_id = $%d::uuid)", idx),
		}
		args = append(args, userID)
		idx++

		if len(organiserEventIDs) > 0 {
			vis = append(vis, fmt.Sprintf("(t.linked_type = 'event' AND t.linked_id = ANY($%d::uuid[]))", idx))
			args = append(args, organiserEventIDs)
			idx++
		}
		if len(organiserItemIDs) > 0 {
			vis = append(vis, fmt.Sprintf("(t.linked_type = 'timeline_item' AND t.linked_id = ANY($%d::uuid[]))", idx))
			args = append(args, organiserItemIDs)
			idx++
		}
		where = append(where, "("+strings.Join(vis, " OR ")+")")
	}

	if !includeUnscheduled {
		where = append(where, "t.deadline IS NOT NULL")
	}
	if from != nil {
		if includeUnscheduled {
			where = append(where, fmt.Sprintf("(t.deadline IS NULL OR t.deadline >= $%d)", idx))
		} else {
			where = append(where, fmt.Sprintf("t.deadline >= $%d", idx))
		}
		args = append(args, *from)
		idx++
	}
	if to != nil {
		if includeUnscheduled {
			where = append(where, fmt.Sprintf("(t.deadline IS NULL OR t.deadline <= $%d)", idx))
		} else {
			where = append(where, fmt.Sprintf("t.deadline <= $%d", idx))
		}
		args = append(args, *to)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT t.id, t.title, t.description, t.status, t.priority, t.deadline, t.linked_type, t.linked_id
		FROM fest_tasks t
		WHERE %s
		ORDER BY t.deadline ASC NULLS LAST, t.created_at ASC
		LIMIT 500
	`, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks for fest timeline: %w", err)
	}
	defer rows.Close()

	out := make([]TimelineTaskProjection, 0)
	for rows.Next() {
		var p TimelineTaskProjection
		if err := rows.Scan(&p.ID, &p.Title, &p.Description, &p.Status, &p.Priority, &p.Deadline, &p.LinkedType, &p.LinkedID); err != nil {
			return nil, fmt.Errorf("scan fest timeline task: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- Service ---

// ListTasksForFestTimeline is the narrow cross-module read seam used by the fest-level timeline.
func (s *Service) ListTasksForFestTimeline(
	ctx context.Context,
	festID, userID string,
	canReadAllTasks bool,
	organiserEventIDs, organiserItemIDs []string,
	from, to *time.Time,
	includeUnscheduled bool,
) ([]TimelineTaskProjection, error) {
	return s.repo.ListTasksForFestTimeline(ctx, festID, userID, canReadAllTasks, organiserEventIDs, organiserItemIDs, from, to, includeUnscheduled)
}

func (s *Service) GetTaskCalendar(ctx context.Context, festSlug, userID string, f CalendarFilter) (*TaskCalendarResponse, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}

	onlyUserID := ""
	hasFestRead := access.HasPermission(fests.PermFestTasksRead) && fests.CanViewFest(fest, access)
	if !hasFestRead {
		lt := f.LinkedType
		lid := f.LinkedID
		isEvOrg, err := s.isEventOrganiserForLink(ctx, fest.ID, &lt, &lid, userID)
		if err != nil {
			return nil, err
		}
		if !isEvOrg {
			if f.MineOnly && fests.CanViewFest(fest, access) {
				onlyUserID = userID
			} else {
				return nil, ErrForbidden
			}
		}
	} else if f.MineOnly {
		onlyUserID = userID
	}

	if f.Status != "" && !isValidStatus(f.Status) {
		return nil, ErrInvalidStatus
	}
	if f.Priority != "" && !isValidPriority(f.Priority) {
		return nil, ErrInvalidPriority
	}

	tzName := strings.TrimSpace(f.Timezone)
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		return nil, ErrInvalidTimezone
	}

	if f.To.Before(f.From) || f.To.Sub(f.From) > maxCalendarRange {
		return nil, ErrInvalidDateRange
	}

	scheduled, unscheduled, unscheduledCount, err := s.repo.ListTasksForCalendar(ctx, fest.ID, f, onlyUserID)
	if err != nil {
		return nil, err
	}

	grouped := make(map[string][]TaskResponse)
	for _, t := range scheduled {
		if t.Deadline == nil {
			continue
		}
		dayKey := t.Deadline.In(loc).Format("2006-01-02")
		grouped[dayKey] = append(grouped[dayKey], toTaskResponse(t))
	}

	dayKeys := make([]string, 0, len(grouped))
	for k := range grouped {
		dayKeys = append(dayKeys, k)
	}
	sort.Strings(dayKeys)

	days := make([]CalendarDayResponse, 0, len(dayKeys))
	for _, k := range dayKeys {
		list := grouped[k]
		days = append(days, CalendarDayResponse{
			Date:  k,
			Count: len(list),
			Tasks: list,
		})
	}

	resp := &TaskCalendarResponse{
		From:             f.From,
		To:               f.To,
		Timezone:         tzName,
		TotalScheduled:   len(scheduled),
		UnscheduledCount: unscheduledCount,
		Days:             days,
	}
	if f.IncludeUnscheduled {
		out := make([]TaskResponse, 0, len(unscheduled))
		for _, t := range unscheduled {
			out = append(out, toTaskResponse(t))
		}
		resp.Unscheduled = out
	}
	return resp, nil
}

// --- Handler ---

func (h *Handler) HandleTaskCalendar(w http.ResponseWriter, r *http.Request) {
	userID, ok := auth.GetUserID(r.Context())
	if !ok || userID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()
	tzName := strings.TrimSpace(q.Get("tz"))
	if tzName == "" {
		tzName = "UTC"
	}
	loc, err := time.LoadLocation(tzName)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, ErrInvalidTimezone.Error())
		return
	}

	now := time.Now().In(loc)
	defaultFrom := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	defaultTo := defaultFrom.AddDate(0, 1, 0).Add(-time.Nanosecond)

	from, err := parseCalendarBound(q.Get("from"), defaultFrom, loc, false)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid from date; expected RFC3339 or YYYY-MM-DD")
		return
	}
	to, err := parseCalendarBound(q.Get("to"), defaultTo, loc, true)
	if err != nil {
		utils.ErrorJSON(w, http.StatusBadRequest, "invalid to date; expected RFC3339 or YYYY-MM-DD")
		return
	}

	linkedID := strings.TrimSpace(q.Get("linked_id"))
	if linkedID != "" {
		if _, err := uuid.Parse(linkedID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid linked_id")
			return
		}
	}
	assigneeMemberID := strings.TrimSpace(q.Get("assignee_member_id"))
	if assigneeMemberID != "" {
		if _, err := uuid.Parse(assigneeMemberID); err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid assignee_member_id")
			return
		}
	}

	filter := CalendarFilter{
		From:               from,
		To:                 to,
		Timezone:           tzName,
		Status:             strings.ToLower(strings.TrimSpace(q.Get("status"))),
		Priority:           strings.ToLower(strings.TrimSpace(q.Get("priority"))),
		LinkedType:         strings.ToLower(strings.TrimSpace(q.Get("linked_type"))),
		LinkedID:           linkedID,
		AssigneeMemberID:   assigneeMemberID,
		MineOnly:           strings.EqualFold(strings.TrimSpace(q.Get("mine")), "true"),
		IncludeUnscheduled: strings.EqualFold(strings.TrimSpace(q.Get("include_unscheduled")), "true"),
	}

	resp, err := h.service.GetTaskCalendar(r.Context(), chi.URLParam(r, "slug"), userID, filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func parseCalendarBound(raw string, fallback time.Time, loc *time.Location, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, nil
	}
	if d, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if endOfDay {
			return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, int(time.Second-time.Nanosecond), loc), nil
		}
		return d, nil
	}
	return time.Time{}, errors.New("invalid date format")
}
