package bootstrap

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/canvasflow"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/judging"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/realtime"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

func wireJudging(
	dbPool *pgxpool.Pool,
	festsRepo *fests.Repository,
	festsService *fests.Service,
	eventsRepo *events.Repository,
	cfRepo *canvasflow.Repository,
	notifService *notifications.Service,
	wsHub *realtime.Hub,
	auditRecorder pkgAudit.Recorder,
	appLogger *slog.Logger,
) (*judging.Repository, *judging.Handler) {
	judgingRepo := judging.NewRepository(dbPool).WithExternalReaders(judging.ExternalSeamReaders{
		IsFestJudge: func(rCtx context.Context, festID, userID string) (bool, error) {
			return festsRepo.UserHasSystemRole(rCtx, festID, userID, fests.SystemGroupJudge)
		},
		ListFestJudges: func(rCtx context.Context, festID string) ([]judging.FestJudgeMember, error) {
			members, err := festsRepo.ListMembersBySystemRole(rCtx, festID, fests.SystemGroupJudge)
			if err != nil {
				return nil, err
			}
			out := make([]judging.FestJudgeMember, 0, len(members))
			for _, m := range members {
				out = append(out, judging.FestJudgeMember{
					MemberID: m.MemberID,
					UserID:   m.UserID,
					Name:     m.Name,
					Email:    m.Email,
				})
			}
			return out, nil
		},
		ListEligibleEntries: func(rCtx context.Context, ev *judging.EventInfo) ([]judging.EligibleEntry, error) {
			snaps, err := eventsRepo.ListConfirmedEntrySnapshots(rCtx, ev.ID, ev.ParticipationMode)
			if err != nil {
				return nil, err
			}
			out := make([]judging.EligibleEntry, 0, len(snaps))
			for _, s := range snaps {
				out = append(out, judging.EligibleEntry{
					TeamID:       s.TeamID,
					TeamName:     s.TeamName,
					UserID:       s.UserID,
					UserName:     s.UserName,
					UserEmail:    s.UserEmail,
					LeaderEmail:  s.LeaderEmail,
					MemberEmails: s.MemberEmails,
				})
			}
			return out, nil
		},
		ListTeamMembersMap: func(rCtx context.Context, eventID string) (map[string][]judging.TeamMemberContact, error) {
			snaps, err := eventsRepo.ListTeamContactSnapshots(rCtx, eventID)
			if err != nil {
				return nil, err
			}
			out := make(map[string][]judging.TeamMemberContact, len(snaps))
			for tid, list := range snaps {
				for _, c := range list {
					out[tid] = append(out[tid], judging.TeamMemberContact{
						UserID:   c.UserID,
						Name:     c.Name,
						Email:    c.Email,
						IsLeader: c.IsLeader,
					})
				}
			}
			return out, nil
		},
		ListUserTeamIDsInEvent:   eventsRepo.ListUserTeamIDs,
		FormBelongsToFest:        cfRepo.FormBelongsToFest,
		FormBelongsToEvent:       cfRepo.FormBelongsToEvent,
		ListSubmittedSubjectKeys: cfRepo.ListSubmittedSubjectKeys,
		ListFormResponses: func(rCtx context.Context, festID, formID string, onlyShortlisted bool) ([]judging.FormResponseSnapshot, error) {
			rows, err := cfRepo.ListResponsesForMatching(rCtx, festID, formID, onlyShortlisted)
			if err != nil {
				return nil, err
			}
			out := make([]judging.FormResponseSnapshot, 0, len(rows))
			for _, row := range rows {
				answers := make([]judging.FormAnswer, 0, len(row.Answers))
				for _, a := range row.Answers {
					answers = append(answers, judging.FormAnswer{
						FieldID: a.FieldID,
						Status:  a.Status,
						Value:   a.Value,
					})
				}
				out = append(out, judging.FormResponseSnapshot{
					ID:              row.ID,
					ExternalID:      row.ExternalID,
					TeamID:          row.TeamID,
					UserID:          row.UserID,
					ShortlistStatus: row.ShortlistStatus,
					Answers:         answers,
				})
			}
			return out, nil
		},
	})

	auditRepo := auditMod.NewRepository(dbPool)
	judgingService := judging.NewService(judgingRepo, festsService).WithEventOrganiserChecker(
		eventsRepo.IsEventOrganiser,
	).WithRealtimePublisher(wsHub).WithAuditor(auditRecorder).WithAuditLogReader(
		func(rCtx context.Context, festID string, limit, offset int) ([]judging.JudgingAuditLogEntry, error) {
			entries, _, err := auditRepo.ListByFest(rCtx, festID, auditMod.FestLogFilter{
				ActionPrefix: "judging.",
				Limit:        limit,
				Offset:       offset,
			})
			if err != nil {
				return nil, err
			}
			out := make([]judging.JudgingAuditLogEntry, 0, len(entries))
			for _, e := range entries {
				item := judging.JudgingAuditLogEntry{
					ID:          e.ID,
					Action:      e.Action,
					TargetType:  e.TargetType,
					Description: e.Description,
					CreatedAt:   e.CreatedAt,
				}
				item.ActorID = e.ActorID
				if e.ActorEmail != nil {
					item.ActorEmail = *e.ActorEmail
				}
				item.TargetID = e.TargetID
				if len(e.Metadata) > 0 {
					var decoded any
					if json.Unmarshal(e.Metadata, &decoded) == nil {
						item.Metadata = decoded
					}
				}
				out = append(out, item)
			}
			return out, nil
		},
	).WithPanelsReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, recipients []judging.PanelsReleasedRecipient) {
			items := make([]notifications.FanoutItem, 0, len(recipients))
			for _, rec := range recipients {
				meta := notifications.JudgingReleaseMetadata{
					FestSlug:  fest.Slug,
					FestName:  fest.Name,
					EventID:   ev.ID,
					EventSlug: ev.Slug,
					EventName: ev.Name,
					RoundID:   round.ID,
					RoundName: round.Name,
					PanelName: rec.PanelName,
					Venue:     rec.Venue,
					ETA:       rec.ETA,
					Role:      rec.Role,
				}
				if round.TrackID != nil {
					meta.TrackID = *round.TrackID
					meta.TrackName = round.TrackName
				}
				title, body := notifications.FormatJudgingPanelsReleased(meta)
				rawMeta, _ := json.Marshal(meta)
				items = append(items, notifications.FanoutItem{
					UserID: rec.UserID,
					Title:  title,
					Body:   body,
					Meta:   rawMeta,
				})
			}
			if err := notifService.EnqueueFanoutItems(notifyCtx, fest.ID, notifications.TypeJudgingPanelsReleased, items); err != nil {
				appLogger.Warn("failed to enqueue judging panels released notification fan-out", slog.String("round_id", round.ID), slog.Any("error", err))
			}
		},
	).WithLeaderboardReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, userIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
			}
			if round.TrackID != nil {
				meta.TrackID = *round.TrackID
				meta.TrackName = round.TrackName
			}
			title, body := notifications.FormatJudgingLeaderboardReleased(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeJudgingLeaderboardReleased, userIDs, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue judging leaderboard released notification fan-out", slog.String("round_id", round.ID), slog.Any("error", err))
			}
		},
	).WithSubmissionFormReleasedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, userIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
			}
			if round.TrackID != nil {
				meta.TrackID = *round.TrackID
				meta.TrackName = round.TrackName
			}
			if round.FormID != nil {
				meta.FormID = *round.FormID
			}
			title, body := notifications.FormatJudgingSubmissionFormReleased(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeJudgingSubmissionFormOpen, userIDs, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue judging submission form released notification fan-out", slog.String("round_id", round.ID), slog.Any("error", err))
			}
		},
	).WithPanelJudgesAssignedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, panel *judging.Panel, judgeUserIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
				PanelName: panel.Name,
				Venue:     panel.Venue,
				Role:      "judge",
			}
			title, body := notifications.FormatJudgingPanelAssigned(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeJudgingPanelAssigned, judgeUserIDs, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue judging panel assigned notification", slog.String("panel_id", panel.ID), slog.Any("error", err))
			}
		},
	).WithScoresUnlockedNotifier(
		func(notifyCtx context.Context, fest *fests.Fest, ev *judging.EventInfo, round *judging.Round, scope, targetID, panelName string, judgeUserIDs []string) {
			meta := notifications.JudgingReleaseMetadata{
				FestSlug:  fest.Slug,
				FestName:  fest.Name,
				EventID:   ev.ID,
				EventSlug: ev.Slug,
				EventName: ev.Name,
				RoundID:   round.ID,
				RoundName: round.Name,
				PanelName: panelName,
				Role:      "judge",
			}
			title, body := notifications.FormatJudgingScoresUnlocked(meta)
			if err := notifService.EnqueueFanout(notifyCtx, fest.ID, notifications.TypeJudgingScoresUnlocked, judgeUserIDs, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue judging scores unlocked notification", slog.String("target_id", targetID), slog.Any("error", err))
			}
		},
	)

	return judgingRepo, judging.NewHandler(judgingService)
}
