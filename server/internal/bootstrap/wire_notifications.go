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
		title, body := notifications.FormatTaskAssigned(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeTaskAssigned, assigneeUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue task assigned notification fan-out", slog.String("task_id", task.ID), slog.Any("error", err))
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
		title, body := notifications.FormatFestAnnouncement(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeFestAnnouncement, memberUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue fest announcement notification fan-out",
				slog.String("announcement_id", a.ID),
				slog.Any("error", err),
			)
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
		title, body := notifications.FormatEventAnnouncement(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeEventAnnouncement, participantUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue event announcement notification fan-out",
				slog.String("announcement_id", a.ID),
				slog.Any("error", err),
			)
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
		title, body := notifications.FormatEventRegistrationStatus(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeEventRegistrationStatus, targetUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue registration status notification fan-out",
				slog.String("registration_id", reg.ID),
				slog.Any("error", err),
			)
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
		targets := make([]string, 0, len(userIDs))
		for _, targetUserID := range userIDs {
			if targetUserID == meta.RequestedBy {
				continue
			}
			targets = append(targets, targetUserID)
		}
		title, body := notifications.FormatApprovalRequested(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeApprovalRequested, targets, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue approval requested notification fan-out",
				slog.String("kind", meta.Kind),
				slog.String("entity_id", meta.EntityID),
				slog.Any("error", err),
			)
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

	tasksService.WithBudgetReviewedNotifier(func(notifyCtx context.Context, fest *fests.Fest, item *tasks.BudgetItem, taskID, decision, comment, reviewerID string) {
		if item == nil || item.CreatedBy == nil || *item.CreatedBy == "" {
			return
		}
		meta := notifications.BudgetItemReviewedMetadata{
			Kind:       "budget_item",
			EntityID:   item.ID,
			ParentID:   taskID,
			Title:      item.Title,
			FestSlug:   fest.Slug,
			FestName:   fest.Name,
			Amount:     item.Amount,
			Status:     decision,
			Comment:    comment,
			ReviewedBy: reviewerID,
		}
		title, body := notifications.FormatBudgetItemReviewed(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeBudgetItemReviewed, []string{*item.CreatedBy}, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue task budget review notification",
				slog.String("budget_item_id", item.ID),
				slog.Any("error", err),
			)
		}
	})

	tasksService.WithTaskUnassignedNotifier(func(notifyCtx context.Context, fest *fests.Fest, task *tasks.Task, removedUserIDs []string, actorID string) {
		if len(removedUserIDs) == 0 {
			return
		}
		meta := notifications.TaskUnassignedMetadata{
			TaskID:    task.ID,
			TaskTitle: task.Title,
			FestSlug:  fest.Slug,
			FestName:  fest.Name,
			RemovedBy: actorID,
		}
		title, body := notifications.FormatTaskUnassigned(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeTaskUnassigned, removedUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue task unassigned notification",
				slog.String("task_id", task.ID),
				slog.Any("error", err),
			)
		}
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
		title, body := notifications.FormatEventAccessGranted(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeEventAccessGranted, addedUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue event access granted notification fan-out",
				slog.String("event_id", ev.ID),
				slog.Any("error", err),
			)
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
		title, body := notifications.FormatTaskCommentMention(meta)
		if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeTaskCommentMention, mentionedUserIDs, title, body, meta); err != nil {
			appLogger.Warn("failed to enqueue comment mention notification fan-out",
				slog.String("task_id", taskID),
				slog.String("comment_id", comment.ID),
				slog.Any("error", err),
			)
		}
	})

	return notifyApprovers
}
