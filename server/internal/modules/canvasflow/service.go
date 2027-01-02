package canvasflow

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const (
	oauthStatePrefix = "cf:oauth:state:"
	oauthStateTTL    = 10 * time.Minute
	fillLinkPrefix   = "cf:filllink:"
)

// EventCapacitySnapshot is the narrow event capacity projection returned via AutoSyncHooks.
type EventCapacitySnapshot struct {
	EventID           string
	EventSlug         string
	ParticipationMode string
	MaxCapacity       *int
	ConfirmedCount    int
}

// AutoSyncHooks are injected from bootstrap/worker so canvasflow mutates fests/events
// strictly through their own services (never raw SQL against their tables).
type AutoSyncHooks struct {
	AddFestMember        func(ctx context.Context, festSlug, actorUserID, email, name, roleID string) (resolvedUserID *string, err error)
	AddEventUser         func(ctx context.Context, festID, eventID, actorUserID, email, name string) (resolvedUserID *string, err error)
	RegisterEvent        func(ctx context.Context, festID, eventID, actorUserID, email, name string) (resolvedUserID *string, err error)
	FestSlugByID         func(ctx context.Context, festID string) (string, error)
	EventBelongsToFest   func(ctx context.Context, festID, eventID string) (bool, error)
	IsUserInTeam         func(ctx context.Context, festID string, eventID *string, teamID, userID string) (bool, error)
	IsEventOrganiser     func(ctx context.Context, festID, eventID, userID string) (bool, error)
	GetEventCapacity     func(ctx context.Context, festID, eventID string) (*EventCapacitySnapshot, error)
	RegisterSoloWithMode func(ctx context.Context, festID, eventID, actorUserID, email, name, status string) (resolvedUserID *string, err error)
	SyncEventRegEnd      func(ctx context.Context, festID, eventID string, regEnd *time.Time) error
	NotifyNeedsReconnect func(ctx context.Context, connectionID string)
	NotifySyncOutcome    func(ctx context.Context, festID string, eventID *string, formID, formTitle, actorID string, respondentUserID *string, status, detail string)
}

type Service struct {
	repo           *Repository
	client         *Client
	tokens         *TokenManager
	cipher         *TokenCipher
	festsSvc       *fests.Service
	redis          *redis.Client
	redirectURI    string
	websiteOrigin  string
	webhookSecrets []string
	hooks          AutoSyncHooks
	auditor        pkgAudit.Recorder
	logger         *slog.Logger
}

func (s *Service) WithAuditor(auditor pkgAudit.Recorder) *Service {
	s.auditor = auditor
	return s
}

func (s *Service) recordAudit(ctx context.Context, festID, actorID string, action pkgAudit.Action, targetID, desc string, meta map[string]any) {
	if s.auditor == nil {
		return
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["fest_id"] = festID
	ev, err := pkgAudit.NewEvent(action, pkgAudit.TargetType("canvasflow_form"), targetID, desc, pkgAudit.GenericModuleMetadata(meta))
	if err != nil {
		return
	}
	ev.FestID = &festID
	if actorID != "" {
		ev.Actor.ID = &actorID
	}
	_ = s.auditor.Record(ctx, ev)
}

func NewService(
	repo *Repository,
	client *Client,
	tokens *TokenManager,
	cipher *TokenCipher,
	festsSvc *fests.Service,
	redisClient *redis.Client,
	redirectURI, frontendURL string,
	webhookSecrets []string,
	logger *slog.Logger,
) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	origin := strings.TrimRight(strings.TrimSpace(frontendURL), "/")
	if u, err := url.Parse(origin); err == nil && u.Scheme != "" && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	return &Service{
		repo:           repo,
		client:         client,
		tokens:         tokens,
		cipher:         cipher,
		festsSvc:       festsSvc,
		redis:          redisClient,
		redirectURI:    redirectURI,
		websiteOrigin:  origin,
		webhookSecrets: webhookSecrets,
		logger:         logger.With(slog.String("component", "canvasflow")),
	}
}

func (s *Service) WithAutoSyncHooks(hooks AutoSyncHooks) *Service {
	s.hooks = hooks
	if s.tokens != nil && hooks.NotifyNeedsReconnect != nil {
		s.tokens.WithOnNeedsReconnect(hooks.NotifyNeedsReconnect)
	}
	return s
}

func (s *Service) WithNotificationHooks(
	onNeedsReconnect func(ctx context.Context, connectionID string),
	onSyncOutcome func(ctx context.Context, festID string, eventID *string, formID, formTitle, actorID string, respondentUserID *string, status, detail string),
) *Service {
	s.hooks.NotifyNeedsReconnect = onNeedsReconnect
	s.hooks.NotifySyncOutcome = onSyncOutcome
	if s.tokens != nil && onNeedsReconnect != nil {
		s.tokens.WithOnNeedsReconnect(onNeedsReconnect)
	}
	return s
}

func (s *Service) IsConfigured() bool {
	return s != nil && s.client != nil && s.tokens != nil && s.cipher != nil
}

func (s *Service) WebhookSecrets() []string {
	return s.webhookSecrets
}

// --- OAuth PKCE Connect / Callback / Disconnect ---


func ExtractMappedIdentity(answers []RemoteAnswer, m FieldMappings) (email, name string) {
	for _, a := range answers {
		if a.Status != "" && a.Status != "available" {
			continue
		}
		val, ok := a.Value.(string)
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		if m.EmailFieldID != "" && a.FieldID == m.EmailFieldID {
			email = strings.ToLower(val)
		}
		if m.NameFieldID != "" && a.FieldID == m.NameFieldID {
			name = val
		}
	}
	return email, name
}

func parseExternalID(ext *string) (userID, teamID *string) {
	if ext == nil || *ext == "" {
		return nil, nil
	}
	raw := *ext
	if strings.HasPrefix(raw, "u:") {
		id := strings.TrimPrefix(raw, "u:")
		if _, err := uuid.Parse(id); err == nil {
			return &id, nil
		}
	}
	if strings.HasPrefix(raw, "t:") {
		id := strings.TrimPrefix(raw, "t:")
		if _, err := uuid.Parse(id); err == nil {
			return nil, &id
		}
	}
	return nil, nil
}

func normalizeOrDefault(v, def string) string {
	t := strings.ToLower(strings.TrimSpace(v))
	if t == "" {
		return def
	}
	return t
}

func validateFormConfig(purpose, accessMode, autoSync string) error {
	if p := strings.ToLower(strings.TrimSpace(purpose)); p != "" {
		switch p {
		case PurposeRecruitment, PurposeRegistration, PurposeShortlisting, PurposeRoundSubmission, PurposeFeedback, PurposeCustom:
		default:
			return ErrInvalidPurpose
		}
	}
	if m := strings.ToLower(strings.TrimSpace(accessMode)); m != "" {
		switch m {
		case AccessModePublic, AccessModeSignedIn, AccessModeTeam, AccessModeOrganisers:
		default:
			return ErrInvalidAccessMode
		}
	}
	if a := strings.ToLower(strings.TrimSpace(autoSync)); a != "" {
		switch a {
		case AutoSyncNone, AutoSyncAddFestMember, AutoSyncAddEventUser, AutoSyncRegisterEvent:
		default:
			return ErrInvalidAutoSync
		}
	}
	return nil
}
