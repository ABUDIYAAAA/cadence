package canvasflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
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
	IsEventOrganiser     func(ctx context.Context, festID, eventID, userID string) (bool, error)
	GetEventCapacity     func(ctx context.Context, festID, eventID string) (*EventCapacitySnapshot, error)
	RegisterSoloWithMode func(ctx context.Context, festID, eventID, actorUserID, email, name, status string) (resolvedUserID *string, err error)
	SyncEventRegEnd      func(ctx context.Context, festID, eventID string, regEnd *time.Time) error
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
	logger         *slog.Logger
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
	return s
}

func (s *Service) IsConfigured() bool {
	return s != nil && s.client != nil && s.tokens != nil && s.cipher != nil
}

func (s *Service) WebhookSecrets() []string {
	return s.webhookSecrets
}

// --- OAuth PKCE Connect / Callback / Disconnect ---

func (s *Service) StartConnect(ctx context.Context, userID, scope, festSlug, returnPath string) (string, error) {
	if !s.IsConfigured() {
		return "", ErrNotConfigured
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = ConnectionScopeUser
	}
	if scope != ConnectionScopeFest && scope != ConnectionScopeUser {
		return "", ErrInvalidScope
	}

	var festID string
	if scope == ConnectionScopeFest {
		if strings.TrimSpace(festSlug) == "" {
			return "", ErrInvalidScope
		}
		fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
		if err != nil {
			return "", err
		}
		festID = fest.ID
	}

	state, err := GenerateRandomBase64URL()
	if err != nil {
		return "", err
	}
	verifier, err := GenerateRandomBase64URL()
	if err != nil {
		return "", err
	}

	payload := OAuthStatePayload{
		State:      state,
		Verifier:   verifier,
		UserID:     userID,
		Scope:      scope,
		FestSlug:   festSlug,
		FestID:     festID,
		ReturnPath: returnPath,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if s.redis == nil {
		return "", ErrNotConfigured
	}
	if err := s.redis.Set(ctx, oauthStatePrefix+state, raw, oauthStateTTL).Err(); err != nil {
		return "", fmt.Errorf("store oauth state: %w", err)
	}

	// Pass identity_provider=kael so Cadence users signed out of CanvasFlow go straight to Kael SSO.
	return s.client.BuildAuthorizeURL(s.redirectURI, DefaultOAuthScope, state, verifier, "kael")
}

func (s *Service) CompleteConnect(ctx context.Context, userID, userKaelID, state, code string) (*Connection, *OAuthStatePayload, error) {
	if !s.IsConfigured() || s.redis == nil {
		return nil, nil, ErrNotConfigured
	}
	if state == "" || code == "" {
		return nil, nil, ErrInvalidOAuthState
	}

	// Single-use state: GETDEL ensures a callback cannot be replayed.
	raw, err := s.redis.GetDel(ctx, oauthStatePrefix+state).Bytes()
	if err != nil {
		return nil, nil, ErrInvalidOAuthState
	}
	var saved OAuthStatePayload
	if err := json.Unmarshal(raw, &saved); err != nil || saved.State != state || saved.UserID != userID {
		return nil, nil, ErrInvalidOAuthState
	}

	pair, err := s.client.ExchangeCode(ctx, code, saved.Verifier, s.redirectURI)
	if err != nil {
		return nil, &saved, err
	}

	me, err := s.client.WhoConnected(ctx, pair.AccessToken)
	if err != nil {
		return nil, &saved, err
	}

	accessEnc, err := s.cipher.Encrypt(pair.AccessToken)
	if err != nil {
		return nil, &saved, err
	}
	refreshEnc, err := s.cipher.Encrypt(pair.RefreshToken)
	if err != nil {
		return nil, &saved, err
	}

	kaelMismatch := false
	if userKaelID != "" && me.KaelID != nil && *me.KaelID != "" && *me.KaelID != userKaelID {
		kaelMismatch = true
	}

	var festIDPtr *string
	if saved.FestID != "" {
		f := saved.FestID
		festIDPtr = &f
	}
	scopes := me.Scopes
	if len(scopes) == 0 {
		scopes = strings.Fields(DefaultOAuthScope)
	}

	conn, err := s.repo.CreateConnection(ctx, Connection{
		Scope:            saved.Scope,
		FestID:           festIDPtr,
		OwnerUserID:      userID,
		CanvasFlowUserID: me.UserID,
		CanvasFlowKaelID: me.KaelID,
		KaelMismatch:     kaelMismatch,
		Scopes:           scopes,
		AccessTokenEnc:   accessEnc,
		RefreshTokenEnc:  refreshEnc,
		ExpiresAt:        time.Now().UTC().Add(time.Duration(pair.ExpiresIn) * time.Second),
	})
	if err != nil {
		// Best-effort revoke if we couldn't save (e.g. already connected).
		_ = s.client.RevokeToken(ctx, pair.RefreshToken)
		return nil, &saved, err
	}
	return conn, &saved, nil
}

func (s *Service) ListConnections(ctx context.Context, userID, festSlug string) ([]Connection, error) {
	var festID *string
	if strings.TrimSpace(festSlug) != "" {
		fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if err != nil {
			return nil, err
		}
		if access != nil && access.HasPermission(fests.PermFestFormsRead) {
			festID = &fest.ID
		}
	}
	return s.repo.ListConnectionsForUserAndFest(ctx, userID, festID)
}

func (s *Service) Disconnect(ctx context.Context, userID, festSlug, connectionID string) error {
	if !s.IsConfigured() {
		return ErrNotConfigured
	}
	conn, err := s.repo.GetConnectionByID(ctx, connectionID)
	if err != nil {
		return err
	}
	if conn.Scope == ConnectionScopeUser {
		if conn.OwnerUserID != userID {
			return ErrForbidden
		}
	} else {
		if festSlug == "" {
			return ErrForbidden
		}
		fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
		if err != nil {
			return err
		}
		if conn.FestID == nil || *conn.FestID != fest.ID {
			return ErrForbidden
		}
	}

	if len(conn.RefreshTokenEnc) > 0 {
		if refreshToken, decErr := s.cipher.Decrypt(conn.RefreshTokenEnc); decErr == nil && refreshToken != "" {
			if revErr := s.client.RevokeToken(ctx, refreshToken); revErr != nil {
				s.logger.Warn("canvasflow token revoke failed; proceeding with local disconnect", slog.String("connection_id", conn.ID), slog.Any("error", revErr))
			}
		}
	}
	return s.repo.MarkConnectionDisconnected(ctx, conn.ID)
}

// --- Forms ---

func (s *Service) resolveConnectionForFest(ctx context.Context, festID, userID, requestedConnID string) (*Connection, error) {
	if requestedConnID != "" {
		conn, err := s.repo.GetConnectionByID(ctx, requestedConnID)
		if err != nil {
			return nil, err
		}
		if conn.Status != ConnectionStatusActive {
			return nil, ErrNeedsReconnect
		}
		if conn.Scope == ConnectionScopeFest && (conn.FestID == nil || *conn.FestID != festID) {
			return nil, ErrForbidden
		}
		if conn.Scope == ConnectionScopeUser && conn.OwnerUserID != userID {
			return nil, ErrForbidden
		}
		return conn, nil
	}
	conns, err := s.repo.ListConnectionsForUserAndFest(ctx, userID, &festID)
	if err != nil {
		return nil, err
	}
	// Prefer fest-level default connection, then user's personal connection.
	for i := range conns {
		if conns[i].Scope == ConnectionScopeFest && conns[i].Status == ConnectionStatusActive {
			return &conns[i], nil
		}
	}
	for i := range conns {
		if conns[i].Scope == ConnectionScopeUser && conns[i].Status == ConnectionStatusActive {
			return &conns[i], nil
		}
	}
	return nil, ErrConnectionNotFound
}

func (s *Service) ListRemoteForms(ctx context.Context, festSlug, userID, connectionID string) ([]RemoteFormSummary, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	conn, err := s.resolveConnectionForFest(ctx, fest.ID, userID, connectionID)
	if err != nil {
		return nil, err
	}
	var out []RemoteFormSummary
	err = s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
		var listErr error
		out, listErr = s.client.ListForms(ctx, tok)
		return listErr
	})
	return out, err
}

func (s *Service) shareURLFor(festSlug, formID string) string {
	return fmt.Sprintf("%s/fests/%s/forms/%s", s.websiteOrigin, url.PathEscape(festSlug), url.PathEscape(formID))
}

func (s *Service) authorizeEventFormAccess(ctx context.Context, festSlug, formID, userID, festPerm string) (*fests.Fest, *Form, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, err
	}
	if access == nil {
		return nil, nil, ErrForbidden
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, nil, err
	}
	if access.HasPermission(festPerm) {
		form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
		return fest, form, nil
	}
	if form.EventID != nil && *form.EventID != "" && s.hooks.IsEventOrganiser != nil {
		if ok, oErr := s.hooks.IsEventOrganiser(ctx, fest.ID, *form.EventID, userID); oErr == nil && ok {
			form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
			return fest, form, nil
		}
	}
	// Explicitly added viewers get full read access to this form and all of its response data.
	if festPerm == fests.PermFestFormsRead {
		if ok, vErr := s.repo.IsFormViewer(ctx, form.ID, userID); vErr == nil && ok {
			form.ShareURL = s.shareURLFor(fest.Slug, form.ID)
			return fest, form, nil
		}
	}
	return nil, nil, ErrForbidden
}

func isFormClosed(f *Form, now time.Time) bool {
	if !f.IsActive {
		return true
	}
	return f.Deadline != nil && now.After(*f.Deadline)
}

func (s *Service) decorateForm(festSlug string, f *Form) {
	f.ShareURL = s.shareURLFor(festSlug, f.ID)
	f.IsClosed = isFormClosed(f, time.Now().UTC())
}

// GetPublicForm returns safe metadata for a shareable Cadence form URL (no auth required for public forms).
func (s *Service) GetPublicForm(ctx context.Context, festSlug, formID, userID string) (*PublicFormResponse, error) {
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	return &PublicFormResponse{
		ID:         form.ID,
		FestSlug:   fest.Slug,
		FestName:   fest.Name,
		EventID:    form.EventID,
		Title:      form.Title,
		Purpose:    form.Purpose,
		AccessMode: form.AccessMode,
		IsActive:   form.IsActive,
		Deadline:   form.Deadline,
		IsClosed:   isFormClosed(form, time.Now().UTC()),
		ShareURL:   s.shareURLFor(fest.Slug, form.ID),
	}, nil
}

func (s *Service) ListForms(ctx context.Context, festSlug, userID string, eventID *string) ([]Form, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, ErrForbidden
	}
	if !access.HasPermission(fests.PermFestFormsRead) {
		// Allow event organisers to list forms attached to their own event.
		if eventID != nil && *eventID != "" && s.hooks.IsEventOrganiser != nil {
			if isOrg, oErr := s.hooks.IsEventOrganiser(ctx, fest.ID, *eventID, userID); oErr == nil && isOrg {
				forms, err := s.repo.ListFormsByFest(ctx, fest.ID, eventID)
				if err != nil {
					return nil, err
				}
				for i := range forms {
					s.decorateForm(fest.Slug, &forms[i])
				}
				return forms, nil
			}
		}
		// Otherwise return only forms explicitly shared with this viewer.
		forms, err := s.repo.ListFormsByViewer(ctx, fest.ID, userID, eventID)
		if err != nil {
			return nil, err
		}
		for i := range forms {
			s.decorateForm(fest.Slug, &forms[i])
		}
		return forms, nil
	}
	forms, err := s.repo.ListFormsByFest(ctx, fest.ID, eventID)
	if err != nil {
		return nil, err
	}
	for i := range forms {
		s.decorateForm(fest.Slug, &forms[i])
	}
	return forms, nil
}

func (s *Service) CreateOrAttachForm(ctx context.Context, festSlug, userID string, req CreateOrAttachFormRequest) (*Form, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	if err := validateFormConfig(req.Purpose, req.AccessMode, req.AutoSyncAction); err != nil {
		return nil, err
	}
	conn, err := s.resolveConnectionForFest(ctx, fest.ID, userID, req.ConnectionID)
	if err != nil {
		return nil, err
	}

	purpose := normalizeOrDefault(req.Purpose, PurposeCustom)
	accessMode := normalizeOrDefault(req.AccessMode, AccessModeSignedIn)
	autoSync := normalizeOrDefault(req.AutoSyncAction, AutoSyncNone)

	// Post-event feedback forms can only be created once the fest has been archived.
	if purpose == PurposeFeedback && fest.Status != fests.StatusArchived {
		return nil, &APIError{
			Status:  409,
			Code:    "fest_not_archived",
			Message: "post-event feedback forms can only be created after the fest is archived",
		}
	}

	var (
		remoteFormID = strings.TrimSpace(req.RemoteFormID)
		title        = strings.TrimSpace(req.Title)
		builderURL   string
		schemaJSON   json.RawMessage
		syncedAt     *time.Time
	)

	if remoteFormID == "" {
		if title == "" {
			title = "Untitled Form"
		}
		idemKey := fmt.Sprintf("cadence-%s-%s", fest.ID, uuid.NewString())
		var created *CreateRemoteFormResponse
		if err := s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
			var cErr error
			created, cErr = s.client.CreateForm(ctx, tok, idemKey, title, req.ReturnURL)
			return cErr
		}); err != nil {
			return nil, err
		}
		remoteFormID = created.ID
		title = created.Title
		builderURL = created.BuilderURL
	} else {
		if err := s.withAccessTokenRetry(ctx, conn.ID, func(tok string) error {
			raw, gErr := s.client.GetFormSchema(ctx, tok, remoteFormID)
			if gErr != nil {
				return gErr
			}
			schemaJSON = raw
			now := time.Now().UTC()
			syncedAt = &now
			if title == "" {
				var meta struct {
					Title      string `json:"title"`
					BuilderURL string `json:"builderUrl"`
				}
				if json.Unmarshal(raw, &meta) == nil {
					if meta.Title != "" {
						title = meta.Title
					}
					if meta.BuilderURL != "" {
						builderURL = meta.BuilderURL
					}
				}
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if title == "" {
			title = "Linked CanvasFlow Form"
		}
	}

	createdBy := userID
	saved, err := s.repo.CreateForm(ctx, Form{
		FestID:         fest.ID,
		EventID:        req.EventID,
		ConnectionID:   conn.ID,
		RemoteFormID:   remoteFormID,
		Title:          title,
		BuilderURL:     builderURL,
		Purpose:        purpose,
		AccessMode:     accessMode,
		IsActive:       true,
		Deadline:       req.Deadline,
		SchemaJSON:     schemaJSON,
		SchemaSyncedAt: syncedAt,
		AutoSyncAction: autoSync,
		FieldMappings:  req.FieldMappings,
		CreatedBy:      &createdBy,
	})
	if err != nil {
		return nil, err
	}
	if saved.EventID != nil && *saved.EventID != "" && saved.Deadline != nil && s.hooks.SyncEventRegEnd != nil {
		_ = s.hooks.SyncEventRegEnd(ctx, fest.ID, *saved.EventID, saved.Deadline)
	}
	s.decorateForm(fest.Slug, saved)
	return saved, nil
}

func (s *Service) UpdateForm(ctx context.Context, festSlug, formID, userID string, req UpdateFormRequest) (*Form, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	existing, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) != "" {
		existing.Title = strings.TrimSpace(*req.Title)
	}
	if req.EventID != nil {
		if strings.TrimSpace(*req.EventID) == "" {
			existing.EventID = nil
		} else {
			existing.EventID = req.EventID
		}
	}
	if req.Purpose != nil {
		if err := validateFormConfig(*req.Purpose, "", ""); err != nil {
			return nil, err
		}
		existing.Purpose = strings.ToLower(strings.TrimSpace(*req.Purpose))
	}
	if req.AccessMode != nil {
		if err := validateFormConfig("", *req.AccessMode, ""); err != nil {
			return nil, err
		}
		existing.AccessMode = strings.ToLower(strings.TrimSpace(*req.AccessMode))
	}
	if req.IsActive != nil {
		existing.IsActive = *req.IsActive
	}
	if req.Deadline != nil {
		existing.Deadline = req.Deadline
	}
	if req.AutoSyncAction != nil {
		if err := validateFormConfig("", "", *req.AutoSyncAction); err != nil {
			return nil, err
		}
		existing.AutoSyncAction = strings.ToLower(strings.TrimSpace(*req.AutoSyncAction))
	}
	if req.FieldMappings != nil {
		existing.FieldMappings = *req.FieldMappings
	}
	updated, err := s.repo.UpdateForm(ctx, *existing)
	if err != nil {
		return nil, err
	}
	if req.Deadline != nil && updated.EventID != nil && *updated.EventID != "" && s.hooks.SyncEventRegEnd != nil {
		_ = s.hooks.SyncEventRegEnd(ctx, fest.ID, *updated.EventID, updated.Deadline)
	}
	s.decorateForm(fest.Slug, updated)
	return updated, nil
}

func (s *Service) SyncFormSchema(ctx context.Context, festSlug, formID, userID string) (*Form, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var gErr error
		raw, gErr = s.client.GetFormSchema(ctx, tok, form.RemoteFormID)
		return gErr
	}); err != nil {
		return nil, err
	}
	if err := s.repo.UpdateFormSchema(ctx, form.ID, raw); err != nil {
		return nil, err
	}
	return s.repo.GetFormByID(ctx, fest.ID, form.ID)
}

// CreateFillLink generates (or serves cached) CanvasFlow fill link for a respondent.
// External IDs are strictly opaque non-PII identifiers derived from the session (never from request body).
func (s *Service) CreateFillLink(ctx context.Context, festSlug, formID, userID, teamID string) (*FillLinkResponse, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	if !form.IsActive {
		return nil, ErrFormInactive
	}
	if form.Deadline != nil && time.Now().UTC().After(*form.Deadline) {
		return nil, ErrFormClosed
	}

	var externalID string
	switch form.AccessMode {
	case AccessModePublic:
		if userID != "" {
			externalID = "u:" + userID
		} else {
			externalID = "a:" + uuid.NewString()
		}
	case AccessModeSignedIn:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		externalID = "u:" + userID
	case AccessModeTeam:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		if teamID == "" {
			return nil, ErrTeamRequired
		}
		externalID = "t:" + teamID
	case AccessModeOrganisers:
		if userID == "" {
			return nil, ErrSignInRequired
		}
		_, access, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if aErr != nil {
			return nil, aErr
		}
		if access == nil || !access.IsOrganiser {
			return nil, ErrForbidden
		}
		externalID = "u:" + userID
	default:
		return nil, ErrInvalidAccessMode
	}

	// Cache deterministic links (u:<id> / t:<id>) until 1 hour before expiry to protect API rate limits.
	cacheKey := ""
	if s.redis != nil && !strings.HasPrefix(externalID, "a:") {
		cacheKey = fillLinkPrefix + form.ID + ":" + externalID
		if raw, err := s.redis.Get(ctx, cacheKey).Bytes(); err == nil {
			var cached FillLinkResponse
			if json.Unmarshal(raw, &cached) == nil && cached.ExpiresAt.After(time.Now().UTC().Add(time.Hour)) {
				return &cached, nil
			}
		}
	}

	var link *RemoteFillLink
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var lErr error
		link, lErr = s.client.CreateFillLink(ctx, tok, form.RemoteFormID, externalID, s.websiteOrigin)
		return lErr
	}); err != nil {
		return nil, err
	}

	resp := &FillLinkResponse{
		URL:       link.URL,
		APIURL:    link.APIURL,
		ExpiresAt: link.ExpiresAt,
	}
	if cacheKey != "" {
		if ttl := time.Until(link.ExpiresAt) - time.Hour; ttl > time.Minute {
			if raw, err := json.Marshal(resp); err == nil {
				_ = s.redis.Set(ctx, cacheKey, raw, ttl).Err()
			}
		}
	}
	return resp, nil
}

// --- Responses & Shortlisting ---

func (s *Service) ListResponses(ctx context.Context, festSlug, formID, userID, shortlistFilter, syncFilter string, limit, offset int) ([]ResponseRecord, error) {
	fest, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, userID, fests.PermFestFormsRead)
	if err != nil {
		return nil, err
	}
	return s.repo.ListResponses(ctx, fest.ID, form.ID, shortlistFilter, syncFilter, limit, offset)
}

func (s *Service) UpdateResponseShortlist(ctx context.Context, festSlug, formID, responseID, userID string, req UpdateResponseShortlistRequest) (*ResponseRecord, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	status := strings.ToLower(strings.TrimSpace(req.ShortlistStatus))
	if status != ShortlistPending && status != ShortlistShortlisted && status != ShortlistWaitlisted && status != ShortlistRejected {
		return nil, ErrInvalidShortlist
	}
	return s.repo.UpdateResponseShortlist(ctx, fest.ID, formID, responseID, status, strings.TrimSpace(req.ShortlistNote))
}

func (s *Service) RetryResponseSync(ctx context.Context, festSlug, formID, responseID, userID string) (*ResponseRecord, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	rec, err := s.repo.GetResponseByID(ctx, fest.ID, formID, responseID)
	if err != nil {
		return nil, err
	}
	s.runAutoSync(ctx, form, rec)
	return s.repo.GetResponseByID(ctx, fest.ID, formID, responseID)
}

// ImportResponsesAsMembers selectively imports chosen (or shortlisted) CanvasFlow responses
// into fest_members via festsService.BulkAddMembers, supporting a default role dropdown plus
// inline per-response role overrides.
func (s *Service) ImportResponsesAsMembers(ctx context.Context, festSlug, formID, userID string, req ImportResponsesAsMembersRequest) (*ImportResponsesAsMembersResponse, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}

	recs, err := s.repo.ListResponsesForImport(ctx, fest.ID, form.ID, req.ResponseIDs, req.OnlyShortlisted)
	if err != nil {
		return nil, err
	}
	res := &ImportResponsesAsMembersResponse{TotalSelected: len(recs)}
	if len(recs) == 0 {
		return res, nil
	}

	emailField := strings.TrimSpace(req.EmailFieldID)
	if emailField == "" {
		emailField = form.FieldMappings.EmailFieldID
	}
	nameField := strings.TrimSpace(req.NameFieldID)
	if nameField == "" {
		nameField = form.FieldMappings.NameFieldID
	}
	defaultRoleID := strings.TrimSpace(req.DefaultRoleID)
	if defaultRoleID == "" {
		defaultRoleID = strings.TrimSpace(form.FieldMappings.RoleID)
	}

	mappings := FieldMappings{
		EmailFieldID: emailField,
		NameFieldID:  nameField,
	}

	items := make([]fests.BulkAddMemberItem, 0, len(recs))
	recByEmail := make(map[string]string, len(recs))
	for _, rec := range recs {
		var answers []RemoteAnswer
		_ = json.Unmarshal(rec.AnswersJSON, &answers)
		email, name := ExtractMappedIdentity(answers, mappings)
		if email == "" {
			msg := "mapped email field is empty or missing"
			_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
			res.Failed++
			res.Errors = append(res.Errors, ImportResponsesError{ResponseID: rec.ID, Reason: msg})
			continue
		}
		if name == "" {
			name = strings.Split(email, "@")[0]
		}
		roleID := resolveImportRole(rec.ID, defaultRoleID, req.RoleOverrides)
		item := fests.BulkAddMemberItem{
			Email: email,
			Name:  name,
		}
		if roleID != "" {
			r := roleID
			item.RoleID = &r
		}
		items = append(items, item)
		recByEmail[email] = rec.ID
	}

	if len(items) == 0 {
		return res, nil
	}

	bulkRes, err := s.festsSvc.BulkAddMembers(ctx, festSlug, userID, fests.BulkAddMembersRequest{Members: items})
	if err != nil {
		return nil, err
	}

	for _, m := range bulkRes.Added {
		email := strings.ToLower(strings.TrimSpace(m.Email))
		if rid, ok := recByEmail[email]; ok {
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusSynced, nil, m.UserID)
		}
		res.Added++
	}
	for _, skippedEmail := range bulkRes.Skipped {
		email := strings.ToLower(strings.TrimSpace(skippedEmail))
		if rid, ok := recByEmail[email]; ok {
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusSynced, nil, nil)
		}
		res.Skipped++
	}
	for _, bErr := range bulkRes.Errors {
		email := strings.ToLower(strings.TrimSpace(bErr.Email))
		rid := recByEmail[email]
		if rid != "" {
			reason := bErr.Reason
			_ = s.repo.UpdateResponseSyncStatus(ctx, rid, SyncStatusFailed, &reason, nil)
		}
		res.Failed++
		res.Errors = append(res.Errors, ImportResponsesError{
			ResponseID: rid,
			Email:      bErr.Email,
			Reason:     bErr.Reason,
		})
	}
	return res, nil
}

// resolveImportRole gives inline per-response override priority over the batch default role.
func resolveImportRole(responseID, defaultRoleID string, overrides map[string]string) string {
	if overrides != nil {
		if ov := strings.TrimSpace(overrides[responseID]); ov != "" {
			return ov
		}
	}
	return strings.TrimSpace(defaultRoleID)
}

// ImportResponsesToEvent imports selected (or shortlisted) CanvasFlow responses into the form's
// linked Event. For solo events with max_capacity, if importing would exceed remaining capacity
// and the caller hasn't selected enough waitlist_response_ids, it returns
// requires_waitlist_selection=true without mutating registrations so the organiser decides who
// gets waitlisted.
func (s *Service) ImportResponsesToEvent(ctx context.Context, festSlug, formID, userID string, req ImportEventResponsesRequest) (*ImportEventResponsesResponse, error) {
	fest, form, err := s.authorizeEventFormAccess(ctx, festSlug, formID, userID, fests.PermFestFormsManage)
	if err != nil {
		return nil, err
	}
	if form.EventID == nil || *form.EventID == "" {
		return nil, errors.New("form is not linked to an event")
	}
	if s.hooks.GetEventCapacity == nil {
		return nil, ErrNotConfigured
	}

	capInfo, err := s.hooks.GetEventCapacity(ctx, fest.ID, *form.EventID)
	if err != nil {
		return nil, err
	}

	recs, err := s.repo.ListResponsesForImport(ctx, fest.ID, form.ID, req.ResponseIDs, req.OnlyShortlisted)
	if err != nil {
		return nil, err
	}

	emailField := strings.TrimSpace(req.EmailFieldID)
	if emailField == "" {
		emailField = form.FieldMappings.EmailFieldID
	}
	nameField := strings.TrimSpace(req.NameFieldID)
	if nameField == "" {
		nameField = form.FieldMappings.NameFieldID
	}
	mappings := FieldMappings{EmailFieldID: emailField, NameFieldID: nameField}

	candidates := make([]EventImportCandidate, 0, len(recs))
	out := &ImportEventResponsesResponse{
		ParticipationMode: capInfo.ParticipationMode,
		MaxCapacity:       capInfo.MaxCapacity,
		ConfirmedCount:    capInfo.ConfirmedCount,
	}

	for _, rec := range recs {
		var answers []RemoteAnswer
		_ = json.Unmarshal(rec.AnswersJSON, &answers)
		email, name := ExtractMappedIdentity(answers, mappings)
		if email == "" {
			msg := "mapped email field is empty or missing"
			_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
			out.Failed++
			out.Errors = append(out.Errors, ImportResponsesError{ResponseID: rec.ID, Reason: msg})
			continue
		}
		if name == "" {
			name = strings.Split(email, "@")[0]
		}
		candidates = append(candidates, EventImportCandidate{
			ResponseID: rec.ID,
			Email:      email,
			Name:       name,
		})
	}

	if len(candidates) == 0 {
		return out, nil
	}

	waitlistSet := make(map[string]struct{}, len(req.WaitlistResponseIDs))
	for _, id := range req.WaitlistResponseIDs {
		waitlistSet[strings.TrimSpace(id)] = struct{}{}
	}

	// Capacity check for solo events: ask organiser which users to place in waitlist if over cap.
	if capInfo.ParticipationMode != "team" && capInfo.MaxCapacity != nil {
		remaining := *capInfo.MaxCapacity - capInfo.ConfirmedCount
		if remaining < 0 {
			remaining = 0
		}
		out.RemainingCapacity = &remaining

		plannedConfirmed := 0
		for _, c := range candidates {
			if _, wl := waitlistSet[c.ResponseID]; !wl {
				plannedConfirmed++
			}
		}
		if plannedConfirmed > remaining {
			out.RequiresWaitlistSelection = true
			out.OverBy = plannedConfirmed - remaining
			out.Candidates = candidates
			return out, nil
		}
	}

	for _, c := range candidates {
		_, isWaitlisted := waitlistSet[c.ResponseID]
		var (
			resolvedUID *string
			impErr      error
		)
		if capInfo.ParticipationMode == "team" {
			// Team events: add to event allowlist so participants can form teams under event preferences.
			if s.hooks.AddEventUser != nil {
				resolvedUID, impErr = s.hooks.AddEventUser(ctx, fest.ID, *form.EventID, userID, c.Email, c.Name)
			}
		} else {
			status := "confirmed"
			if isWaitlisted {
				status = "waitlisted"
			}
			if s.hooks.RegisterSoloWithMode != nil {
				resolvedUID, impErr = s.hooks.RegisterSoloWithMode(ctx, fest.ID, *form.EventID, userID, c.Email, c.Name, status)
			}
		}
		if impErr != nil {
			msg := impErr.Error()
			_ = s.repo.UpdateResponseSyncStatus(ctx, c.ResponseID, SyncStatusFailed, &msg, nil)
			out.Failed++
			out.Errors = append(out.Errors, ImportResponsesError{ResponseID: c.ResponseID, Email: c.Email, Reason: msg})
			continue
		}
		_ = s.repo.UpdateResponseSyncStatus(ctx, c.ResponseID, SyncStatusSynced, nil, resolvedUID)
		if isWaitlisted {
			out.ImportedWaitlisted++
		} else {
			out.ImportedConfirmed++
		}
	}
	return out, nil
}

// ConfirmSubmission is the instant no-webhook sync path: the browser supplies only the
// remote_response_id returned by CanvasFlow after submit, and Cadence fetches the real,
// verified response directly from CanvasFlow's API before persisting and running auto-sync.
func (s *Service) ConfirmSubmission(ctx context.Context, festSlug, formID, userID, remoteResponseID string) (*ResponseRecord, error) {
	if !s.IsConfigured() {
		return nil, ErrNotConfigured
	}
	remoteResponseID = strings.TrimSpace(remoteResponseID)
	if remoteResponseID == "" {
		return nil, ErrResponseNotFound
	}
	fest, err := s.festsSvc.GetFestPublicBySlug(ctx, festSlug)
	if err != nil {
		return nil, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return nil, err
	}
	if !form.IsActive {
		return nil, ErrFormInactive
	}
	if form.Deadline != nil && time.Now().UTC().After(*form.Deadline) {
		return nil, ErrFormClosed
	}
	if (form.AccessMode == AccessModeSignedIn || form.AccessMode == AccessModeTeam || form.AccessMode == AccessModeOrganisers) && userID == "" {
		return nil, ErrSignInRequired
	}
	if form.AccessMode == AccessModeOrganisers {
		_, access, aErr := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
		if aErr != nil {
			return nil, aErr
		}
		if access == nil || !access.IsOrganiser {
			return nil, ErrForbidden
		}
	}

	var remote *RemoteResponse
	if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
		var gErr error
		remote, gErr = s.client.GetResponse(ctx, tok, form.RemoteFormID, remoteResponseID)
		return gErr
	}); err != nil {
		return nil, err
	}
	if remote == nil {
		return nil, ErrResponseNotFound
	}
	return s.persistAndAutoSync(ctx, form, remote)
}

// SyncFormResponses pulls all responses for a single form on demand (ideal when webhooks are
// disabled or immediately after attaching an existing CanvasFlow form with historical responses).
func (s *Service) SyncFormResponses(ctx context.Context, festSlug, formID, userID string) (int, error) {
	if !s.IsConfigured() {
		return 0, ErrNotConfigured
	}
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestFormsManage)
	if err != nil {
		return 0, err
	}
	form, err := s.repo.GetFormByID(ctx, fest.ID, formID)
	if err != nil {
		return 0, err
	}

	synced := 0
	var cursor string
	for pages := 0; pages < 25; pages++ {
		var page *RemoteResponsesPage
		if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
			var pErr error
			page, pErr = s.client.ListResponses(ctx, tok, form.RemoteFormID, cursor)
			return pErr
		}); err != nil {
			return synced, err
		}
		for i := range page.Responses {
			if _, err := s.persistAndAutoSync(ctx, form, &page.Responses[i]); err == nil {
				synced++
			}
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		cursor = *page.NextCursor
	}
	return synced, nil
}

// --- Webhook Processing & Auto-Sync Pipeline ---

func (s *Service) IngestWebhook(ctx context.Context, ev *WebhookEvent, rawPayload []byte) error {
	_, err := s.repo.RecordWebhookAndEnqueueSync(ctx, ev, rawPayload)
	return err
}

// SyncRemoteResponse fetches a response from CanvasFlow, persists it into canvasflow_responses,
// and runs the form's configured automatic sync pipeline.
func (s *Service) SyncRemoteResponse(ctx context.Context, job SyncJob) error {
	forms, err := s.repo.GetFormsByRemoteID(ctx, job.RemoteFormID)
	if err != nil {
		return err
	}
	if len(forms) == 0 {
		_ = s.repo.MarkWebhookProcessed(ctx, job.EventID)
		return nil
	}

	for i := range forms {
		form := &forms[i]
		var remote *RemoteResponse
		if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
			var gErr error
			remote, gErr = s.client.GetResponse(ctx, tok, form.RemoteFormID, job.RemoteResponseID)
			return gErr
		}); err != nil {
			return err
		}
		if remote == nil {
			continue
		}
		if _, err := s.persistAndAutoSync(ctx, form, remote); err != nil {
			return err
		}
	}
	return s.repo.MarkWebhookProcessed(ctx, job.EventID)
}

func (s *Service) persistAndAutoSync(ctx context.Context, form *Form, remote *RemoteResponse) (*ResponseRecord, error) {
	answersRaw, _ := json.Marshal(remote.Answers)
	filesRaw, _ := json.Marshal(remote.Files)

	userID, teamID := parseExternalID(remote.ExternalID)
	submittedAt := remote.CreatedAt
	if submittedAt.IsZero() {
		submittedAt = time.Now().UTC()
	}

	saved, err := s.repo.UpsertResponse(ctx, ResponseRecord{
		FormID:           form.ID,
		FestID:           form.FestID,
		RemoteResponseID: remote.ID,
		ExternalID:       remote.ExternalID,
		UserID:           userID,
		TeamID:           teamID,
		AnswersJSON:      answersRaw,
		FilesJSON:        filesRaw,
		ShortlistStatus:  ShortlistPending,
		SyncStatus:       SyncStatusSkipped,
		SubmittedAt:      submittedAt,
	})
	if err != nil {
		return nil, err
	}

	if form.AutoSyncAction != "" && form.AutoSyncAction != AutoSyncNone {
		s.runAutoSync(ctx, form, saved)
		if refreshed, gErr := s.repo.GetResponseByID(ctx, form.FestID, form.ID, saved.ID); gErr == nil {
			return refreshed, nil
		}
	}
	return saved, nil
}

func (s *Service) runAutoSync(ctx context.Context, form *Form, rec *ResponseRecord) {
	if form.AutoSyncAction == "" || form.AutoSyncAction == AutoSyncNone {
		return
	}
	var answers []RemoteAnswer
	_ = json.Unmarshal(rec.AnswersJSON, &answers)

	email, name := ExtractMappedIdentity(answers, form.FieldMappings)
	if email == "" {
		msg := "auto-sync skipped: mapped email field was empty or missing"
		_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &msg, nil)
		return
	}
	if name == "" {
		name = strings.Split(email, "@")[0]
	}

	actorID := ""
	if form.CreatedBy != nil {
		actorID = *form.CreatedBy
	}

	var (
		resolvedUserID *string
		syncErr        error
	)
	switch form.AutoSyncAction {
	case AutoSyncAddFestMember:
		if s.hooks.AddFestMember != nil && s.hooks.FestSlugByID != nil {
			slug, slugErr := s.hooks.FestSlugByID(ctx, form.FestID)
			if slugErr != nil {
				syncErr = slugErr
			} else {
				resolvedUserID, syncErr = s.hooks.AddFestMember(ctx, slug, actorID, email, name, form.FieldMappings.RoleID)
			}
		}
	case AutoSyncAddEventUser:
		if form.EventID == nil || *form.EventID == "" {
			syncErr = errors.New("form is not linked to an event")
		} else if s.hooks.AddEventUser != nil {
			resolvedUserID, syncErr = s.hooks.AddEventUser(ctx, form.FestID, *form.EventID, actorID, email, name)
		}
	case AutoSyncRegisterEvent:
		if form.EventID == nil || *form.EventID == "" {
			syncErr = errors.New("form is not linked to an event")
		} else if s.hooks.RegisterEvent != nil {
			resolvedUserID, syncErr = s.hooks.RegisterEvent(ctx, form.FestID, *form.EventID, actorID, email, name)
		}
	}

	if syncErr != nil {
		errMsg := syncErr.Error()
		_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusFailed, &errMsg, nil)
		return
	}
	_ = s.repo.UpdateResponseSyncStatus(ctx, rec.ID, SyncStatusSynced, nil, resolvedUserID)
}

// RunKeepaliveAndReconcile refreshes connections idle >30 days (preventing CanvasFlow's 90-day
// disconnect) and pages through active forms to backfill any missed webhook responses.
func (s *Service) RunKeepaliveAndReconcile(ctx context.Context) {
	if !s.IsConfigured() {
		return
	}
	staleIDs, err := s.repo.ListConnectionsNeedingKeepalive(ctx, 30*24*time.Hour)
	if err != nil {
		s.logger.Warn("canvasflow keepalive query failed", slog.Any("error", err))
	} else {
		for _, id := range staleIDs {
			if _, err := s.tokens.AccessToken(ctx, id, true); err != nil {
				s.logger.Warn("canvasflow keepalive refresh failed", slog.String("connection_id", id), slog.Any("error", err))
			}
		}
	}

	forms, err := s.repo.ListActiveFormsForReconcile(ctx)
	if err != nil {
		s.logger.Warn("canvasflow reconcile forms query failed", slog.Any("error", err))
		return
	}
	for i := range forms {
		form := &forms[i]
		var cursor string
		for pages := 0; pages < 10; pages++ {
			var page *RemoteResponsesPage
			if err := s.withAccessTokenRetry(ctx, form.ConnectionID, func(tok string) error {
				var pErr error
				page, pErr = s.client.ListResponses(ctx, tok, form.RemoteFormID, cursor)
				return pErr
			}); err != nil {
				break
			}
			for j := range page.Responses {
				_, _ = s.persistAndAutoSync(ctx, form, &page.Responses[j])
			}
			if page.NextCursor == nil || *page.NextCursor == "" {
				break
			}
			cursor = *page.NextCursor
		}
	}
}

func (s *Service) withAccessTokenRetry(ctx context.Context, connectionID string, fn func(accessToken string) error) error {
	tok, err := s.tokens.AccessToken(ctx, connectionID, false)
	if err != nil {
		return err
	}
	err = fn(tok)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Status == 401 {
		tok, rErr := s.tokens.AccessToken(ctx, connectionID, true)
		if rErr != nil {
			return rErr
		}
		return fn(tok)
	}
	return err
}

// --- Helpers ---

// ExtractMappedIdentity extracts normalized email and name values from CanvasFlow answers using FieldMappings.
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
