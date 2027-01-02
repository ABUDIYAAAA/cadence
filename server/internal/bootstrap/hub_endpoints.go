package bootstrap

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/pkg/utils"
)

type dashboardFestSummary struct {
	ID     string `json:"id"`
	Slug   string `json:"slug"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type dashboardRegistration struct {
	ID         string     `json:"id"`
	EventID    string     `json:"event_id"`
	EventSlug  string     `json:"event_slug"`
	EventName  string     `json:"event_name"`
	TeamID     *string    `json:"team_id,omitempty"`
	TeamName   *string    `json:"team_name,omitempty"`
	Status     string     `json:"status"`
	Attended   bool       `json:"attended"`
	AttendedAt *time.Time `json:"attended_at,omitempty"`
}

type dashboardTeam struct {
	ID        string `json:"id"`
	EventID   string `json:"event_id"`
	EventSlug string `json:"event_slug"`
	EventName string `json:"event_name"`
	Name      string `json:"name"`
	JoinCode  string `json:"join_code"`
	IsLeader  bool   `json:"is_leader"`
	IsLocked  bool   `json:"is_locked"`
}

type dashboardTask struct {
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	Status   string     `json:"status"`
	Priority string     `json:"priority"`
	Deadline *time.Time `json:"deadline,omitempty"`
}

type dashboardJudgingPanel struct {
	PanelID   string `json:"panel_id"`
	PanelName string `json:"panel_name"`
	Venue     string `json:"venue"`
	RoundID   string `json:"round_id"`
	RoundName string `json:"round_name"`
	EventID   string `json:"event_id"`
	EventSlug string `json:"event_slug"`
	EventName string `json:"event_name"`
}

type myFestDashboardResponse struct {
	Fest                dashboardFestSummary     `json:"fest"`
	UnreadNotifications int                      `json:"unread_notifications"`
	Ticket              *checkins.TicketResponse `json:"ticket,omitempty"`
	Registrations       []dashboardRegistration  `json:"registrations"`
	Teams               []dashboardTeam          `json:"teams"`
	AssignedTasks       []dashboardTask          `json:"assigned_tasks"`
	JudgingPanels       []dashboardJudgingPanel  `json:"judging_panels"`
}

type pendingApprovalItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Title       string    `json:"title"`
	Subtitle    string    `json:"subtitle,omitempty"`
	ParentID    *string   `json:"parent_id,omitempty"`
	Amount      *float64  `json:"amount,omitempty"`
	Status      string    `json:"status"`
	RequestedBy *string   `json:"requested_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type pendingApprovalsCounts struct {
	Events                 int `json:"events"`
	FestAnnouncements      int `json:"fest_announcements"`
	EventAnnouncements     int `json:"event_announcements"`
	TaskBudgetItems        int `json:"task_budget_items"`
	HospitalityBudgetItems int `json:"hospitality_budget_items"`
	Total                  int `json:"total"`
}

type readinessCheck struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Required bool   `json:"required"`
	Passed   bool   `json:"passed"`
	Detail   string `json:"detail,omitempty"`
}

type eventReadinessResponse struct {
	EventID   string           `json:"event_id"`
	EventSlug string           `json:"event_slug"`
	EventName string           `json:"event_name"`
	Status    string           `json:"status"`
	Health    string           `json:"health"` // "ready" | "warning" | "not_ready"
	Score     int              `json:"score"`
	Checks    []readinessCheck `json:"checks"`
}

type pendingApprovalsResponse struct {
	Events                 []pendingApprovalItem  `json:"events"`
	FestAnnouncements      []pendingApprovalItem  `json:"fest_announcements"`
	EventAnnouncements     []pendingApprovalItem  `json:"event_announcements"`
	TaskBudgetItems        []pendingApprovalItem  `json:"task_budget_items"`
	HospitalityBudgetItems []pendingApprovalItem  `json:"hospitality_budget_items"`
	Counts                 pendingApprovalsCounts `json:"counts"`
}

func registerHubRoutes(
	r chi.Router,
	dbPool *pgxpool.Pool,
	festsService *fests.Service,
	checkinsService *checkins.Service,
	authMiddleware func(http.Handler) http.Handler,
) {
	r.Group(func(r chi.Router) {
		r.Use(authMiddleware)

		// Unified "My Fest" Participant Hub
		r.Get("/fests/{slug}/me/dashboard", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			fest, access, err := festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				utils.ErrorJSON(w, http.StatusNotFound, err.Error())
				return
			}
			if access == nil || !fests.CanViewFest(fest, access) {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			resp := myFestDashboardResponse{
				Fest: dashboardFestSummary{
					ID:     fest.ID,
					Slug:   fest.Slug,
					Name:   fest.Name,
					Status: fest.Status,
				},
				Registrations: []dashboardRegistration{},
				Teams:         []dashboardTeam{},
				AssignedTasks: []dashboardTask{},
				JudgingPanels: []dashboardJudgingPanel{},
			}

			_ = dbPool.QueryRow(ctx, `
				SELECT COUNT(*)::int
				FROM notifications
				WHERE user_id = $1::uuid AND read_at IS NULL
				  AND (fest_id = $2::uuid OR fest_id IS NULL)
			`, userID, fest.ID).Scan(&resp.UnreadNotifications)

			if checkinsService != nil {
				if ticket, tErr := checkinsService.GetMyTicket(ctx, fest.Slug, userID); tErr == nil {
					resp.Ticket = ticket
				}
			}

			if rows, rErr := dbPool.Query(ctx, `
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
			`, fest.ID, userID); rErr == nil {
				for rows.Next() {
					var item dashboardRegistration
					if sErr := rows.Scan(
						&item.ID, &item.EventID, &item.EventSlug, &item.EventName,
						&item.TeamID, &item.TeamName,
						&item.Status, &item.Attended, &item.AttendedAt,
					); sErr == nil {
						resp.Registrations = append(resp.Registrations, item)
					}
				}
				rows.Close()
			}

			if rows, rErr := dbPool.Query(ctx, `
				SELECT t.id::text, t.event_id::text, e.slug, e.name,
				       t.name, t.join_code, (t.leader_id = $2::uuid) AS is_leader, t.is_locked
				FROM event_teams t
				JOIN events e ON e.id = t.event_id
				JOIN event_team_members tm ON tm.team_id = t.id
				WHERE e.fest_id = $1::uuid AND tm.user_id = $2::uuid
				ORDER BY t.created_at DESC
			`, fest.ID, userID); rErr == nil {
				for rows.Next() {
					var item dashboardTeam
					if sErr := rows.Scan(
						&item.ID, &item.EventID, &item.EventSlug, &item.EventName,
						&item.Name, &item.JoinCode, &item.IsLeader, &item.IsLocked,
					); sErr == nil {
						resp.Teams = append(resp.Teams, item)
					}
				}
				rows.Close()
			}

			if rows, rErr := dbPool.Query(ctx, `
				SELECT tk.id::text, tk.title, tk.status, tk.priority, tk.deadline
				FROM fest_tasks tk
				JOIN fest_task_assignees ta ON ta.task_id = tk.id
				JOIN fest_members fm ON fm.id = ta.member_id
				WHERE tk.fest_id = $1::uuid AND fm.user_id = $2::uuid
				ORDER BY tk.deadline ASC NULLS LAST, tk.created_at DESC
			`, fest.ID, userID); rErr == nil {
				for rows.Next() {
					var item dashboardTask
					if sErr := rows.Scan(&item.ID, &item.Title, &item.Status, &item.Priority, &item.Deadline); sErr == nil {
						resp.AssignedTasks = append(resp.AssignedTasks, item)
					}
				}
				rows.Close()
			}

			if access.HasPermission(fests.PermFestJudgingScore) {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT p.id::text, p.name, p.venue, rd.id::text, rd.name,
					       e.id::text, e.slug, e.name
					FROM judging_panel_judges pj
					JOIN judging_panels p ON p.id = pj.panel_id
					JOIN event_judging_rounds rd ON rd.id = p.round_id
					JOIN events e ON e.id = rd.event_id
					WHERE e.fest_id = $1::uuid AND pj.user_id = $2::uuid AND rd.status <> 'draft'
					ORDER BY rd.round_order ASC, p.name ASC
				`, fest.ID, userID); rErr == nil {
					for rows.Next() {
						var item dashboardJudgingPanel
						if sErr := rows.Scan(
							&item.PanelID, &item.PanelName, &item.Venue,
							&item.RoundID, &item.RoundName,
							&item.EventID, &item.EventSlug, &item.EventName,
						); sErr == nil {
							resp.JudgingPanels = append(resp.JudgingPanels, item)
						}
					}
					rows.Close()
				}
			}

			utils.JSON(w, http.StatusOK, resp)
		})

		// Unified Pending Approvals Inbox
		r.Get("/fests/{slug}/approvals/pending", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			fest, access, err := festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				utils.ErrorJSON(w, http.StatusNotFound, err.Error())
				return
			}
			if access == nil {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			canEvents := access.HasPermission(fests.PermFestEventsUpdate)
			canFestAnn := access.HasPermission(fests.PermFestUpdate) || access.HasPermission(fests.PermFestEventsUpdate)
			canPnL := access.HasPermission(fests.PermFestPnLUpdate) || access.HasPermission(fests.PermFestPnLRead)
			if !canEvents && !canFestAnn && !canPnL {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			resp := pendingApprovalsResponse{
				Events:                 []pendingApprovalItem{},
				FestAnnouncements:      []pendingApprovalItem{},
				EventAnnouncements:     []pendingApprovalItem{},
				TaskBudgetItems:        []pendingApprovalItem{},
				HospitalityBudgetItems: []pendingApprovalItem{},
			}

			if canEvents {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT id::text, name, slug, status, publish_requested_by::text, COALESCE(publish_requested_at, created_at)
					FROM events
					WHERE fest_id = $1::uuid AND status = 'pending_approval'
					ORDER BY COALESCE(publish_requested_at, created_at) ASC
				`, fest.ID); rErr == nil {
					for rows.Next() {
						var it pendingApprovalItem
						it.Kind = "event_publish"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle, &it.Status, &it.RequestedBy, &it.CreatedAt); sErr == nil {
							resp.Events = append(resp.Events, it)
						}
					}
					rows.Close()
				}

				if rows, rErr := dbPool.Query(ctx, `
					SELECT a.id::text, a.title, e.name, a.event_id::text, a.status, a.created_by::text, a.created_at
					FROM event_announcements a
					JOIN events e ON e.id = a.event_id
					WHERE e.fest_id = $1::uuid AND a.status = 'pending_approval'
					ORDER BY a.created_at ASC
				`, fest.ID); rErr == nil {
					for rows.Next() {
						var it pendingApprovalItem
						it.Kind = "event_announcement"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle, &it.ParentID, &it.Status, &it.RequestedBy, &it.CreatedAt); sErr == nil {
							resp.EventAnnouncements = append(resp.EventAnnouncements, it)
						}
					}
					rows.Close()
				}
			}

			if canFestAnn {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT id::text, title, category, status, created_by::text, created_at
					FROM fest_announcements
					WHERE fest_id = $1::uuid AND status = 'pending_approval'
					ORDER BY created_at ASC
				`, fest.ID); rErr == nil {
					for rows.Next() {
						var it pendingApprovalItem
						it.Kind = "fest_announcement"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle, &it.Status, &it.RequestedBy, &it.CreatedAt); sErr == nil {
							resp.FestAnnouncements = append(resp.FestAnnouncements, it)
						}
					}
					rows.Close()
				}
			}

			if canPnL {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT b.id::text, b.title, COALESCE(t.title, ''), b.task_id::text,
					       b.amount::float8, b.status, b.created_by::text, b.created_at
					FROM task_budget_items b
					JOIN fest_tasks t ON t.id = b.task_id
					WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
					ORDER BY b.created_at ASC
				`, fest.ID); rErr == nil {
					for rows.Next() {
						var it pendingApprovalItem
						it.Kind = "task_budget_item"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle, &it.ParentID, &it.Amount, &it.Status, &it.RequestedBy, &it.CreatedAt); sErr == nil {
							resp.TaskBudgetItems = append(resp.TaskBudgetItems, it)
						}
					}
					rows.Close()
				}

				if rows, rErr := dbPool.Query(ctx, `
					SELECT b.id::text, b.title, COALESCE(g.name, ''), b.guest_id::text,
					       b.amount::float8, b.status, b.created_by::text, b.created_at
					FROM hospitality_budget_items b
					JOIN hospitality_guests g ON g.id = b.guest_id
					WHERE b.fest_id = $1::uuid AND b.status IN ('pending_approval', 'needs_revision')
					ORDER BY b.created_at ASC
				`, fest.ID); rErr == nil {
					for rows.Next() {
						var it pendingApprovalItem
						it.Kind = "hospitality_budget_item"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle, &it.ParentID, &it.Amount, &it.Status, &it.RequestedBy, &it.CreatedAt); sErr == nil {
							resp.HospitalityBudgetItems = append(resp.HospitalityBudgetItems, it)
						}
					}
					rows.Close()
				}
			}

			resp.Counts = pendingApprovalsCounts{
				Events:                 len(resp.Events),
				FestAnnouncements:      len(resp.FestAnnouncements),
				EventAnnouncements:     len(resp.EventAnnouncements),
				TaskBudgetItems:        len(resp.TaskBudgetItems),
				HospitalityBudgetItems: len(resp.HospitalityBudgetItems),
			}
			resp.Counts.Total = resp.Counts.Events +
				resp.Counts.FestAnnouncements +
				resp.Counts.EventAnnouncements +
				resp.Counts.TaskBudgetItems +
				resp.Counts.HospitalityBudgetItems

			utils.JSON(w, http.StatusOK, resp)
		})

		// Event Operational Readiness Checklist & Health Indicator
		r.Get("/fests/{slug}/events/{eventSlug}/readiness", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			eventSlug := strings.ToLower(strings.TrimSpace(chi.URLParam(req, "eventSlug")))
			fest, access, err := festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				utils.ErrorJSON(w, http.StatusNotFound, err.Error())
				return
			}
			if access == nil {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			var (
				eventID    string
				eventName  string
				status     string
				bannerURL  *string
				regStart   *time.Time
				regEnd     *time.Time
			)
			if err := dbPool.QueryRow(ctx, `
				SELECT id::text, name, status, banner_url, reg_start, reg_end
				FROM events
				WHERE fest_id = $1::uuid AND slug = $2
			`, fest.ID, eventSlug).Scan(&eventID, &eventName, &status, &bannerURL, &regStart, &regEnd); err != nil {
				utils.ErrorJSON(w, http.StatusNotFound, "event not found")
				return
			}

			canRead := access.HasPermission(fests.PermFestEventsRead) || access.HasPermission(fests.PermFestEventsUpdate)
			if !canRead {
				var isOrg bool
				_ = dbPool.QueryRow(ctx, `
					SELECT EXISTS (
						SELECT 1 FROM event_organisers eo
						JOIN fest_members fm ON fm.id = eo.member_id
						WHERE eo.event_id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
					) OR EXISTS (
						SELECT 1 FROM events e
						JOIN fest_department_members dm ON dm.department_id = e.department_id AND dm.is_head = TRUE
						JOIN fest_members fm ON fm.id = dm.member_id
						WHERE e.id = $1::uuid AND fm.fest_id = $2::uuid AND fm.user_id = $3::uuid
					)
				`, eventID, fest.ID, userID).Scan(&isOrg)
				if !isOrg {
					utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
					return
				}
			}

			var timelineCount, pocCount, gateCount, roundCount, roundsMissingRubric, overdueTasks int
			_ = dbPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM event_timeline_items WHERE event_id = $1::uuid`, eventID).Scan(&timelineCount)
			_ = dbPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM event_pocs WHERE event_id = $1::uuid`, eventID).Scan(&pocCount)
			_ = dbPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM checkin_gates WHERE event_id = $1::uuid AND is_active = TRUE`, eventID).Scan(&gateCount)
			_ = dbPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM event_judging_rounds WHERE event_id = $1::uuid`, eventID).Scan(&roundCount)
			if roundCount > 0 {
				_ = dbPool.QueryRow(ctx, `
					SELECT COUNT(*)::int
					FROM event_judging_rounds rd
					WHERE rd.event_id = $1::uuid
					  AND NOT EXISTS (
					      SELECT 1 FROM judging_rubric_criteria c WHERE c.round_id = rd.id
					  )
				`, eventID).Scan(&roundsMissingRubric)
			}
			_ = dbPool.QueryRow(ctx, `
				SELECT COUNT(*)::int
				FROM fest_tasks
				WHERE fest_id = $1::uuid
				  AND linked_type = 'event' AND linked_id = $2::uuid
				  AND status NOT IN ('done', 'cancelled')
				  AND deadline IS NOT NULL AND deadline < CURRENT_TIMESTAMP
			`, fest.ID, eventID).Scan(&overdueTasks)

			bannerSet := bannerURL != nil && strings.TrimSpace(*bannerURL) != ""
			regConfigured := regStart != nil && regEnd != nil
			rubricOK := roundCount == 0 || roundsMissingRubric == 0

			checks := []readinessCheck{
				{Key: "banner_set", Label: "Event banner uploaded", Required: false, Passed: bannerSet},
				{Key: "timeline_exists", Label: "At least one timeline item added", Required: false, Passed: timelineCount > 0},
				{Key: "pocs_assigned", Label: "At least one POC assigned", Required: true, Passed: pocCount > 0},
				{Key: "registration_window", Label: "Registration start & end configured", Required: false, Passed: regConfigured},
				{Key: "checkin_gate", Label: "Active check-in gate linked", Required: true, Passed: gateCount > 0},
				{Key: "judging_rubric", Label: "Judging rubrics configured", Required: roundCount > 0, Passed: rubricOK},
				{Key: "overdue_tasks", Label: "No overdue linked tasks", Required: false, Passed: overdueTasks == 0},
			}

			passedCount := 0
			requiredFailed := false
			recommendedFailed := false
			for _, c := range checks {
				if c.Passed {
					passedCount++
				} else if c.Required {
					requiredFailed = true
				} else {
					recommendedFailed = true
				}
			}

			health := "ready"
			if requiredFailed {
				health = "not_ready"
			} else if recommendedFailed {
				health = "warning"
			}

			utils.JSON(w, http.StatusOK, eventReadinessResponse{
				EventID:   eventID,
				EventSlug: eventSlug,
				EventName: eventName,
				Status:    status,
				Health:    health,
				Score:     (passedCount * 100) / len(checks),
				Checks:    checks,
			})
		})

		// Fest-Wide Global Search (permission-scoped ILIKE with escaped wildcards)
		r.Get("/fests/{slug}/search", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			fest, access, err := festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				utils.ErrorJSON(w, http.StatusNotFound, err.Error())
				return
			}
			if access == nil || !fests.CanViewFest(fest, access) {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			rawQ := strings.TrimSpace(req.URL.Query().Get("q"))
			if len(rawQ) < 2 {
				utils.ErrorJSON(w, http.StatusBadRequest, "query parameter q must be at least 2 characters")
				return
			}
			limit := 20
			if lStr := req.URL.Query().Get("limit"); lStr != "" {
				if parsed, pErr := strconv.Atoi(lStr); pErr == nil && parsed > 0 && parsed <= 50 {
					limit = parsed
				}
			}
			esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(rawQ)
			pattern := "%" + esc + "%"

			type searchResult struct {
				Kind     string `json:"kind"`
				ID       string `json:"id"`
				Title    string `json:"title"`
				Subtitle string `json:"subtitle,omitempty"`
				Slug     string `json:"slug,omitempty"`
			}
			results := make([]searchResult, 0)

			// Events (visible to members)
			if rows, rErr := dbPool.Query(ctx, `
				SELECT id::text, slug, name, COALESCE(venue, '')
				FROM events
				WHERE fest_id = $1::uuid
				  AND (name ILIKE $2 ESCAPE '\' OR description ILIKE $2 ESCAPE '\' OR venue ILIKE $2 ESCAPE '\')
				  AND (status = 'published' OR $3::boolean)
				ORDER BY start_time ASC
				LIMIT $4
			`, fest.ID, pattern, access.HasPermission(fests.PermFestEventsUpdate) || access.IsOrganiser, limit); rErr == nil {
				for rows.Next() {
					var it searchResult
					it.Kind = "event"
					if sErr := rows.Scan(&it.ID, &it.Slug, &it.Title, &it.Subtitle); sErr == nil {
						results = append(results, it)
					}
				}
				rows.Close()
			}

			// Tasks
			if access.HasPermission(fests.PermFestTasksRead) || access.IsOrganiser {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT id::text, title, status
					FROM fest_tasks
					WHERE fest_id = $1::uuid
					  AND (title ILIKE $2 ESCAPE '\' OR description ILIKE $2 ESCAPE '\')
					ORDER BY updated_at DESC
					LIMIT $3
				`, fest.ID, pattern, limit); rErr == nil {
					for rows.Next() {
						var it searchResult
						it.Kind = "task"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle); sErr == nil {
							results = append(results, it)
						}
					}
					rows.Close()
				}
			}

			// Hospitality guests
			if access.HasPermission(fests.PermFestHospitalityManage) {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT id::text, name, COALESCE(organization, '')
					FROM hospitality_guests
					WHERE fest_id = $1::uuid
					  AND (name ILIKE $2 ESCAPE '\' OR organization ILIKE $2 ESCAPE '\' OR email ILIKE $2 ESCAPE '\')
					ORDER BY name ASC
					LIMIT $3
				`, fest.ID, pattern, limit); rErr == nil {
					for rows.Next() {
						var it searchResult
						it.Kind = "guest"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle); sErr == nil {
							results = append(results, it)
						}
					}
					rows.Close()
				}
			}

			// Members
			if access.HasPermission(fests.PermFestMembersRead) || access.IsOrganiser {
				if rows, rErr := dbPool.Query(ctx, `
					SELECT fm.id::text, COALESCE(NULLIF(fm.invited_name, ''), u.name, fm.email), fm.email
					FROM fest_members fm
					LEFT JOIN users u ON u.id = fm.user_id
					WHERE fm.fest_id = $1::uuid
					  AND (fm.email ILIKE $2 ESCAPE '\' OR COALESCE(fm.invited_name, '') ILIKE $2 ESCAPE '\' OR COALESCE(u.name, '') ILIKE $2 ESCAPE '\')
					ORDER BY fm.email ASC
					LIMIT $3
				`, fest.ID, pattern, limit); rErr == nil {
					for rows.Next() {
						var it searchResult
						it.Kind = "member"
						if sErr := rows.Scan(&it.ID, &it.Title, &it.Subtitle); sErr == nil {
							results = append(results, it)
						}
					}
					rows.Close()
				}
			}

			// Chat channels
			if rows, rErr := dbPool.Query(ctx, `
				SELECT id::text, slug, name, COALESCE(description, '')
				FROM chat_channels
				WHERE fest_id = $1::uuid
				  AND (name ILIKE $2 ESCAPE '\' OR description ILIKE $2 ESCAPE '\')
				ORDER BY name ASC
				LIMIT $3
			`, fest.ID, pattern, limit); rErr == nil {
				for rows.Next() {
					var it searchResult
					it.Kind = "channel"
					if sErr := rows.Scan(&it.ID, &it.Slug, &it.Title, &it.Subtitle); sErr == nil {
						results = append(results, it)
					}
				}
				rows.Close()
			}

			utils.JSON(w, http.StatusOK, map[string]any{
				"query":   rawQ,
				"count":   len(results),
				"results": results,
			})
		})

		// Unified Fest Activity Feed (backed by audit_logs)
		r.Get("/fests/{slug}/activity", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			fest, _, err := festsService.Authorize(ctx, slug, userID, fests.PermFestAuditRead)
			if err != nil {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			limit := 30
			offset := 0
			if lStr := req.URL.Query().Get("limit"); lStr != "" {
				if parsed, pErr := strconv.Atoi(lStr); pErr == nil && parsed > 0 && parsed <= 100 {
					limit = parsed
				}
			}
			if oStr := req.URL.Query().Get("offset"); oStr != "" {
				if parsed, pErr := strconv.Atoi(oStr); pErr == nil && parsed >= 0 {
					offset = parsed
				}
			}

			type activityItem struct {
				ID          string    `json:"id"`
				Action      string    `json:"action"`
				TargetType  string    `json:"target_type"`
				TargetID    *string   `json:"target_id,omitempty"`
				Description string    `json:"description"`
				ActorEmail  *string   `json:"actor_email,omitempty"`
				CreatedAt   time.Time `json:"created_at"`
			}
			items := make([]activityItem, 0)
			if rows, rErr := dbPool.Query(ctx, `
				SELECT id::text, action, target_type, target_id, description, actor_email, created_at
				FROM audit_logs
				WHERE fest_id = $1::uuid
				ORDER BY created_at DESC
				LIMIT $2 OFFSET $3
			`, fest.ID, limit, offset); rErr == nil {
				for rows.Next() {
					var it activityItem
					if sErr := rows.Scan(&it.ID, &it.Action, &it.TargetType, &it.TargetID, &it.Description, &it.ActorEmail, &it.CreatedAt); sErr == nil {
						items = append(items, it)
					}
				}
				rows.Close()
			}

			utils.JSON(w, http.StatusOK, map[string]any{
				"items":  items,
				"limit":  limit,
				"offset": offset,
			})
		})
	})
}
