package events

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
)

const (
	TimelineKindEvent           = "event"
	TimelineKindTimelineItem    = "timeline_item"
	TimelineKindTask            = "task"
	TimelineKindJudgingRound    = "judging_round"
	TimelineKindHospitalityItem = "hospitality_item"
	TimelineKindCheckinGate     = "checkin_gate"

	TimelineConflictVenue = "venue"
	TimelineConflictTime  = "time"
)

var (
	ErrInvalidTimelineFilter = errors.New("invalid timeline query parameters")
)

// FestTimelineTask is a narrow task projection supplied via FestTasksProvider so events never imports tasks.
type FestTimelineTask struct {
	ID          string
	Title       string
	Description string
	Status      string
	Priority    string
	Deadline    *time.Time
	LinkedType  *string
	LinkedID    *string
}

// FestTasksProvider fetches tasks visible to userID for the fest-level unified timeline.
type FestTasksProvider func(
	ctx context.Context,
	festID, userID string,
	canReadAllTasks bool,
	organiserEventIDs, organiserItemIDs []string,
	from, to *time.Time,
	includeUnscheduled bool,
) ([]FestTimelineTask, error)

// FestTimelineJudgingRound is a narrow judging round projection supplied via FestJudgingRoundsProvider.
type FestTimelineJudgingRound struct {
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

// FestJudgingRoundsProvider fetches scheduled judging rounds visible to the caller.
type FestJudgingRoundsProvider func(
	ctx context.Context,
	festID string,
	canReadAll bool,
	organiserEventIDs []string,
	judgeUserID string,
	from, to *time.Time,
) ([]FestTimelineJudgingRound, error)

// FestTimelineHospitalityItem is a narrow hospitality itinerary/arrival/departure projection.
type FestTimelineHospitalityItem struct {
	ID          string
	Title       string
	Description string
	Venue       string
	StartTime   time.Time
	EndTime     *time.Time
	Status      string
	LinkedType  *string
	LinkedID    *string
}

// FestHospitalityProvider fetches hospitality schedule items for authorized callers.
// When onlyForUserID is non-empty, results are restricted to guests where that user is an assigned POC.
type FestHospitalityProvider func(ctx context.Context, festID, onlyForUserID string, from, to *time.Time) ([]FestTimelineHospitalityItem, error)

// FestTimelineCheckinGate is a narrow check-in gate window projection.
type FestTimelineCheckinGate struct {
	ID             string
	Title          string
	Description    string
	EventID        *string
	TimelineItemID *string
	TaskID         *string
	StartTime      time.Time
	EndTime        *time.Time
	Status         string
}

// FestCheckinGatesProvider fetches check-in gates with open/close windows visible to the caller.
type FestCheckinGatesProvider func(
	ctx context.Context,
	festID string,
	canReadAll bool,
	organiserEventIDs []string,
	from, to *time.Time,
) ([]FestTimelineCheckinGate, error)

type FestTimelineEntry struct {
	Kind             string     `json:"kind"`
	ID               string     `json:"id"`
	Title            string     `json:"title"`
	Description      string     `json:"description,omitempty"`
	Venue            string     `json:"venue,omitempty"`
	StartTime        *time.Time `json:"start_time,omitempty"`
	EndTime          *time.Time `json:"end_time,omitempty"`
	Status           string     `json:"status,omitempty"`
	Priority         string     `json:"priority,omitempty"`
	EventID          string     `json:"event_id,omitempty"`
	EventSlug        string     `json:"event_slug,omitempty"`
	EventName        string     `json:"event_name,omitempty"`
	LinkedType       *string    `json:"linked_type,omitempty"`
	LinkedID         *string    `json:"linked_id,omitempty"`
	SortOrder        int        `json:"sort_order,omitempty"`
	HasVenueConflict bool       `json:"has_venue_conflict,omitempty"`
	HasTimeOverlap   bool       `json:"has_time_overlap,omitempty"`
	extraVenues      []string
}

type TimelineConflictRef struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Venue     string    `json:"venue,omitempty"`
	EventID   string    `json:"event_id,omitempty"`
	EventSlug string    `json:"event_slug,omitempty"`
	EventName string    `json:"event_name,omitempty"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
}

type TimelineConflict struct {
	ID           string                `json:"id"`
	Type         string                `json:"type"` // "venue" | "time"
	Venue        string                `json:"venue,omitempty"`
	OverlapStart time.Time             `json:"overlap_start"`
	OverlapEnd   time.Time             `json:"overlap_end"`
	Entries      []TimelineConflictRef `json:"entries"`
}

type FestTimelineSummary struct {
	TotalEvents           int      `json:"total_events"`
	TotalTimelineItems    int      `json:"total_timeline_items"`
	TotalTasks            int      `json:"total_tasks"`
	TotalJudgingRounds    int      `json:"total_judging_rounds"`
	TotalHospitalityItems int      `json:"total_hospitality_items"`
	TotalCheckinGates     int      `json:"total_checkin_gates"`
	VenueConflictCount    int      `json:"venue_conflict_count"`
	TimeOverlapCount      int      `json:"time_overlap_count"`
	Venues                []string `json:"venues"`
}

type FestTimelineResponse struct {
	FestID           string              `json:"fest_id"`
	FestSlug         string              `json:"fest_slug"`
	FestName         string              `json:"fest_name"`
	StartDate        *time.Time          `json:"start_date"`
	EndDate          *time.Time          `json:"end_date"`
	Items            []FestTimelineEntry `json:"items"`
	UnscheduledTasks []FestTimelineEntry `json:"unscheduled_tasks,omitempty"`
	Conflicts        []TimelineConflict  `json:"conflicts"`
	Summary          FestTimelineSummary `json:"summary"`
}

type FestTimelineFilter struct {
	From               *time.Time
	To                 *time.Time
	IncludeEvents      bool
	IncludeItems       bool
	IncludeTasks       bool
	IncludeJudging     bool
	IncludeHospitality bool
	IncludeCheckins    bool
	IncludeUnscheduled bool
	Venue              string
	ConflictsOnly      bool
}

// --- Repository helpers ---

type festTimelineEventRow struct {
	ID             string
	Slug           string
	Name           string
	Description    string
	Venue          string
	StartTime      time.Time
	EndTime        time.Time
	Status         string
	TimelinePublic bool
	IsEventOrg     bool
}

type festTimelineStepRow struct {
	ID          string
	EventID     string
	EventSlug   string
	EventName   string
	Title       string
	Description string
	Venue       string
	StartTime   time.Time
	EndTime     *time.Time
	SortOrder   int
}

func (r *Repository) ListFestTimelineEvents(
	ctx context.Context,
	festID, userID, userEmail string,
	canReadAllEvents bool,
	from, to *time.Time,
) ([]festTimelineEventRow, error) {
	where := []string{"e.fest_id = $1"}
	args := []any{festID, userID}
	idx := 3

	if !canReadAllEvents {
		where = append(where, fmt.Sprintf(`(
			EXISTS (
				SELECT 1 FROM event_organisers eo
				JOIN fest_members fm ON fm.id = eo.member_id
				WHERE eo.event_id = e.id AND fm.fest_id = $1 AND fm.user_id = $2::uuid
			)
			OR (
				e.status = 'published'
				AND (
					e.visibility = 'public'
					OR EXISTS (
						SELECT 1 FROM event_allowed_users au
						WHERE au.event_id = e.id
						  AND (au.user_id = $2::uuid OR LOWER(au.email) = LOWER($%d))
					)
					OR EXISTS (
						SELECT 1
						FROM fest_members fm
						JOIN fest_member_groups mg ON mg.member_id = fm.id
						JOIN event_allowed_roles ar ON ar.group_id = mg.group_id
						WHERE ar.event_id = e.id
						  AND fm.fest_id = $1
						  AND fm.user_id = $2::uuid
					)
				)
			)
		)`, idx))
		args = append(args, strings.ToLower(strings.TrimSpace(userEmail)))
		idx++
	}

	if from != nil {
		where = append(where, fmt.Sprintf("e.end_time >= $%d", idx))
		args = append(args, *from)
		idx++
	}
	if to != nil {
		where = append(where, fmt.Sprintf("e.start_time <= $%d", idx))
		args = append(args, *to)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT e.id, e.slug, e.name, e.description, e.venue, e.start_time, e.end_time,
		       e.status, e.timeline_public,
		       EXISTS (
		           SELECT 1 FROM event_organisers eo
		           JOIN fest_members fm ON fm.id = eo.member_id
		           WHERE eo.event_id = e.id AND fm.fest_id = $1 AND fm.user_id = $2::uuid
		       ) AS is_event_org
		FROM events e
		WHERE %s
		ORDER BY e.start_time ASC, e.created_at ASC
		LIMIT 500
	`, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list fest timeline events: %w", err)
	}
	defer rows.Close()

	out := make([]festTimelineEventRow, 0)
	for rows.Next() {
		var row festTimelineEventRow
		if err := rows.Scan(
			&row.ID, &row.Slug, &row.Name, &row.Description, &row.Venue,
			&row.StartTime, &row.EndTime, &row.Status, &row.TimelinePublic, &row.IsEventOrg,
		); err != nil {
			return nil, fmt.Errorf("scan fest timeline event: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (r *Repository) ListFestTimelineStepsByEvents(
	ctx context.Context,
	eventIDs []string,
	from, to *time.Time,
) ([]festTimelineStepRow, error) {
	if len(eventIDs) == 0 {
		return nil, nil
	}
	where := []string{"ti.event_id = ANY($1::uuid[])"}
	args := []any{eventIDs}
	idx := 2

	if from != nil {
		where = append(where, fmt.Sprintf("COALESCE(ti.end_time, ti.start_time) >= $%d", idx))
		args = append(args, *from)
		idx++
	}
	if to != nil {
		where = append(where, fmt.Sprintf("ti.start_time <= $%d", idx))
		args = append(args, *to)
		idx++
	}

	q := fmt.Sprintf(`
		SELECT ti.id, ti.event_id, e.slug, e.name, ti.title, ti.description, ti.venue,
		       ti.start_time, ti.end_time, ti.sort_order
		FROM event_timeline_items ti
		JOIN events e ON e.id = ti.event_id
		WHERE %s
		ORDER BY ti.start_time ASC, ti.sort_order ASC, ti.created_at ASC
		LIMIT 1000
	`, strings.Join(where, " AND "))

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list fest timeline steps: %w", err)
	}
	defer rows.Close()

	out := make([]festTimelineStepRow, 0)
	for rows.Next() {
		var row festTimelineStepRow
		if err := rows.Scan(
			&row.ID, &row.EventID, &row.EventSlug, &row.EventName,
			&row.Title, &row.Description, &row.Venue,
			&row.StartTime, &row.EndTime, &row.SortOrder,
		); err != nil {
			return nil, fmt.Errorf("scan fest timeline step: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// --- Service ---

func (s *Service) GetFestTimeline(ctx context.Context, festSlug, userID, userEmail string, filter FestTimelineFilter) (*FestTimelineResponse, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}

	canReadAllEvents := access.HasPermission(fests.PermFestEventsRead) && fests.CanViewFest(fest, access)
	canReadAllTasks := access.HasPermission(fests.PermFestTasksRead) && fests.CanViewFest(fest, access)
	if !canReadAllEvents && !canReadAllTasks && !fests.CanViewFest(fest, access) {
		return nil, ErrForbidden
	}
	if filter.From != nil && filter.To != nil && filter.To.Before(*filter.From) {
		return nil, ErrInvalidTimelineFilter
	}

	// Always load visible events (needed for events, timeline items, and event-organiser task scoping).
	evRows, err := s.repo.ListFestTimelineEvents(ctx, fest.ID, userID, userEmail, canReadAllEvents, filter.From, filter.To)
	if err != nil {
		return nil, err
	}

	entries := make([]FestTimelineEntry, 0, len(evRows)*2)
	timelineEventIDs := make([]string, 0, len(evRows))
	organiserEventIDs := make([]string, 0)
	eventMetaByID := make(map[string]festTimelineEventRow, len(evRows))

	for _, ev := range evRows {
		eventMetaByID[ev.ID] = ev
		if ev.IsEventOrg {
			organiserEventIDs = append(organiserEventIDs, ev.ID)
		}
		if canReadAllEvents || ev.TimelinePublic || ev.IsEventOrg {
			timelineEventIDs = append(timelineEventIDs, ev.ID)
		}
		if filter.IncludeEvents {
			st := ev.StartTime
			et := ev.EndTime
			entries = append(entries, FestTimelineEntry{
				Kind:        TimelineKindEvent,
				ID:          ev.ID,
				Title:       ev.Name,
				Description: ev.Description,
				Venue:       ev.Venue,
				StartTime:   &st,
				EndTime:     &et,
				Status:      ev.Status,
				EventID:     ev.ID,
				EventSlug:   ev.Slug,
				EventName:   ev.Name,
			})
		}
	}

	organiserItemIDs := make([]string, 0)
	stepMetaByID := make(map[string]festTimelineStepRow)
	if (filter.IncludeItems || (filter.IncludeTasks && len(organiserEventIDs) > 0)) && len(timelineEventIDs) > 0 {
		steps, err := s.repo.ListFestTimelineStepsByEvents(ctx, timelineEventIDs, filter.From, filter.To)
		if err != nil {
			return nil, err
		}
		for _, step := range steps {
			stepMetaByID[step.ID] = step
			if ev, ok := eventMetaByID[step.EventID]; ok && ev.IsEventOrg {
				organiserItemIDs = append(organiserItemIDs, step.ID)
			}
			if filter.IncludeItems {
				st := step.StartTime
				entries = append(entries, FestTimelineEntry{
					Kind:        TimelineKindTimelineItem,
					ID:          step.ID,
					Title:       step.Title,
					Description: step.Description,
					Venue:       step.Venue,
					StartTime:   &st,
					EndTime:     step.EndTime,
					EventID:     step.EventID,
					EventSlug:   step.EventSlug,
					EventName:   step.EventName,
					SortOrder:   step.SortOrder,
				})
			}
		}
	}

	var unscheduledTasks []FestTimelineEntry
	if filter.IncludeTasks && s.tasksProvider != nil {
		taskList, err := s.tasksProvider(
			ctx, fest.ID, userID, canReadAllTasks,
			organiserEventIDs, organiserItemIDs,
			filter.From, filter.To, filter.IncludeUnscheduled,
		)
		if err != nil {
			return nil, err
		}
		for _, t := range taskList {
			entry := FestTimelineEntry{
				Kind:        TimelineKindTask,
				ID:          t.ID,
				Title:       t.Title,
				Description: t.Description,
				StartTime:   t.Deadline,
				Status:      t.Status,
				Priority:    t.Priority,
				LinkedType:  t.LinkedType,
				LinkedID:    t.LinkedID,
			}
			// Enrich parent event metadata when the task is linked to an event or timeline_item in our view.
			if t.LinkedType != nil && t.LinkedID != nil {
				switch *t.LinkedType {
				case "event":
					if ev, ok := eventMetaByID[*t.LinkedID]; ok {
						entry.EventID = ev.ID
						entry.EventSlug = ev.Slug
						entry.EventName = ev.Name
					}
				case "timeline_item":
					if step, ok := stepMetaByID[*t.LinkedID]; ok {
						entry.EventID = step.EventID
						entry.EventSlug = step.EventSlug
						entry.EventName = step.EventName
					}
				}
			}
			if t.Deadline == nil {
				unscheduledTasks = append(unscheduledTasks, entry)
			} else {
				entries = append(entries, entry)
			}
		}
	}

	canReadAllJudging := access.IsOwner ||
		access.HasPermission(fests.PermFestJudgingManage) ||
		access.HasPermission(fests.PermFestJudgingCoordinate)
	canScoreJudging := access.HasPermission(fests.PermFestJudgingScore)
	canReadJudging := canReadAllJudging || canScoreJudging || len(organiserEventIDs) > 0
	if filter.IncludeJudging && s.judgingRoundsProvider != nil && canReadJudging {
		judgeUserID := ""
		if !canReadAllJudging && canScoreJudging {
			judgeUserID = userID
		}
		rounds, err := s.judgingRoundsProvider(ctx, fest.ID, canReadAllJudging, organiserEventIDs, judgeUserID, filter.From, filter.To)
		if err != nil {
			return nil, err
		}
		for _, rd := range rounds {
			st := rd.StartTime
			entries = append(entries, FestTimelineEntry{
				Kind:        TimelineKindJudgingRound,
				ID:          rd.ID,
				Title:       rd.Title,
				Description: rd.Description,
				Venue:       rd.Venue,
				StartTime:   &st,
				EndTime:     rd.EndTime,
				Status:      rd.Status,
				EventID:     rd.EventID,
				EventSlug:   rd.EventSlug,
				EventName:   rd.EventName,
				extraVenues: rd.Venues,
			})
		}
	}

	canReadAllHospitality := access.IsOwner ||
		access.HasPermission(fests.PermFestHospitalityManage)
	canReadHospitality := canReadAllHospitality ||
		access.HasPermission(fests.PermFestHospitalityCoord)
	if filter.IncludeHospitality && s.hospitalityProvider != nil && canReadHospitality {
		onlyForUserID := ""
		if !canReadAllHospitality {
			onlyForUserID = userID
		}
		hospItems, err := s.hospitalityProvider(ctx, fest.ID, onlyForUserID, filter.From, filter.To)
		if err != nil {
			return nil, err
		}
		for _, h := range hospItems {
			st := h.StartTime
			entries = append(entries, FestTimelineEntry{
				Kind:        TimelineKindHospitalityItem,
				ID:          h.ID,
				Title:       h.Title,
				Description: h.Description,
				Venue:       h.Venue,
				StartTime:   &st,
				EndTime:     h.EndTime,
				Status:      h.Status,
				LinkedType:  h.LinkedType,
				LinkedID:    h.LinkedID,
			})
		}
	}

	canReadAllCheckins := access.IsOwner ||
		access.HasPermission(fests.PermFestCheckinsManage) ||
		access.HasPermission(fests.PermFestCheckinsScan)
	if filter.IncludeCheckins && s.checkinGatesProvider != nil && (canReadAllCheckins || len(organiserEventIDs) > 0) {
		gates, err := s.checkinGatesProvider(ctx, fest.ID, canReadAllCheckins, organiserEventIDs, filter.From, filter.To)
		if err != nil {
			return nil, err
		}
		for _, g := range gates {
			st := g.StartTime
			entry := FestTimelineEntry{
				Kind:        TimelineKindCheckinGate,
				ID:          g.ID,
				Title:       g.Title,
				Description: g.Description,
				StartTime:   &st,
				EndTime:     g.EndTime,
				Status:      g.Status,
			}
			if g.EventID != nil {
				entry.EventID = *g.EventID
				if ev, ok := eventMetaByID[*g.EventID]; ok {
					entry.EventSlug = ev.Slug
					entry.EventName = ev.Name
				}
			}
			if g.TimelineItemID != nil {
				lt := TimelineKindTimelineItem
				entry.LinkedType = &lt
				entry.LinkedID = g.TimelineItemID
			} else if g.TaskID != nil {
				lt := TimelineKindTask
				entry.LinkedType = &lt
				entry.LinkedID = g.TaskID
			}
			entries = append(entries, entry)
		}
	}

	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.StartTime != nil && b.StartTime != nil && !a.StartTime.Equal(*b.StartTime) {
			return a.StartTime.Before(*b.StartTime)
		}
		if kindRank(a.Kind) != kindRank(b.Kind) {
			return kindRank(a.Kind) < kindRank(b.Kind)
		}
		if a.SortOrder != b.SortOrder {
			return a.SortOrder < b.SortOrder
		}
		return a.Title < b.Title
	})

	conflicts, summary := detectTimelineConflicts(entries)

	// Apply optional venue / conflicts_only display filters while keeping full conflict summary intact.
	venueFilter := strings.ToLower(strings.TrimSpace(filter.Venue))
	if venueFilter != "" || filter.ConflictsOnly {
		filtered := make([]FestTimelineEntry, 0, len(entries))
		for _, e := range entries {
			if venueFilter != "" && strings.ToLower(strings.TrimSpace(e.Venue)) != venueFilter {
				continue
			}
			if filter.ConflictsOnly && !e.HasVenueConflict && !e.HasTimeOverlap {
				continue
			}
			filtered = append(filtered, e)
		}
		entries = filtered
	}

	return &FestTimelineResponse{
		FestID:           fest.ID,
		FestSlug:         fest.Slug,
		FestName:         fest.Name,
		StartDate:        fest.StartDate,
		EndDate:          fest.EndDate,
		Items:            entries,
		UnscheduledTasks: unscheduledTasks,
		Conflicts:        conflicts,
		Summary:          summary,
	}, nil
}

// detectTimelineConflicts flags overlapping events (time overlaps) and overlapping events/steps
// sharing the same normalized venue (venue conflicts). A timeline_item inside its own parent event
// is excluded from conflicting with that parent event.
func detectTimelineConflicts(entries []FestTimelineEntry) ([]TimelineConflict, FestTimelineSummary) {
	conflicts := make([]TimelineConflict, 0)
	summary := FestTimelineSummary{Venues: make([]string, 0)}
	venueSeen := make(map[string]string)

	for i := range entries {
		e := &entries[i]
		switch e.Kind {
		case TimelineKindEvent:
			summary.TotalEvents++
		case TimelineKindTimelineItem:
			summary.TotalTimelineItems++
		case TimelineKindTask:
			summary.TotalTasks++
		case TimelineKindJudgingRound:
			summary.TotalJudgingRounds++
		case TimelineKindHospitalityItem:
			summary.TotalHospitalityItems++
		case TimelineKindCheckinGate:
			summary.TotalCheckinGates++
		}
		if v := strings.TrimSpace(e.Venue); v != "" {
			norm := strings.ToLower(v)
			if _, ok := venueSeen[norm]; !ok {
				venueSeen[norm] = v
			}
		}
		for _, ev := range e.extraVenues {
			if v := strings.TrimSpace(ev); v != "" {
				norm := strings.ToLower(v)
				if _, ok := venueSeen[norm]; !ok {
					venueSeen[norm] = v
				}
			}
		}
	}
	for _, v := range venueSeen {
		summary.Venues = append(summary.Venues, v)
	}
	sort.Strings(summary.Venues)

	isVenueConflictCandidate := func(kind string) bool {
		return kind == TimelineKindEvent || kind == TimelineKindTimelineItem || kind == TimelineKindJudgingRound
	}
	collectNormVenues := func(e *FestTimelineEntry) map[string]struct{} {
		set := make(map[string]struct{})
		if v := strings.ToLower(strings.TrimSpace(e.Venue)); v != "" {
			set[v] = struct{}{}
		}
		for _, raw := range e.extraVenues {
			if v := strings.ToLower(strings.TrimSpace(raw)); v != "" {
				set[v] = struct{}{}
			}
		}
		return set
	}

	for i := 0; i < len(entries); i++ {
		a := &entries[i]
		if !isVenueConflictCandidate(a.Kind) {
			continue
		}
		if a.StartTime == nil || a.EndTime == nil || !a.EndTime.After(*a.StartTime) {
			continue
		}
		venuesA := collectNormVenues(a)

		for j := i + 1; j < len(entries); j++ {
			b := &entries[j]
			if !isVenueConflictCandidate(b.Kind) {
				continue
			}
			if b.StartTime == nil || b.EndTime == nil || !b.EndTime.After(*b.StartTime) {
				continue
			}
			// Do not flag a timeline item or judging round against its own parent event.
			if a.Kind != b.Kind && a.EventID != "" && a.EventID == b.EventID {
				continue
			}
			// Strict interval overlap: a.Start < b.End && b.Start < a.End.
			if !a.StartTime.Before(*b.EndTime) || !b.StartTime.Before(*a.EndTime) {
				continue
			}

			overlapStart := *a.StartTime
			if b.StartTime.After(overlapStart) {
				overlapStart = *b.StartTime
			}
			overlapEnd := *a.EndTime
			if b.EndTime.Before(overlapEnd) {
				overlapEnd = *b.EndTime
			}

			sharedVenue := ""
			for v := range collectNormVenues(b) {
				if _, ok := venuesA[v]; ok {
					sharedVenue = v
					break
				}
			}
			sameVenue := sharedVenue != ""

			refA := TimelineConflictRef{
				Kind:      a.Kind,
				ID:        a.ID,
				Title:     a.Title,
				Venue:     a.Venue,
				EventID:   a.EventID,
				EventSlug: a.EventSlug,
				EventName: a.EventName,
				StartTime: *a.StartTime,
				EndTime:   *a.EndTime,
			}
			refB := TimelineConflictRef{
				Kind:      b.Kind,
				ID:        b.ID,
				Title:     b.Title,
				Venue:     b.Venue,
				EventID:   b.EventID,
				EventSlug: b.EventSlug,
				EventName: b.EventName,
				StartTime: *b.StartTime,
				EndTime:   *b.EndTime,
			}

			if sameVenue {
				a.HasVenueConflict = true
				b.HasVenueConflict = true
				summary.VenueConflictCount++
				conflicts = append(conflicts, TimelineConflict{
					ID:           fmt.Sprintf("venue:%s:%s:%s", a.ID, b.ID, sharedVenue),
					Type:         TimelineConflictVenue,
					Venue:        venueSeen[sharedVenue],
					OverlapStart: overlapStart,
					OverlapEnd:   overlapEnd,
					Entries:      []TimelineConflictRef{refA, refB},
				})
			} else if a.Kind == TimelineKindEvent && b.Kind == TimelineKindEvent {
				a.HasTimeOverlap = true
				b.HasTimeOverlap = true
				summary.TimeOverlapCount++
				conflicts = append(conflicts, TimelineConflict{
					ID:           fmt.Sprintf("time:%s:%s", a.ID, b.ID),
					Type:         TimelineConflictTime,
					OverlapStart: overlapStart,
					OverlapEnd:   overlapEnd,
					Entries:      []TimelineConflictRef{refA, refB},
				})
			}
		}
	}

	sort.SliceStable(conflicts, func(i, j int) bool {
		if conflicts[i].Type != conflicts[j].Type {
			return conflicts[i].Type == TimelineConflictVenue
		}
		return conflicts[i].OverlapStart.Before(conflicts[j].OverlapStart)
	})
	return conflicts, summary
}

func kindRank(kind string) int {
	switch kind {
	case TimelineKindEvent:
		return 0
	case TimelineKindTimelineItem:
		return 1
	case TimelineKindJudgingRound:
		return 2
	case TimelineKindCheckinGate:
		return 3
	case TimelineKindHospitalityItem:
		return 4
	case TimelineKindTask:
		return 5
	default:
		return 6
	}
}

// --- Handler ---

func (h *Handler) HandleGetFestTimeline(w http.ResponseWriter, r *http.Request) {
	claims, ok := auth.GetUserClaims(r.Context())
	if !ok || claims == nil || claims.UserID == "" {
		utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	q := r.URL.Query()

	var fromPtr, toPtr *time.Time
	if raw := strings.TrimSpace(q.Get("from")); raw != "" {
		t, err := parseFlexibleTime(raw, false)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid from timestamp; expected RFC3339 or YYYY-MM-DD")
			return
		}
		fromPtr = &t
	}
	if raw := strings.TrimSpace(q.Get("to")); raw != "" {
		t, err := parseFlexibleTime(raw, true)
		if err != nil {
			utils.ErrorJSON(w, http.StatusBadRequest, "invalid to timestamp; expected RFC3339 or YYYY-MM-DD")
			return
		}
		toPtr = &t
	}

	filter := FestTimelineFilter{
		From:               fromPtr,
		To:                 toPtr,
		IncludeEvents:      true,
		IncludeItems:       true,
		IncludeTasks:       true,
		IncludeJudging:     true,
		IncludeHospitality: true,
		IncludeCheckins:    true,
		IncludeUnscheduled: strings.EqualFold(strings.TrimSpace(q.Get("include_unscheduled")), "true"),
		Venue:              strings.TrimSpace(q.Get("venue")),
		ConflictsOnly:      strings.EqualFold(strings.TrimSpace(q.Get("conflicts_only")), "true"),
	}
	if rawTypes := strings.TrimSpace(q.Get("types")); rawTypes != "" {
		filter.IncludeEvents = false
		filter.IncludeItems = false
		filter.IncludeTasks = false
		filter.IncludeJudging = false
		filter.IncludeHospitality = false
		filter.IncludeCheckins = false
		for _, tok := range strings.Split(rawTypes, ",") {
			switch strings.ToLower(strings.TrimSpace(tok)) {
			case TimelineKindEvent, "events":
				filter.IncludeEvents = true
			case TimelineKindTimelineItem, "timeline_items":
				filter.IncludeItems = true
			case TimelineKindTask, "tasks":
				filter.IncludeTasks = true
			case TimelineKindJudgingRound, "judging_rounds", "judging":
				filter.IncludeJudging = true
			case TimelineKindHospitalityItem, "hospitality_items", "hospitality":
				filter.IncludeHospitality = true
			case TimelineKindCheckinGate, "checkin_gates", "checkins":
				filter.IncludeCheckins = true
			case "":
			default:
				utils.ErrorJSON(w, http.StatusBadRequest, "invalid types filter; allowed: event, timeline_item, task, judging_round, hospitality_item, checkin_gate")
				return
			}
		}
	}

	resp, err := h.service.GetFestTimeline(r.Context(), chi.URLParam(r, "slug"), claims.UserID, claims.Email, filter)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	utils.JSON(w, http.StatusOK, resp)
}

func parseFlexibleTime(raw string, endOfDay bool) (time.Time, error) {
	if ts, err := time.Parse(time.RFC3339, raw); err == nil {
		return ts, nil
	}
	if d, err := time.Parse("2006-01-02", raw); err == nil {
		if endOfDay {
			return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, int(time.Second-time.Nanosecond), time.UTC), nil
		}
		return d.UTC(), nil
	}
	return time.Time{}, errors.New("invalid time")
}
