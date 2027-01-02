package bootstrap

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/chat"
	"devclubxnst.com/cadence/internal/modules/checkins"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/hospitality"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/tasks"
	"devclubxnst.com/cadence/pkg/utils"
)

// hubDeps groups typed module repositories and services used by the fest hub endpoints.
// Every query stays owned by its module so schema and authorization remain single-source-of-truth.
type hubDeps struct {
	festsService    *fests.Service
	festsRepo       *fests.Repository
	eventsRepo      *events.Repository
	tasksRepo       *tasks.Repository
	judgingRepo     *judging.Repository
	checkinsRepo    *checkins.Repository
	checkinsService *checkins.Service
	hospRepo        *hospitality.Repository
	notifRepo       *notifications.Repository
	chatService     *chat.Service
	auditRepo       *auditMod.Repository
	logger          *slog.Logger
}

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

func (d hubDeps) logAndInternalError(w http.ResponseWriter, endpoint string, err error, attrs ...any) {
	if d.logger != nil {
		args := append([]any{slog.String("endpoint", endpoint), slog.Any("error", err)}, attrs...)
		d.logger.Error("hub endpoint failed", args...)
	}
	utils.ErrorJSON(w, http.StatusInternalServerError, "internal server error")
}

func (d hubDeps) writeFestErr(w http.ResponseWriter, endpoint string, err error, attrs ...any) {
	switch {
	case errors.Is(err, fests.ErrFestNotFound):
		utils.ErrorJSON(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fests.ErrForbidden):
		utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
	default:
		d.logAndInternalError(w, endpoint, err, attrs...)
	}
}

func registerHubRoutes(
	r chi.Router,
	deps hubDeps,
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
			fest, access, err := deps.festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				deps.writeFestErr(w, "me_dashboard", err, slog.String("fest_slug", slug), slog.String("user_id", userID))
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

			unread, err := deps.notifRepo.CountUnreadForFest(ctx, userID, fest.ID)
			if err != nil {
				deps.logAndInternalError(w, "me_dashboard", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			resp.UnreadNotifications = unread

			if deps.checkinsService != nil {
				ticket, tErr := deps.checkinsService.GetMyTicket(ctx, fest.Slug, userID)
				if tErr != nil && !errors.Is(tErr, checkins.ErrForbidden) && !errors.Is(tErr, fests.ErrForbidden) {
					deps.logAndInternalError(w, "me_dashboard", tErr, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
					return
				}
				if tErr == nil {
					resp.Ticket = ticket
				}
			}

			regs, err := deps.eventsRepo.ListUserDashboardRegistrations(ctx, fest.ID, userID)
			if err != nil {
				deps.logAndInternalError(w, "me_dashboard", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			for _, item := range regs {
				resp.Registrations = append(resp.Registrations, dashboardRegistration{
					ID:         item.ID,
					EventID:    item.EventID,
					EventSlug:  item.EventSlug,
					EventName:  item.EventName,
					TeamID:     item.TeamID,
					TeamName:   item.TeamName,
					Status:     item.Status,
					Attended:   item.Attended,
					AttendedAt: item.AttendedAt,
				})
			}

			teams, err := deps.eventsRepo.ListUserDashboardTeams(ctx, fest.ID, userID)
			if err != nil {
				deps.logAndInternalError(w, "me_dashboard", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			for _, item := range teams {
				resp.Teams = append(resp.Teams, dashboardTeam{
					ID:        item.ID,
					EventID:   item.EventID,
					EventSlug: item.EventSlug,
					EventName: item.EventName,
					Name:      item.Name,
					JoinCode:  item.JoinCode,
					IsLeader:  item.IsLeader,
					IsLocked:  item.IsLocked,
				})
			}

			assignedTasks, err := deps.tasksRepo.ListUserDashboardTasks(ctx, fest.ID, userID)
			if err != nil {
				deps.logAndInternalError(w, "me_dashboard", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			for _, item := range assignedTasks {
				resp.AssignedTasks = append(resp.AssignedTasks, dashboardTask{
					ID:       item.ID,
					Title:    item.Title,
					Status:   item.Status,
					Priority: item.Priority,
					Deadline: item.Deadline,
				})
			}

			if access.HasPermission(fests.PermFestJudgingScore) {
				panels, err := deps.judgingRepo.ListUserDashboardPanels(ctx, fest.ID, userID)
				if err != nil {
					deps.logAndInternalError(w, "me_dashboard", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
					return
				}
				for _, item := range panels {
					resp.JudgingPanels = append(resp.JudgingPanels, dashboardJudgingPanel{
						PanelID:   item.PanelID,
						PanelName: item.PanelName,
						Venue:     item.Venue,
						RoundID:   item.RoundID,
						RoundName: item.RoundName,
						EventID:   item.EventID,
						EventSlug: item.EventSlug,
						EventName: item.EventName,
					})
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
			fest, access, err := deps.festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				deps.writeFestErr(w, "approvals_pending", err, slog.String("fest_slug", slug), slog.String("user_id", userID))
				return
			}
			if access == nil || !fests.CanViewFest(fest, access) {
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
				evApprovals, err := deps.eventsRepo.ListPendingEventApprovals(ctx, fest.ID)
				if err != nil {
					deps.logAndInternalError(w, "approvals_pending", err, slog.String("fest_id", fest.ID))
					return
				}
				for _, it := range evApprovals {
					resp.Events = append(resp.Events, pendingApprovalItem{
						ID:          it.ID,
						Kind:        "event_publish",
						Title:       it.Name,
						Subtitle:    it.Slug,
						Status:      it.Status,
						RequestedBy: it.RequestedBy,
						CreatedAt:   it.CreatedAt,
					})
				}

				evAnnApprovals, err := deps.eventsRepo.ListPendingAnnouncementApprovals(ctx, fest.ID)
				if err != nil {
					deps.logAndInternalError(w, "approvals_pending", err, slog.String("fest_id", fest.ID))
					return
				}
				for _, it := range evAnnApprovals {
					parentID := it.EventID
					resp.EventAnnouncements = append(resp.EventAnnouncements, pendingApprovalItem{
						ID:          it.ID,
						Kind:        "event_announcement",
						Title:       it.Title,
						Subtitle:    it.EventName,
						ParentID:    &parentID,
						Status:      it.Status,
						RequestedBy: it.RequestedBy,
						CreatedAt:   it.CreatedAt,
					})
				}
			}

			if canFestAnn {
				festAnnApprovals, err := deps.festsRepo.ListPendingAnnouncementApprovals(ctx, fest.ID)
				if err != nil {
					deps.logAndInternalError(w, "approvals_pending", err, slog.String("fest_id", fest.ID))
					return
				}
				for _, it := range festAnnApprovals {
					resp.FestAnnouncements = append(resp.FestAnnouncements, pendingApprovalItem{
						ID:          it.ID,
						Kind:        "fest_announcement",
						Title:       it.Title,
						Subtitle:    it.Category,
						Status:      it.Status,
						RequestedBy: it.RequestedBy,
						CreatedAt:   it.CreatedAt,
					})
				}
			}

			if canPnL {
				taskBudgets, err := deps.tasksRepo.ListPendingBudgetApprovals(ctx, fest.ID)
				if err != nil {
					deps.logAndInternalError(w, "approvals_pending", err, slog.String("fest_id", fest.ID))
					return
				}
				for _, it := range taskBudgets {
					parentID := it.TaskID
					amt := it.Amount
					resp.TaskBudgetItems = append(resp.TaskBudgetItems, pendingApprovalItem{
						ID:          it.ID,
						Kind:        "task_budget_item",
						Title:       it.Title,
						Subtitle:    it.TaskTitle,
						ParentID:    &parentID,
						Amount:      &amt,
						Status:      it.Status,
						RequestedBy: it.RequestedBy,
						CreatedAt:   it.CreatedAt,
					})
				}

				hospBudgets, err := deps.hospRepo.ListPendingBudgetApprovals(ctx, fest.ID)
				if err != nil {
					deps.logAndInternalError(w, "approvals_pending", err, slog.String("fest_id", fest.ID))
					return
				}
				for _, it := range hospBudgets {
					parentID := it.GuestID
					amt := it.Amount
					resp.HospitalityBudgetItems = append(resp.HospitalityBudgetItems, pendingApprovalItem{
						ID:          it.ID,
						Kind:        "hospitality_budget_item",
						Title:       it.Title,
						Subtitle:    it.GuestName,
						ParentID:    &parentID,
						Amount:      &amt,
						Status:      it.Status,
						RequestedBy: it.RequestedBy,
						CreatedAt:   it.CreatedAt,
					})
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
			fest, access, err := deps.festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				deps.writeFestErr(w, "event_readiness", err, slog.String("fest_slug", slug), slog.String("user_id", userID))
				return
			}
			if access == nil || !fests.CanViewFest(fest, access) {
				utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
				return
			}

			snap, err := deps.eventsRepo.GetEventReadinessSnapshot(ctx, fest.ID, eventSlug)
			if err != nil {
				if errors.Is(err, events.ErrEventNotFound) {
					utils.ErrorJSON(w, http.StatusNotFound, "event not found")
					return
				}
				deps.logAndInternalError(w, "event_readiness", err, slog.String("fest_id", fest.ID), slog.String("event_slug", eventSlug))
				return
			}

			canRead := access.HasPermission(fests.PermFestEventsRead) || access.HasPermission(fests.PermFestEventsUpdate)
			if !canRead {
				isOrg, err := deps.eventsRepo.IsEventOrganiser(ctx, fest.ID, snap.EventID, userID)
				if err != nil {
					deps.logAndInternalError(w, "event_readiness", err, slog.String("fest_id", fest.ID), slog.String("event_id", snap.EventID))
					return
				}
				if !isOrg {
					utils.ErrorJSON(w, http.StatusForbidden, fests.ErrForbidden.Error())
					return
				}
			}

			gateCount, err := deps.checkinsRepo.CountActiveGatesForEvent(ctx, snap.EventID)
			if err != nil {
				deps.logAndInternalError(w, "event_readiness", err, slog.String("event_id", snap.EventID))
				return
			}

			rubricState, err := deps.judgingRepo.GetEventRubricReadiness(ctx, snap.EventID)
			if err != nil {
				deps.logAndInternalError(w, "event_readiness", err, slog.String("event_id", snap.EventID))
				return
			}

			overdueTasks, err := deps.tasksRepo.CountOverdueTasksForEvent(ctx, fest.ID, snap.EventID)
			if err != nil {
				deps.logAndInternalError(w, "event_readiness", err, slog.String("fest_id", fest.ID), slog.String("event_id", snap.EventID))
				return
			}

			bannerSet := snap.BannerURL != nil && strings.TrimSpace(*snap.BannerURL) != ""
			regConfigured := snap.RegStart != nil && snap.RegEnd != nil
			rubricOK := rubricState.RoundCount == 0 || rubricState.RoundsMissingRubric == 0

			checks := []readinessCheck{
				{Key: "banner_set", Label: "Event banner uploaded", Required: false, Passed: bannerSet},
				{Key: "timeline_exists", Label: "At least one timeline item added", Required: false, Passed: snap.TimelineCount > 0},
				{Key: "pocs_assigned", Label: "At least one POC assigned", Required: true, Passed: snap.POCCount > 0},
				{Key: "registration_window", Label: "Registration start & end configured", Required: false, Passed: regConfigured},
				{Key: "checkin_gate", Label: "Active check-in gate linked", Required: true, Passed: gateCount > 0},
				{Key: "judging_rubric", Label: "Judging rubrics configured", Required: rubricState.RoundCount > 0, Passed: rubricOK},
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
				EventID:   snap.EventID,
				EventSlug: eventSlug,
				EventName: snap.EventName,
				Status:    snap.Status,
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
			userEmail := ""
			if claims, hasClaims := auth.GetUserClaims(ctx); hasClaims && claims != nil {
				userEmail = claims.Email
			}
			slug := chi.URLParam(req, "slug")
			fest, access, err := deps.festsService.GetFestWithAccess(ctx, slug, userID)
			if err != nil {
				deps.writeFestErr(w, "search", err, slog.String("fest_slug", slug), slog.String("user_id", userID))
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

			// Events (enforces restricted visibility allowlists/roles, status, and organiser access)
			canReadAllEvents := access.HasPermission(fests.PermFestEventsRead) || access.HasPermission(fests.PermFestEventsUpdate)
			eventHits, err := deps.eventsRepo.SearchVisibleEvents(ctx, fest.ID, userID, userEmail, pattern, canReadAllEvents, limit)
			if err != nil {
				deps.logAndInternalError(w, "search", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			for _, it := range eventHits {
				results = append(results, searchResult{
					Kind:     "event",
					ID:       it.ID,
					Slug:     it.Slug,
					Title:    it.Name,
					Subtitle: it.Venue,
				})
			}

			// Tasks
			if access.HasPermission(fests.PermFestTasksRead) || access.IsOrganiser {
				taskHits, err := deps.tasksRepo.SearchTasks(ctx, fest.ID, pattern, limit)
				if err != nil {
					deps.logAndInternalError(w, "search", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
					return
				}
				for _, it := range taskHits {
					results = append(results, searchResult{
						Kind:     "task",
						ID:       it.ID,
						Title:    it.Title,
						Subtitle: it.Status,
					})
				}
			}

			// Hospitality guests
			if access.HasPermission(fests.PermFestHospitalityManage) {
				guestHits, err := deps.hospRepo.SearchGuests(ctx, fest.ID, pattern, limit)
				if err != nil {
					deps.logAndInternalError(w, "search", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
					return
				}
				for _, it := range guestHits {
					results = append(results, searchResult{
						Kind:     "guest",
						ID:       it.ID,
						Title:    it.Name,
						Subtitle: it.Organization,
					})
				}
			}

			// Members
			if access.HasPermission(fests.PermFestMembersRead) || access.IsOrganiser {
				memberHits, err := deps.festsRepo.SearchMembers(ctx, fest.ID, pattern, limit)
				if err != nil {
					deps.logAndInternalError(w, "search", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
					return
				}
				for _, it := range memberHits {
					results = append(results, searchResult{
						Kind:     "member",
						ID:       it.ID,
						Title:    it.Name,
						Subtitle: it.Email,
					})
				}
			}

			// Chat channels (filtered through chat.ResolveAccess so private channels are never leaked)
			channelHits, err := deps.chatService.SearchReadableChannels(ctx, fest, access, userID, pattern, limit)
			if err != nil {
				deps.logAndInternalError(w, "search", err, slog.String("fest_id", fest.ID), slog.String("user_id", userID))
				return
			}
			for _, it := range channelHits {
				results = append(results, searchResult{
					Kind:     "channel",
					ID:       it.ID,
					Slug:     it.Slug,
					Title:    it.Name,
					Subtitle: it.Description,
				})
			}

			utils.JSON(w, http.StatusOK, map[string]any{
				"query":   rawQ,
				"count":   len(results),
				"results": results,
			})
		})

		// Unified Fest Activity Feed (backed by audit.Repository)
		r.Get("/fests/{slug}/activity", func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			userID, ok := auth.GetUserID(ctx)
			if !ok || userID == "" {
				utils.ErrorJSON(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			slug := chi.URLParam(req, "slug")
			fest, _, err := deps.festsService.Authorize(ctx, slug, userID, fests.PermFestAuditRead)
			if err != nil {
				deps.writeFestErr(w, "activity", err, slog.String("fest_slug", slug), slog.String("user_id", userID))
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

			entries, _, err := deps.auditRepo.ListByFest(ctx, fest.ID, auditMod.FestLogFilter{
				Limit:  limit,
				Offset: offset,
			})
			if err != nil {
				deps.logAndInternalError(w, "activity", err, slog.String("fest_id", fest.ID))
				return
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
			items := make([]activityItem, 0, len(entries))
			for _, e := range entries {
				items = append(items, activityItem{
					ID:          e.ID,
					Action:      e.Action,
					TargetType:  e.TargetType,
					TargetID:    e.TargetID,
					Description: e.Description,
					ActorEmail:  e.ActorEmail,
					CreatedAt:   e.CreatedAt,
				})
			}

			utils.JSON(w, http.StatusOK, map[string]any{
				"items":  items,
				"limit":  limit,
				"offset": offset,
			})
		})
	})
}
