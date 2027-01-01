package canvasflow

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"devclubxnst.com/cadence/internal/modules/fests"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTokenCipher_RoundTripAndTamperDetection(t *testing.T) {
	if _, err := NewTokenCipher([]byte("too-short")); err == nil {
		t.Fatal("expected error for non-32-byte key")
	}

	key := bytes.Repeat([]byte{0x42}, 32)
	cipher, err := NewTokenCipher(key)
	if err != nil {
		t.Fatalf("NewTokenCipher: %v", err)
	}

	ct1, err := cipher.Encrypt("cf_access_secret_token")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	ct2, err := cipher.Encrypt("cf_access_secret_token")
	if err != nil {
		t.Fatalf("Encrypt 2: %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("expected random nonces to produce distinct ciphertexts")
	}

	plain, err := cipher.Decrypt(ct1)
	if err != nil || plain != "cf_access_secret_token" {
		t.Fatalf("Decrypt = (%q, %v), want (%q, nil)", plain, err, "cf_access_secret_token")
	}

	// Flip a byte in ciphertext to verify GCM authentication rejects tampering.
	ct1[len(ct1)-1] ^= 0xff
	if _, err := cipher.Decrypt(ct1); err == nil {
		t.Fatal("expected tampered ciphertext to fail decryption")
	}
}

func TestBuildAuthorizeURL_AndPKCE(t *testing.T) {
	client := NewClient("https://api.canvasflow.devclubxnst.com/", "cid_123", "csec_456")
	rawURL, err := client.BuildAuthorizeURL("https://cadence.example.com/api/v3/canvasflow/callback", DefaultOAuthScope, "st_1", "ver_1", "kael")
	if err != nil {
		t.Fatalf("BuildAuthorizeURL: %v", err)
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	q := parsed.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "cid_123" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected authorize query: %v", q)
	}
	if q.Get("code_challenge") != PKCEChallenge("ver_1") {
		t.Fatalf("code_challenge mismatch")
	}
	if q.Get("identity_provider") != "kael" {
		t.Fatalf("expected identity_provider=kael, got %q", q.Get("identity_provider"))
	}
}

func TestVerifyWebhookSignature_AndChallenge(t *testing.T) {
	now := time.Unix(1700000000, 0)
	ts := fmt.Sprintf("%d", now.Unix())
	body := []byte(`{"id":"evt_1","type":"response.created","data":{"formId":"f1","responseId":"r1"}}`)

	sign := func(secret, timestamp string, payload []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(timestamp + "." + string(payload)))
		return "v1=0123456789abcdef:" + hex.EncodeToString(mac.Sum(nil))
	}

	h := http.Header{}
	h.Set("CanvasFlow-Timestamp", ts)
	h.Set("CanvasFlow-Signature", sign("secret_new", ts, body))

	// Multi-secret rotation: second secret matches.
	if !VerifyWebhookSignature(h, body, []string{"secret_old", "secret_new"}, now) {
		t.Fatal("expected valid signature with rotated secret")
	}
	// Wrong secret fails.
	if VerifyWebhookSignature(h, body, []string{"wrong_secret"}, now) {
		t.Fatal("expected wrong secret to fail")
	}
	// Replay outside 300s window fails.
	if VerifyWebhookSignature(h, body, []string{"secret_new"}, now.Add(301*time.Second)) {
		t.Fatal("expected expired timestamp to fail")
	}

	// Challenge extraction.
	ch, ok := ExtractWebhookChallenge([]byte(`{"challenge":"cf_challenge_abc123-xyz"}`))
	if !ok || ch != "cf_challenge_abc123-xyz" {
		t.Fatalf("ExtractWebhookChallenge = (%q, %v), want (cf_challenge_abc123-xyz, true)", ch, ok)
	}
}

func TestClient_TokenRefreshErrorsAndCreateForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			_ = r.ParseForm()
			rt := r.FormValue("refresh_token")
			switch rt {
			case "busy":
				w.Header().Set("Retry-After", "45")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			case "revoked":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			default:
				_, _ = w.Write([]byte(`{"access_token":"at_new","refresh_token":"rt_new","expires_in":3600}`))
			}
		case "/api/v1/forms":
			if r.Header.Get("Idempotency-Key") == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"idempotency_key_required"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"form_1","title":"HackX","builderUrl":"https://cf.example/builder/form_1"}`))
		case "/api/v1/forms/form_1/fill-links":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"form_requires_sign_in","requestId":"req_1"}`))
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "cid", "csec")
	ctx := context.Background()

	// 429 must NOT trigger reconnect and must preserve Retry-After.
	if _, err := client.RefreshToken(ctx, "busy"); err == nil {
		t.Fatal("expected error on 429")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Reconnect || apiErr.RetryAfter != 45 {
			t.Fatalf("unexpected 429 error: %+v", apiErr)
		}
	}

	// invalid_grant MUST set Reconnect = true.
	if _, err := client.RefreshToken(ctx, "revoked"); err == nil {
		t.Fatal("expected error on invalid_grant")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || !apiErr.Reconnect {
			t.Fatalf("expected Reconnect=true on invalid_grant, got %+v", apiErr)
		}
	}

	// CreateForm sends Idempotency-Key.
	created, err := client.CreateForm(ctx, "at_new", "event-1", "HackX", "")
	if err != nil || created.ID != "form_1" || !strings.Contains(created.BuilderURL, "form_1") {
		t.Fatalf("CreateForm = (%+v, %v)", created, err)
	}

	// CreateFillLink surfaces form_requires_sign_in cleanly.
	if _, err := client.CreateFillLink(ctx, "at_new", "form_1", "u:123", "https://cadence.example"); err == nil {
		t.Fatal("expected error on 409")
	} else {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "form_requires_sign_in" {
			t.Fatalf("unexpected fill-link error: %+v", apiErr)
		}
	}
}

func TestExtractMappedIdentity_AndExternalID(t *testing.T) {
	answers := []RemoteAnswer{
		{FieldID: "f_email", Status: "available", Value: "  Bella@Example.COM "},
		{FieldID: "f_name", Status: "available", Value: "  Bella Chen  "},
		{FieldID: "f_other", Status: "unavailable", Value: "ignored"},
	}
	email, name := ExtractMappedIdentity(answers, FieldMappings{
		EmailFieldID: "f_email",
		NameFieldID:  "f_name",
	})
	if email != "bella@example.com" || name != "Bella Chen" {
		t.Fatalf("got (%q, %q), want (bella@example.com, Bella Chen)", email, name)
	}

	uExt := "u:550e8400-e29b-41d4-a716-446655440000"
	uid, tid := parseExternalID(&uExt)
	if uid == nil || *uid != "550e8400-e29b-41d4-a716-446655440000" || tid != nil {
		t.Fatalf("unexpected user externalID parse: uid=%v tid=%v", uid, tid)
	}

	tExt := "t:550e8400-e29b-41d4-a716-446655440001"
	uid, tid = parseExternalID(&tExt)
	if tid == nil || *tid != "550e8400-e29b-41d4-a716-446655440001" || uid != nil {
		t.Fatalf("unexpected team externalID parse: uid=%v tid=%v", uid, tid)
	}

	anon := "a:550e8400-e29b-41d4-a716-446655440002"
	uid, tid = parseExternalID(&anon)
	if uid != nil || tid != nil {
		t.Fatalf("expected nil user/team for anonymous externalID, got uid=%v tid=%v", uid, tid)
	}
}

func TestResolveImportRole_OverridePrecedence(t *testing.T) {
	overrides := map[string]string{
		"resp-1": "role-volunteer",
		"resp-2": "   ",
	}
	if got := resolveImportRole("resp-1", "role-participant", overrides); got != "role-volunteer" {
		t.Fatalf("got %q, want role-volunteer", got)
	}
	if got := resolveImportRole("resp-2", "role-participant", overrides); got != "role-participant" {
		t.Fatalf("expected blank override to fall back to default, got %q", got)
	}
	if got := resolveImportRole("resp-3", "role-participant", overrides); got != "role-participant" {
		t.Fatalf("got %q, want role-participant", got)
	}
	if got := resolveImportRole("resp-3", "", nil); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestExecuteAutoSyncHook_MissingHooksFailExplicitly(t *testing.T) {
	eventID := "evt-1"
	svc := &Service{}

	cases := []struct {
		name   string
		form   *Form
		expect string
	}{
		{
			name:   "add_fest_member missing hook",
			form:   &Form{FestID: "fest-1", AutoSyncAction: AutoSyncAddFestMember},
			expect: "auto-sync hook not configured for add_fest_member",
		},
		{
			name:   "add_event_user missing hook",
			form:   &Form{FestID: "fest-1", EventID: &eventID, AutoSyncAction: AutoSyncAddEventUser},
			expect: "auto-sync hook not configured for add_event_user",
		},
		{
			name:   "register_event missing hook",
			form:   &Form{FestID: "fest-1", EventID: &eventID, AutoSyncAction: AutoSyncRegisterEvent},
			expect: "auto-sync hook not configured for register_event",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uid, err := svc.executeAutoSyncHook(context.Background(), tc.form, "actor-1", "a@example.com", "Alice")
			if uid != nil {
				t.Fatalf("expected nil userID, got %v", *uid)
			}
			if err == nil || !strings.Contains(err.Error(), tc.expect) {
				t.Fatalf("got err=%v, want substring %q", err, tc.expect)
			}
		})
	}
}

func TestValidateEventInFest_RejectsCrossTenantAndNilHook(t *testing.T) {
	evID := "event-in-fest-b"

	// Fails closed when hook is nil.
	nilHookSvc := &Service{}
	if err := nilHookSvc.validateEventInFest(context.Background(), "fest-a", &evID); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("expected ErrInvalidEvent when EventBelongsToFest is nil, got %v", err)
	}

	// Allows nil/blank eventID (fest-level form).
	if err := nilHookSvc.validateEventInFest(context.Background(), "fest-a", nil); err != nil {
		t.Fatalf("expected nil for fest-level form, got %v", err)
	}

	// Rejects event belonging to another fest.
	svc := &Service{
		hooks: AutoSyncHooks{
			EventBelongsToFest: func(_ context.Context, festID, eventID string) (bool, error) {
				return festID == "fest-b" && eventID == "event-in-fest-b", nil
			},
		},
	}
	if err := svc.validateEventInFest(context.Background(), "fest-a", &evID); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("AUD-003: expected ErrInvalidEvent for cross-tenant event_id, got %v", err)
	}
	if err := svc.validateEventInFest(context.Background(), "fest-b", &evID); err != nil {
		t.Fatalf("expected valid same-fest event_id to pass, got %v", err)
	}
}

func TestAuthorizeAutoSyncConfig_PreventsConfusedDeputy(t *testing.T) {
	svc := &Service{}
	formMgrOnly := &fests.MemberAccess{
		IsOwner:     false,
		IsOrganiser: false,
		Permissions: map[string]bool{fests.PermFestFormsManage: true},
	}

	// Non-auto-sync forms are allowed with only fest.forms.manage.
	if err := svc.authorizeAutoSyncConfig(context.Background(), "fest-1", formMgrOnly, AutoSyncNone, ""); err != nil {
		t.Fatalf("expected AutoSyncNone to be allowed, got %v", err)
	}

	// All auto-sync actions that create/register members MUST require fest.members.add.
	for _, action := range []string{AutoSyncAddFestMember, AutoSyncAddEventUser, AutoSyncRegisterEvent} {
		if err := svc.authorizeAutoSyncConfig(context.Background(), "fest-1", formMgrOnly, action, ""); !errors.Is(err, ErrForbidden) {
			t.Fatalf("AUD-004: expected ErrForbidden for %q without fest.members.add, got %v", action, err)
		}
	}

	// Caller with fest.members.add but empty roleID (defaults to participant) is allowed.
	memberAdder := &fests.MemberAccess{
		IsOwner:     false,
		IsOrganiser: false,
		Permissions: map[string]bool{fests.PermFestFormsManage: true, fests.PermFestMembersAdd: true},
	}
	if err := svc.authorizeAutoSyncConfig(context.Background(), "fest-1", memberAdder, AutoSyncAddFestMember, ""); err != nil {
		t.Fatalf("expected caller with fest.members.add and empty roleID to be allowed, got %v", err)
	}

	// Non-owner specifying explicit roleID without festsSvc dominance verifier fails closed.
	if err := svc.authorizeAutoSyncConfig(context.Background(), "fest-1", memberAdder, AutoSyncAddFestMember, "role-org"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden when non-owner sets explicit roleID without dominance check, got %v", err)
	}

	// Fest owner can configure any roleID (festsSvc still validates owner role exclusion in AddMember).
	owner := &fests.MemberAccess{IsOwner: true}
	if err := svc.authorizeAutoSyncConfig(context.Background(), "fest-1", owner, AutoSyncAddFestMember, "role-org"); err != nil {
		t.Fatalf("expected owner to be allowed, got %v", err)
	}
}

func TestVerifySubmissionOwnership_BlocksCrossUser(t *testing.T) {
	const (
		uidA = "550e8400-e29b-41d4-a716-446655440000"
		uidB = "550e8400-e29b-41d4-a716-446655440099"
		tid1 = "550e8400-e29b-41d4-a716-446655440001"
	)
	userA := "u:" + uidA
	team1 := "t:" + tid1

	// Public forms allow confirmation (handler strips all PII/notes).
	if err := verifySubmissionOwnership(AccessModePublic, "", &userA, nil); err != nil {
		t.Fatalf("expected public form confirmation to be allowed, got %v", err)
	}

	// Signed-in and organisers forms reject User B confirming User A's response.
	for _, mode := range []string{AccessModeSignedIn, AccessModeOrganisers} {
		if err := verifySubmissionOwnership(mode, uidB, &userA, nil); !errors.Is(err, ErrForbidden) {
			t.Fatalf("AUD-005: expected ErrForbidden for user-b confirming user-a on %s, got %v", mode, err)
		}
		if err := verifySubmissionOwnership(mode, uidA, &userA, nil); err != nil {
			t.Fatalf("expected owner of response to succeed on %s, got %v", mode, err)
		}
		if err := verifySubmissionOwnership(mode, uidB, nil, nil); !errors.Is(err, ErrForbidden) {
			t.Fatalf("expected missing external_id to be rejected on %s, got %v", mode, err)
		}
	}

	// Team form rejects unauthenticated, unrelated user-id externalIDs, nil checker, and non-team members.
	if err := verifySubmissionOwnership(AccessModeTeam, "", &team1, nil); !errors.Is(err, ErrSignInRequired) {
		t.Fatalf("expected ErrSignInRequired for unauthenticated team form confirm, got %v", err)
	}
	if err := verifySubmissionOwnership(AccessModeTeam, uidB, &userA, nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for user-b confirming user-a on team form, got %v", err)
	}
	if err := verifySubmissionOwnership(AccessModeTeam, uidB, &team1, nil); !errors.Is(err, ErrForbidden) {
		t.Fatalf("P2-008: expected ErrForbidden when team membership checker is nil, got %v", err)
	}
	denyTeam := func(teamID string) (bool, error) {
		return false, nil
	}
	if err := verifySubmissionOwnership(AccessModeTeam, uidB, &team1, denyTeam); !errors.Is(err, ErrForbidden) {
		t.Fatalf("P2-008: expected ErrForbidden for non-member confirming team-1 submission, got %v", err)
	}
	allowTeam := func(teamID string) (bool, error) {
		return teamID == tid1, nil
	}
	if err := verifySubmissionOwnership(AccessModeTeam, uidA, &team1, allowTeam); err != nil {
		t.Fatalf("expected team member to confirm team-1 submission, got %v", err)
	}
	boom := errors.New("db error")
	errTeam := func(string) (bool, error) { return false, boom }
	if err := verifySubmissionOwnership(AccessModeTeam, uidA, &team1, errTeam); !errors.Is(err, boom) {
		t.Fatalf("expected membership lookup error to propagate, got %v", err)
	}
}
