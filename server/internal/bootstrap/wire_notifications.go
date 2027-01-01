package bootstrap

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/modules/pnl"
	"devclubxnst.com/cadence/internal/modules/tasks"
)

type approverNotifierFunc func(ctx context.Context, fest *fests.Fest, meta notifications.ApprovalRequestedMetadata)

func wireNotificationsAndFinance(
	festsService *fests.Service,
	eventsService *events.Service,
	tasksService *tasks.Service,
	pnlService *pnl.Service,
	notifService *notifications.Service,
	appLogger *slog.Logger,
) approverNotifierFunc {
	tasksService.WithTaskAssignedNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		task *tasks.Task,
		assigneeUserIDs []string,
		assignedBy string,
	) {
		meta := notifications.TaskAssignedMetadata{
			TaskID:     task.ID,
			TaskTitle:  task.Title,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			Priority:   task.Priority,
			Deadline:   task.Deadline,
			AssignedBy: assignedBy,
		}
		for _, targetUserID := range assigneeUserIDs {
			if _, err := notifService.SendTaskAssigned(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send task assigned notification", slog.String("user_id", targetUserID), slog.Any("error", err))
			}
		}
	})

	festsService.WithAnnouncementNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		a *fests.Announcement,
		memberUserIDs []string,
	) {
		meta := notifications.FestAnnouncementMetadata{
			AnnouncementID: a.ID,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			Category:       a.Category,
			Title:          a.Title,
		}
		for _, targetUserID := range memberUserIDs {
			if _, err := notifService.SendFestAnnouncement(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send fest announcement notification",
					slog.String("user_id", targetUserID),
					slog.String("announcement_id", a.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	eventsService.WithAnnouncementNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		a *events.Announcement,
		participantUserIDs []string,
	) {
		meta := notifications.EventAnnouncementMetadata{
			AnnouncementID: a.ID,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			EventName:      ev.Name,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			Category:       a.Category,
			Title:          a.Title,
		}
		for _, targetUserID := range participantUserIDs {
			if _, err := notifService.SendEventAnnouncement(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send event announcement notification",
					slog.String("user_id", targetUserID),
					slog.String("announcement_id", a.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	eventsService.WithRegistrationStatusNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		reg *events.Registration,
		status string,
		reason *string,
		targetUserIDs []string,
	) {
		teamID, teamName, reasonStr := "", "", ""
		if reg.TeamID != nil {
			teamID = *reg.TeamID
		}
		if reg.TeamName != nil {
			teamName = *reg.TeamName
		}
		if reason != nil {
			reasonStr = *reason
		}
		meta := notifications.EventRegistrationStatusMetadata{
			RegistrationID: reg.ID,
			EventID:        ev.ID,
			EventSlug:      ev.Slug,
			EventName:      ev.Name,
			FestSlug:       fest.Slug,
			FestName:       fest.Name,
			TeamID:         teamID,
			TeamName:       teamName,
			Status:         status,
			Reason:         reasonStr,
		}
		for _, targetUserID := range targetUserIDs {
			if _, err := notifService.SendEventRegistrationStatus(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send registration status notification",
					slog.String("user_id", targetUserID),
					slog.String("registration_id", reg.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	notifyApprovers := func(notifyCtx context.Context, fest *fests.Fest, meta notifications.ApprovalRequestedMetadata) {
		userIDs, err := festsService.ListOwnerAndOrganiserUserIDs(notifyCtx, fest.ID)
		if err != nil {
			appLogger.Warn("failed to resolve fest approvers for notification",
				slog.String("fest_id", fest.ID),
				slog.String("kind", meta.Kind),
				slog.Any("error", err),
			)
			return
		}
		for _, targetUserID := range userIDs {
			if targetUserID == meta.RequestedBy {
				continue
			}
			if _, err := notifService.SendApprovalRequested(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send approval requested notification",
					slog.String("user_id", targetUserID),
					slog.String("kind", meta.Kind),
					slog.String("entity_id", meta.EntityID),
					slog.Any("error", err),
				)
			}
		}
	}

	festsService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, kind, entityID, title, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        kind,
			EntityID:    entityID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			RequestedBy: requestedBy,
		})
	})

	eventsService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, ev *events.Event, kind, entityID, title, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        kind,
			EntityID:    entityID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			EventSlug:   ev.Slug,
			EventName:   ev.Name,
			RequestedBy: requestedBy,
		})
	})

	tasksService.WithApprovalNotifier(func(notifyCtx context.Context, fest *fests.Fest, taskID, itemID, title string, amount float64, requestedBy string) {
		notifyApprovers(notifyCtx, fest, notifications.ApprovalRequestedMetadata{
			Kind:        "budget_item",
			EntityID:    itemID,
			Title:       title,
			FestSlug:    fest.Slug,
			FestName:    fest.Name,
			TaskID:      taskID,
			Amount:      amount,
			RequestedBy: requestedBy,
		})
	})

	eventsService.WithEventAccessNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		ev *events.Event,
		addedUserIDs []string,
	) {
		meta := notifications.EventAccessGrantedMetadata{
			EventID:    ev.ID,
			EventSlug:  ev.Slug,
			EventName:  ev.Name,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			Visibility: ev.Visibility,
		}
		for _, targetUserID := range addedUserIDs {
			if _, err := notifService.SendEventAccessGranted(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send event access granted notification",
					slog.String("user_id", targetUserID),
					slog.String("event_id", ev.ID),
					slog.Any("error", err),
				)
			}
		}
	})

	tasksService.WithTaskFinanceSync(func(
		syncCtx context.Context,
		fest *fests.Fest,
		task *tasks.Task,
		actorID string,
		proofURL *string,
		note string,
	) {
		entryType := pnl.EntryTypeExpense
		if task.BudgetType != nil && *task.BudgetType != "" {
			entryType = *task.BudgetType
		}
		var actual float64
		if task.ActualAmount != nil {
			actual = *task.ActualAmount
		}
		if err := pnlService.SyncFromTask(syncCtx, fest.ID, task.ID, entryType, task.Title, task.BudgetAmount, actual, proofURL, note, actorID); err != nil {
			appLogger.Warn("failed to sync task finance to P&L sheet", slog.String("task_id", task.ID), slog.Any("error", err))
		}
	})

	tasksService.WithBudgetPnLMerger(func(
		mergeCtx context.Context,
		tx pgx.Tx,
		festID, taskID, entryType, title string,
		amount float64,
		reason string,
		proofURL *string,
		actorID string,
	) (string, error) {
		return pnlService.CreateFromBudgetItemTx(mergeCtx, tx, festID, taskID, entryType, title, amount, reason, proofURL, actorID)
	})

	tasksService.WithCommentMentionNotifier(func(
		notifyCtx context.Context,
		fest *fests.Fest,
		taskID, taskTitle string,
		comment *tasks.Comment,
		mentionedUserIDs []string,
	) {
		snippet := comment.Body
		if len(snippet) > 120 {
			snippet = snippet[:120]
		}
		meta := notifications.TaskCommentMentionMetadata{
			TaskID:     taskID,
			TaskTitle:  taskTitle,
			CommentID:  comment.ID,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			AuthorID:   comment.AuthorID,
			AuthorName: comment.AuthorName,
			Snippet:    snippet,
		}
		for _, targetUserID := range mentionedUserIDs {
			if _, err := notifService.SendTaskCommentMention(notifyCtx, targetUserID, fest.ID, meta); err != nil {
				appLogger.Warn("failed to send comment mention notification", slog.String("user_id", targetUserID), slog.Any("error", err))
			}
		}
	})

	return notifyApprovers
}
