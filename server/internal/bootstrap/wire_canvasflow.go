package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/canvasflow"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/notifications"
	"devclubxnst.com/cadence/internal/outbox"
)

// NewCanvasFlowService constructs the canonical canvasflow repository & service with all
// AutoSyncHooks and notification hooks wired through fests, events, and notifications so
// API and worker processes behave identically (V2-HIGH-05).
func NewCanvasFlowService(
	cfg *config.Config,
	dbPool *pgxpool.Pool,
	outboxWriter *outbox.Writer,
	redisClient *redis.Client,
	festsRepo *fests.Repository,
	festsService *fests.Service,
	eventsRepo *events.Repository,
	notifService *notifications.Service,
	appLogger *slog.Logger,
) (*canvasflow.Repository, *canvasflow.Service) {
	cfRepo := canvasflow.NewRepository(dbPool, outboxWriter)
	var cfClient *canvasflow.Client
	var cfTokens *canvasflow.TokenManager
	var cfCipher *canvasflow.TokenCipher
	if cfg.CanvasFlowEnabled() {
		if cfg.IsProduction() && cfg.CanvasFlowTokenEncKey == "" {
			appLogger.Warn("CANVASFLOW_TOKEN_ENC_KEY not set in production; falling back to SHA-256 derived from COOKIE_SECRET — configure a dedicated 32-byte key")
		}
		var cErr error
		cfCipher, cErr = canvasflow.NewTokenCipher(cfg.CanvasFlowTokenEncryptionKey())
		if cErr != nil {
			appLogger.Warn("canvasflow disabled: invalid token encryption key", slog.Any("error", cErr))
		} else {
			cfClient = canvasflow.NewClient(cfg.GetCanvasFlowAPIOrigin(), cfg.CanvasFlowClientID, cfg.CanvasFlowClientSecret)
			cfTokens = canvasflow.NewTokenManager(dbPool, cfClient, cfCipher)
		}
	}
	resolveParticipantGroups := func(hookCtx context.Context, festID string) ([]string, error) {
		pid, err := festsRepo.GetSystemGroupID(hookCtx, festID, fests.SystemGroupParticipant)
		if err != nil {
			return nil, err
		}
		return []string{pid}, nil
	}
	ensureFestMemberAndResolveUID := func(hookCtx context.Context, festID, slug, actorUserID, email, name string, groupIDs []string) (*string, error) {
		nameCopy := name
		m, err := festsService.AddMember(hookCtx, slug, actorUserID, fests.AddMemberRequest{
			Email:    email,
			Name:     &nameCopy,
			GroupIDs: groupIDs,
		})
		if err == nil && m != nil {
			return m.UserID, nil
		}
		if errors.Is(err, fests.ErrMemberAlreadyExists) {
			var uid *string
			if qErr := dbPool.QueryRow(hookCtx, `
				SELECT COALESCE(fm.user_id::text, u.id::text)
				FROM fest_members fm
				LEFT JOIN users u ON LOWER(u.email) = LOWER(fm.email)
				WHERE fm.fest_id = $1::uuid AND LOWER(fm.email) = LOWER($2)
				LIMIT 1
			`, festID, email).Scan(&uid); qErr == nil {
				return uid, nil
			}
			return nil, nil
		}
		return nil, err
	}
	cfService := canvasflow.NewService(
		cfRepo,
		cfClient,
		cfTokens,
		cfCipher,
		festsService,
		redisClient,
		cfg.GetCanvasFlowRedirectURI(),
		cfg.FrontendURL,
		cfg.CanvasFlowWebhookSecretList(),
		appLogger,
	).WithAutoSyncHooks(canvasflow.AutoSyncHooks{
		FestSlugByID:       festsRepo.GetSlugByID,
		EventBelongsToFest: eventsRepo.EventBelongsToFest,
		IsUserInTeam:       eventsRepo.IsUserMemberOfTeam,
		AddFestMember: func(hookCtx context.Context, festSlug, actorUserID, email, name, roleID string) (*string, error) {
			fest, err := festsRepo.GetFestBySlug(hookCtx, festSlug)
			if err != nil {
				return nil, err
			}
			var groupIDs []string
			if roleID != "" {
				groupIDs = []string{roleID}
			} else {
				groupIDs, err = resolveParticipantGroups(hookCtx, fest.ID)
				if err != nil {
					return nil, err
				}
			}
			return ensureFestMemberAndResolveUID(hookCtx, fest.ID, festSlug, actorUserID, email, name, groupIDs)
		},
		AddEventUser: func(hookCtx context.Context, festID, eventID, actorUserID, email, name string) (*string, error) {
			slug, err := festsRepo.GetSlugByID(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			participantGroups, err := resolveParticipantGroups(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			resolvedUID, err := ensureFestMemberAndResolveUID(hookCtx, festID, slug, actorUserID, email, name, participantGroups)
			if err != nil {
				return nil, err
			}
			if err := eventsRepo.UpsertAllowlistUserFromImport(hookCtx, festID, eventID, resolvedUID, email); err != nil {
				return nil, err
			}
			return resolvedUID, nil
		},
		RegisterEvent: func(hookCtx context.Context, festID, eventID, actorUserID, email, name string) (*string, error) {
			slug, err := festsRepo.GetSlugByID(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			participantGroups, err := resolveParticipantGroups(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			resolvedUID, err := ensureFestMemberAndResolveUID(hookCtx, festID, slug, actorUserID, email, name, participantGroups)
			if err != nil {
				return nil, err
			}
			info, capErr := eventsRepo.GetEventCapacityInfo(hookCtx, festID, eventID)
			if capErr != nil || info == nil {
				return nil, fmt.Errorf("resolve event capacity: %w", capErr)
			}
			if info.ParticipationMode == "team" {
				return nil, fmt.Errorf("cannot auto-register solo CanvasFlow submission into team-mode event %s", info.EventSlug)
			}
			// UpsertSoloRegistrationFromImport locks the event FOR UPDATE and atomically enforces
			// max_capacity + waitlist_enabled (SYS-HIGH-17).
			if err := eventsRepo.UpsertSoloRegistrationFromImport(hookCtx, festID, eventID, resolvedUID, email, "confirmed", actorUserID); err != nil {
				return nil, err
			}
			return resolvedUID, nil
		},
		IsEventOrganiser: eventsRepo.IsEventOrganiser,
		GetEventCapacity: func(hookCtx context.Context, festID, eventID string) (*canvasflow.EventCapacitySnapshot, error) {
			info, err := eventsRepo.GetEventCapacityInfo(hookCtx, festID, eventID)
			if err != nil {
				return nil, err
			}
			return &canvasflow.EventCapacitySnapshot{
				EventID:           info.EventID,
				EventSlug:         info.EventSlug,
				ParticipationMode: info.ParticipationMode,
				MaxCapacity:       info.MaxCapacity,
				ConfirmedCount:    info.ConfirmedCount,
			}, nil
		},
		RegisterSoloWithMode: func(hookCtx context.Context, festID, eventID, actorUserID, email, name, status string) (*string, error) {
			slug, err := festsRepo.GetSlugByID(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			participantGroups, err := resolveParticipantGroups(hookCtx, festID)
			if err != nil {
				return nil, err
			}
			resolvedUID, err := ensureFestMemberAndResolveUID(hookCtx, festID, slug, actorUserID, email, name, participantGroups)
			if err != nil {
				return nil, err
			}
			if err := eventsRepo.UpsertSoloRegistrationFromImport(hookCtx, festID, eventID, resolvedUID, email, status, actorUserID); err != nil {
				return nil, err
			}
			return resolvedUID, nil
		},
		SyncEventRegEnd: func(hookCtx context.Context, festID, eventID string, regEnd *time.Time) error {
			return eventsRepo.SyncEventRegEnd(hookCtx, festID, eventID, regEnd)
		},
	})
	if outboxWriter != nil {
		cfService.WithAuditor(audit.NewOutboxRecorder(outboxWriter))
	}
	if notifService != nil {
		wireCanvasFlowNotificationHooks(cfService, dbPool, festsRepo, notifService, appLogger)
	}
	return cfRepo, cfService
}

func wireCanvasFlowNotificationHooks(
	cfService *canvasflow.Service,
	dbPool *pgxpool.Pool,
	festsRepo *fests.Repository,
	notifService *notifications.Service,
	appLogger *slog.Logger,
) {
	if appLogger == nil {
		appLogger = slog.Default()
	}
	cfService.WithNotificationHooks(
		func(notifyCtx context.Context, connectionID string) {
			if dbPool == nil {
				return
			}
			var festID, festSlug, festName, ownerUserID string
			err := dbPool.QueryRow(notifyCtx, `
				SELECT c.fest_id::text, f.slug, f.name, COALESCE(c.owner_user_id::text, f.owner_id::text, '')
				FROM canvasflow_connections c
				JOIN fests f ON f.id = c.fest_id
				WHERE c.id = $1::uuid AND c.fest_id IS NOT NULL
			`, connectionID).Scan(&festID, &festSlug, &festName, &ownerUserID)
			if err != nil {
				appLogger.Warn("failed to load canvasflow connection for needs_reconnect notification",
					slog.String("connection_id", connectionID),
					slog.Any("error", err),
				)
				return
			}
			if ownerUserID == "" {
				return
			}
			meta := notifications.CanvasFlowAlertMetadata{
				Kind:         "needs_reconnect",
				FestSlug:     festSlug,
				FestName:     festName,
				ConnectionID: connectionID,
			}
			title, body := notifications.FormatCanvasFlowAlert(meta)
			if err := notifService.EnqueueFanout(notifyCtx, festID, notifications.TypeCanvasFlowAlert, []string{ownerUserID}, title, body, meta); err != nil {
				appLogger.Warn("failed to enqueue canvasflow needs_reconnect notification", slog.String("connection_id", connectionID), slog.Any("error", err))
			}
		},
		func(notifyCtx context.Context, festID string, eventID *string, formID, formTitle, actorID string, respondentUserID *string, status, detail string) {
			slug, _ := festsRepo.GetSlugByID(notifyCtx, festID)
			evID := ""
			if eventID != nil {
				evID = *eventID
			}
			if status == canvasflow.SyncStatusFailed {
				if actorID == "" {
					return
				}
				meta := notifications.CanvasFlowAlertMetadata{
					Kind:      "sync_failed",
					FestSlug:  slug,
					FormID:    formID,
					FormTitle: formTitle,
					EventID:   evID,
					Message:   detail,
				}
				title, body := notifications.FormatCanvasFlowAlert(meta)
				if err := notifService.EnqueueFanout(notifyCtx, festID, notifications.TypeCanvasFlowAlert, []string{actorID}, title, body, meta); err != nil {
					appLogger.Warn("failed to enqueue canvasflow sync_failed notification", slog.String("form_id", formID), slog.Any("error", err))
				}
				return
			}
			if status == canvasflow.SyncStatusSynced && respondentUserID != nil && *respondentUserID != "" {
				meta := notifications.CanvasFlowAlertMetadata{
					Kind:      "auto_registered",
					FestSlug:  slug,
					FormID:    formID,
					FormTitle: formTitle,
					EventID:   evID,
				}
				title, body := notifications.FormatCanvasFlowAlert(meta)
				if err := notifService.EnqueueFanout(notifyCtx, festID, notifications.TypeCanvasFlowAlert, []string{*respondentUserID}, title, body, meta); err != nil {
					appLogger.Warn("failed to enqueue canvasflow auto_registered notification", slog.String("form_id", formID), slog.Any("error", err))
				}
			}
		},
	)
}

func wireCanvasFlow(
	cfg *config.Config,
	dbPool *pgxpool.Pool,
	outboxWriter *outbox.Writer,
	redisClient *redis.Client,
	festsRepo *fests.Repository,
	festsService *fests.Service,
	eventsRepo *events.Repository,
	notifService *notifications.Service,
	appLogger *slog.Logger,
) (*canvasflow.Repository, *canvasflow.Handler) {
	cfRepo, cfService := NewCanvasFlowService(cfg, dbPool, outboxWriter, redisClient, festsRepo, festsService, eventsRepo, notifService, appLogger)
	return cfRepo, canvasflow.NewHandler(cfService, cfg.FrontendURL)
}
