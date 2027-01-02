package fests

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/internal/testinfra"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func makeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestFestsModule_FullStackWithTestcontainers(t *testing.T) {
	stack := testinfra.StartStack(t, testinfra.StackOptions{
		Postgres:    true,
		RabbitMQ:    true,
		MinIO:       true,
		MinIOBucket: "cadence-media-test",
		MinIOPublic: "/api/v3/media",
	})
	env := struct {
		pgPool    *pgxpool.Pool
		rabbitURL string
		store     *storage.R2Store
	}{
		pgPool:    stack.PGPool,
		rabbitURL: stack.RabbitURL,
		store:     stack.Store,
	}

	ctx := context.Background()
	quietLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		JWTAccessSecret: "fests-test-jwt-secret-32-bytes-ok",
		JWTAccessExpiry: time.Hour,
	}
	cm := utils.NewCookieManager("fests-test-cookie-secret-32-bytes", "", false, "lax")

	outboxWriter := outbox.NewWriter(env.pgPool)
	auditRecorder := auditMod.NewOutboxRecorder(outboxWriter)
	festsRepo := NewRepository(env.pgPool, outboxWriter, auditRecorder)
	festsSvc := NewService(festsRepo, env.store)
	festsHandler := NewHandler(festsSvc)

	r := chi.NewRouter()
	r.Use(ratelimit.DeviceIDMiddleware(cm))
	r.Route("/api/v3", func(r chi.Router) {
		media.RegisterRoutes(r, env.store)
		RegisterRoutes(r, festsHandler, auth.AuthMiddleware(cfg, cm))
	})

	// Helper to seed a user and return an authenticated request builder.
	seedUser := func(email, name string) (string, func(req *http.Request)) {
		uid := uuid.NewString()
		_, err := env.pgPool.Exec(ctx, `INSERT INTO users (id, email, name) VALUES ($1, $2, $3)`, uid, email, name)
		if err != nil {
			t.Fatalf("seed user %s: %v", email, err)
		}
		did := "dev-" + uid[:8]
		tok, err := utils.GenerateAccessTokenWithDevice(uid, email, "", did, 1, cfg.JWTAccessSecret, time.Hour)
		if err != nil {
			t.Fatalf("mint token: %v", err)
		}
		return uid, func(req *http.Request) {
			seed := httptest.NewRecorder()
			cm.SetSignedCookie(seed, ratelimit.DeviceIDCookieName, did, time.Hour)
			cm.SetSignedCookie(seed, utils.AccessTokenCookieName, tok, time.Hour)
			for _, c := range seed.Result().Cookies() {
				req.AddCookie(c)
			}
		}
	}

	ownerID, authOwner := seedUser("owner@example.com", "Owner One")

	// 1. Create fest (draft by default, auto-generated slug, collision UUID chunk fallback, default groups + audit).
	var created FestResponse
	t.Run("create fest seeds default groups, owner membership, and auto-generates collision-safe slug", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"TechFest 2026"}`)))
		authOwner(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create fest status=%d body=%s", rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode fest: %v", err)
		}
		if created.Slug != "techfest-2026" || created.Status != StatusDraft || created.OwnerID != ownerID {
			t.Fatalf("unexpected created fest: %+v", created)
		}

		// Second fest with same name auto-appends UUID chunk.
		req2 := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"TechFest 2026"}`)))
		authOwner(req2)
		rec2 := httptest.NewRecorder()
		r.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusCreated {
			t.Fatalf("second create fest status=%d body=%s", rec2.Code, rec2.Body.String())
		}
		var second FestResponse
		_ = json.Unmarshal(rec2.Body.Bytes(), &second)
		if second.Slug == created.Slug || len(second.Slug) <= len("techfest-2026-") {
			t.Fatalf("expected UUID-chunked slug on collision, got %q", second.Slug)
		}

		// Concurrent auto-slug creation with the exact same name: 3 drafts for a dedicated owner
		// (respecting MaxDraftFestsPerOwner = 5) must all succeed with unique UUID-chunked slugs.
		_, authConc := seedUser("conc-owner@example.com", "Concurrent Owner")
		const concurrent = 3
		var (
			cwg   sync.WaitGroup
			cmu   sync.Mutex
			slugs = make(map[string]struct{}, concurrent)
		)
		start := make(chan struct{})
		for i := 0; i < concurrent; i++ {
			cwg.Add(1)
			go func() {
				defer cwg.Done()
				<-start
				creq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"Concurrent Fest"}`)))
				authConc(creq)
				crec := httptest.NewRecorder()
				r.ServeHTTP(crec, creq)
				if crec.Code != http.StatusCreated {
					t.Errorf("concurrent create fest status=%d body=%s", crec.Code, crec.Body.String())
					return
				}
				var fr FestResponse
				if err := json.Unmarshal(crec.Body.Bytes(), &fr); err != nil {
					t.Errorf("decode concurrent fest: %v", err)
					return
				}
				cmu.Lock()
				slugs[fr.Slug] = struct{}{}
				cmu.Unlock()
			}()
		}
		close(start)
		cwg.Wait()
		if len(slugs) != concurrent {
			t.Fatalf("expected %d unique slugs from concurrent creates, got %d (%v)", concurrent, len(slugs), slugs)
		}

		// Verify default roles/groups returned by API: organiser, volunteer, and participant (owner is hidden).
		gReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+created.Slug+"/groups", nil)
		authOwner(gReq)
		gRec := httptest.NewRecorder()
		r.ServeHTTP(gRec, gReq)
		if gRec.Code != http.StatusOK {
			t.Fatalf("list groups status=%d body=%s", gRec.Code, gRec.Body.String())
		}
		var gResp GroupsResponse
		_ = json.Unmarshal(gRec.Body.Bytes(), &gResp)
		if len(gResp.Groups) != 4 {
			t.Fatalf("expected 4 visible default groups (owner hidden), got %d (%+v)", len(gResp.Groups), gResp.Groups)
		}
		byName := make(map[string]GroupResponse, len(gResp.Groups))
		for _, g := range gResp.Groups {
			if !g.IsSystem {
				t.Fatalf("expected system group, got %+v", g)
			}
			if g.Name == SystemGroupOwner {
				t.Fatalf("owner role must not appear in roles/groups API")
			}
			byName[g.Name] = g
		}
		if g, ok := byName[SystemGroupOrganiser]; !ok || !g.IsOrganiser || len(g.Permissions) < 22 {
			t.Fatalf("unexpected organiser group: %+v", g)
		}
		if g, ok := byName[SystemGroupVolunteer]; !ok || !g.IsOrganiser || len(g.Permissions) < 6 {
			t.Fatalf("unexpected volunteer group: %+v", g)
		}
		if g, ok := byName[SystemGroupJudge]; !ok || g.IsOrganiser || len(g.Permissions) < 2 {
			t.Fatalf("unexpected judge group: %+v", g)
		}
		if g, ok := byName[SystemGroupParticipant]; !ok || g.IsOrganiser || len(g.Permissions) != 0 {
			t.Fatalf("unexpected participant group: %+v", g)
		}

		// Verify strongly-typed audit event landed in outbox_events WITH auto-enriched device_id & actor.
		var auditCount int
		var payloadBytes []byte
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = 'fest.create'`).Scan(&auditCount); err != nil || auditCount < 2 {
			t.Fatalf("expected >=2 fest.create outbox rows, got %d err=%v", auditCount, err)
		}
		if err := env.pgPool.QueryRow(ctx, `SELECT payload FROM outbox_events WHERE event_type = 'fest.create' LIMIT 1`).Scan(&payloadBytes); err != nil {
			t.Fatalf("read fest.create payload: %v", err)
		}
		var evCheck struct {
			DeviceID *string `json:"device_id"`
			Actor    struct {
				ID    *string `json:"id"`
				Email string  `json:"email"`
			} `json:"actor"`
		}
		if err := json.Unmarshal(payloadBytes, &evCheck); err != nil {
			t.Fatalf("unmarshal audit payload: %v", err)
		}
		if evCheck.DeviceID == nil || *evCheck.DeviceID == "" || evCheck.Actor.ID == nil || *evCheck.Actor.ID != ownerID {
			t.Fatalf("expected auto-enriched device_id and actor on fest.create audit event, got %+v", evCheck)
		}
	})

	// 2. Check slug endpoint.
	t.Run("check-slug validates format, reserved words, and availability", func(t *testing.T) {
		for _, tc := range []struct {
			slug      string
			wantValid bool
			wantAvail bool
		}{
			{"techfest-2026", true, false},
			{"brand-new-fest", true, true},
			{"mine", false, false},
			{"BAD SLUG!!", false, false},
		} {
			req := httptest.NewRequest(http.MethodGet, "/api/v3/fests/check-slug?slug="+url.QueryEscape(tc.slug), nil)
			authOwner(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("check-slug(%q) status=%d", tc.slug, rec.Code)
			}
			var resp CheckSlugResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			if resp.Valid != tc.wantValid || resp.Available != tc.wantAvail {
				t.Fatalf("check-slug(%q) = %+v, want valid=%v avail=%v", tc.slug, resp, tc.wantValid, tc.wantAvail)
			}
		}
	})

	// 3. DB trigger enforces max 2 active fests per owner while allowing unlimited draft/archived.
	t.Run("db trigger enforces max 2 active fests per owner", func(t *testing.T) {
		activeIDs := make([]string, 3)
		for i := 0; i < 3; i++ {
			id := uuid.NewString()
			activeIDs[i] = id
			_, err := env.pgPool.Exec(ctx, `INSERT INTO fests (id, slug, name, status, owner_id) VALUES ($1, $2, $3, 'draft', $4)`,
				id, "cap-fest-"+id[:8], "Cap Fest", ownerID)
			if err != nil {
				t.Fatalf("seed cap fest %d: %v", i, err)
			}
		}
		for i := 0; i < 2; i++ {
			if _, err := env.pgPool.Exec(ctx, `UPDATE fests SET status = 'active' WHERE id = $1`, activeIDs[i]); err != nil {
				t.Fatalf("activate fest %d failed: %v", i, err)
			}
		}
		// 3rd active fest must be rejected by trg_fests_max_two_active.
		if _, err := env.pgPool.Exec(ctx, `UPDATE fests SET status = 'active' WHERE id = $1`, activeIDs[2]); err == nil {
			t.Fatal("expected DB trigger to reject 3rd active fest for same owner")
		}
		// Archiving is still allowed.
		if _, err := env.pgPool.Exec(ctx, `UPDATE fests SET status = 'archived' WHERE id = $1`, activeIDs[2]); err != nil {
			t.Fatalf("archive fest failed: %v", err)
		}
	})

	// 4. Lazy email invite -> claim on login -> /mine -> RBAC enforcement.
	t.Run("lazy email invite binds on login and enforces organiser vs owner permissions", func(t *testing.T) {
		// AUD-001 regression: omitting role_ids MUST default strictly to the least-privilege participant role.
		defaultReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+created.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"default-least-priv@example.com","name":"External Registrant"}`)))
		authOwner(defaultReq)
		defaultRec := httptest.NewRecorder()
		r.ServeHTTP(defaultRec, defaultReq)
		if defaultRec.Code != http.StatusCreated {
			t.Fatalf("add default member status=%d body=%s", defaultRec.Code, defaultRec.Body.String())
		}
		var defaultMember MemberResponse
		_ = json.Unmarshal(defaultRec.Body.Bytes(), &defaultMember)
		if len(defaultMember.Groups) != 1 || defaultMember.Groups[0].Name != SystemGroupParticipant || defaultMember.Groups[0].IsOrganiser {
			t.Fatalf("AUD-001 regression: expected default member to hold only participant role (is_organiser=false), got %+v", defaultMember.Groups)
		}

		const inviteEmail = "lazy-org@example.com"
		orgGroupID, err := festsRepo.GetSystemGroupID(ctx, created.ID, SystemGroupOrganiser)
		if err != nil {
			t.Fatalf("GetSystemGroupID organiser: %v", err)
		}
		addReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+created.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"`+inviteEmail+`","name":"Lazy Organiser","role_ids":["`+orgGroupID+`"]}`)))
		authOwner(addReq)
		addRec := httptest.NewRecorder()
		r.ServeHTTP(addRec, addReq)
		if addRec.Code != http.StatusCreated {
			t.Fatalf("add lazy member status=%d body=%s", addRec.Code, addRec.Body.String())
		}
		var added MemberResponse
		_ = json.Unmarshal(addRec.Body.Bytes(), &added)
		if !added.Pending || added.UserID != nil || len(added.Groups) != 1 || added.Groups[0].Name != SystemGroupOrganiser {
			t.Fatalf("unexpected lazy member: %+v", added)
		}

		// User signs in later via Kael and claims pending invites.
		orgID, authOrg := seedUser(inviteEmail, "Lazy Organiser")
		if err := festsSvc.ClaimPendingMemberships(ctx, orgID, inviteEmail); err != nil {
			t.Fatalf("ClaimPendingMemberships: %v", err)
		}

		// /api/v3/fests/mine now returns the fest for the organiser.
		mineReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/mine", nil)
		authOrg(mineReq)
		mineRec := httptest.NewRecorder()
		r.ServeHTTP(mineRec, mineReq)
		if mineRec.Code != http.StatusOK {
			t.Fatalf("my fests status=%d body=%s", mineRec.Code, mineRec.Body.String())
		}
		var mine MyFestsResponse
		_ = json.Unmarshal(mineRec.Body.Bytes(), &mine)
		if len(mine.Fests) != 1 || mine.Fests[0].Slug != created.Slug || !mine.Fests[0].IsOrganiser || mine.Fests[0].IsOwner {
			t.Fatalf("unexpected my fests for organiser: %+v", mine.Fests)
		}

		// Organiser has no fest.update permission -> 403 Forbidden.
		updReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+created.Slug, bytes.NewReader([]byte(`{"name":"Hijacked"}`)))
		authOrg(updReq)
		updRec := httptest.NewRecorder()
		r.ServeHTTP(updRec, updReq)
		if updRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for organiser PATCH, got %d", updRec.Code)
		}

		// Owner has full CRUD -> 200 OK.
		ownerUpdReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+created.Slug, bytes.NewReader([]byte(`{"name":"TechFest 2026 Updated"}`)))
		authOwner(ownerUpdReq)
		ownerUpdRec := httptest.NewRecorder()
		r.ServeHTTP(ownerUpdRec, ownerUpdReq)
		if ownerUpdRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for owner PATCH, got %d body=%s", ownerUpdRec.Code, ownerUpdRec.Body.String())
		}
	})

	// 5. End-to-end pure-Go WebP logo upload pipeline on real MinIO + RabbitMQ + Postgres.
	t.Run("end-to-end logo upload converts to WebP on MinIO and updates fest", func(t *testing.T) {
		pngBytes := makeTestPNG(t, 1200, 800)

		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, err := mw.CreateFormFile("logo", "logo.png")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		_, _ = part.Write(pngBytes)
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+created.Slug+"/logo", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		authOwner(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("logo upload status=%d body=%s", rec.Code, rec.Body.String())
		}
		var upResp LogoUploadResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &upResp)
		if upResp.JobID == "" || upResp.Status != LogoStatusProcessing {
			t.Fatalf("unexpected upload resp: %+v", upResp)
		}

		mediaBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
			URL:            env.rabbitURL,
			QueueName:      media.QueueName,
			DLQName:        media.DLQName,
			ConsumerPrefix: "media-e2e",
			Prefetch:       2,
			MaxRetries:     2,
			PublishTimeout: 5 * time.Second,
			Logger:         quietLogger,
		})
		if err != nil {
			t.Fatalf("init media broker: %v", err)
		}
		defer func() { _ = mediaBroker.Close() }()

		// Relay pending media outbox row to real RabbitMQ.
		relay := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{media.QueueName: mediaBroker}, outbox.RelayConfig{
			BatchSize: 20,
			Logger:    quietLogger,
		})
		if _, err := relay.ProcessBatch(ctx); err != nil {
			t.Fatalf("relay media batch: %v", err)
		}

		// Start real media worker.
		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()
		go func() {
			_ = worker.Run(wCtx, []worker.Worker{media.NewWorker(mediaBroker, env.store, festsRepo, 2, quietLogger)})
		}()

		// Wait until fest row has logo_status = 'ready' and logo_url populated.
		deadline := time.Now().Add(15 * time.Second)
		var updated *Fest
		for time.Now().Before(deadline) {
			f, err := festsRepo.GetFestBySlug(ctx, created.Slug)
			if err == nil && f.LogoStatus == LogoStatusReady && f.LogoURL != nil && f.LogoKey != nil {
				updated = f
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if updated == nil {
			t.Fatal("timed out waiting for media worker to process fest logo")
		}

		// Verify final object in MinIO is a valid WebP (RIFF....WEBP).
		obj, err := env.store.Get(ctx, *updated.LogoKey)
		if err != nil {
			t.Fatalf("fetch final webp from minio: %v", err)
		}
		webpData, _ := io.ReadAll(obj)
		_ = obj.Close()
		if len(webpData) < 12 || string(webpData[0:4]) != "RIFF" || string(webpData[8:12]) != "WEBP" {
			t.Fatalf("uploaded logo is not valid WebP (len=%d)", len(webpData))
		}

		// Verify raw staged tmp/ object was deleted.
		rawKey := "tmp/fests/" + created.ID + "/" + upResp.JobID
		if _, err := env.store.Get(ctx, rawKey); err == nil {
			t.Fatalf("expected raw staged key %q to be deleted after processing", rawKey)
		}

		// Verify public GET /api/v3/media/* serves the immutable WebP without auth and blocks tmp/ traversal.
		proxyReq := httptest.NewRequest(http.MethodGet, *updated.LogoURL, nil)
		proxyRec := httptest.NewRecorder()
		r.ServeHTTP(proxyRec, proxyReq)
		if proxyRec.Code != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", *updated.LogoURL, proxyRec.Code, proxyRec.Body.String())
		}
		if got := proxyRec.Header().Get("Content-Type"); got != "image/webp" {
			t.Fatalf("Content-Type = %q, want image/webp", got)
		}
		if got := proxyRec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Fatalf("Cache-Control = %q", got)
		}
		proxyBody := proxyRec.Body.Bytes()
		if len(proxyBody) < 12 || string(proxyBody[0:4]) != "RIFF" || string(proxyBody[8:12]) != "WEBP" {
			t.Fatalf("proxied body is not valid WebP (len=%d)", len(proxyBody))
		}

		// Non-fests / tmp paths must be rejected with 404.
		blockedReq := httptest.NewRequest(http.MethodGet, "/api/v3/media/tmp/fests/secret.webp", nil)
		blockedRec := httptest.NewRecorder()
		r.ServeHTTP(blockedRec, blockedReq)
		if blockedRec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for tmp/ media path, got %d", blockedRec.Code)
		}
	})

	// 6. Reject non-image upload.
	t.Run("rejects non-image logo upload", func(t *testing.T) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("logo", "evil.txt")
		_, _ = part.Write([]byte("definitely not an image"))
		_ = mw.Close()

		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+created.Slug+"/logo", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		authOwner(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		// Non-image upload rejected with 400.
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for non-image upload, got %d", rec.Code)
		}
	})

	// 7. Full user management: organiser CRUD, owner guardrails, instant revocation, bulk add, and ownership transfer.
	t.Run("organiser management, owner guardrails, instant revocation, bulk add, and ownership transfer", func(t *testing.T) {
		// Create a dedicated fest for user-management tests.
		cfReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"UserMgmt Fest"}`)))
		authOwner(cfReq)
		cfRec := httptest.NewRecorder()
		r.ServeHTTP(cfRec, cfReq)
		if cfRec.Code != http.StatusCreated {
			t.Fatalf("create fest status=%d body=%s", cfRec.Code, cfRec.Body.String())
		}
		var mf FestResponse
		_ = json.Unmarshal(cfRec.Body.Bytes(), &mf)

		// Fetch organiserGroupID from API and internal ownerGroupID from DB (since owner is hidden from /groups).
		gReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+mf.Slug+"/groups", nil)
		authOwner(gReq)
		gRec := httptest.NewRecorder()
		r.ServeHTTP(gRec, gReq)
		var gResp GroupsResponse
		_ = json.Unmarshal(gRec.Body.Bytes(), &gResp)
		var ownerGroupID, organiserGroupID string
		for _, g := range gResp.Groups {
			if g.Name == SystemGroupOrganiser {
				organiserGroupID = g.ID
			}
		}
		if err := env.pgPool.QueryRow(ctx, `SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND is_system = TRUE AND name = $2`, mf.ID, SystemGroupOwner).Scan(&ownerGroupID); err != nil {
			t.Fatalf("lookup internal owner group id: %v", err)
		}

		// Seed two bound users: organiser1 and helper1.
		_, authOrg1 := seedUser("org1@example.com", "Organiser One")
		_, authHelper1 := seedUser("helper1@example.com", "Helper One")

		// Owner adds org1 with the explicit organiser group (empty role_ids defaults to participant).
		mfOrgGroupID, err := festsRepo.GetSystemGroupID(ctx, mf.ID, SystemGroupOrganiser)
		if err != nil {
			t.Fatalf("GetSystemGroupID organiser: %v", err)
		}
		addOrgReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"org1@example.com","name":"Org One","role_ids":["`+mfOrgGroupID+`"]}`)))
		authOwner(addOrgReq)
		addOrgRec := httptest.NewRecorder()
		r.ServeHTTP(addOrgRec, addOrgReq)
		if addOrgRec.Code != http.StatusCreated {
			t.Fatalf("add org1 status=%d body=%s", addOrgRec.Code, addOrgRec.Body.String())
		}
		var org1Member MemberResponse
		_ = json.Unmarshal(addOrgRec.Body.Bytes(), &org1Member)

		// Organiser adds helper1 (allowed via fest.members.manage).
		addHReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members", bytes.NewReader([]byte(`{"email":"helper1@example.com","name":"Helper One"}`)))
		authOrg1(addHReq)
		addHRec := httptest.NewRecorder()
		r.ServeHTTP(addHRec, addHReq)
		if addHRec.Code != http.StatusCreated {
			t.Fatalf("organiser add helper1 status=%d body=%s", addHRec.Code, addHRec.Body.String())
		}
		var helper1Member MemberResponse
		_ = json.Unmarshal(addHRec.Body.Bytes(), &helper1Member)

		// AUD-002 regression: a narrow non-organiser member with fest.members.{add,update,remove}
		// MUST get 403 when trying to modify self, assign organiser, demote an organiser, or remove an organiser.
		narrowRoleReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Member Desk","is_organiser":false,"permissions":["fest.members.add","fest.members.update","fest.members.remove"]}`)))
		authOwner(narrowRoleReq)
		narrowRoleRec := httptest.NewRecorder()
		r.ServeHTTP(narrowRoleRec, narrowRoleReq)
		if narrowRoleRec.Code != http.StatusCreated {
			t.Fatalf("create narrow role status=%d body=%s", narrowRoleRec.Code, narrowRoleRec.Body.String())
		}
		var narrowRole PermissionGroup
		_ = json.Unmarshal(narrowRoleRec.Body.Bytes(), &narrowRole)

		_, authNarrow := seedUser("narrow-desk@example.com", "Narrow Desk")
		addNarrowReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"narrow-desk@example.com","name":"Narrow Desk","role_ids":["`+narrowRole.ID+`"]}`)))
		authOwner(addNarrowReq)
		addNarrowRec := httptest.NewRecorder()
		r.ServeHTTP(addNarrowRec, addNarrowReq)
		if addNarrowRec.Code != http.StatusCreated {
			t.Fatalf("add narrow member status=%d body=%s", addNarrowRec.Code, addNarrowRec.Body.String())
		}
		var narrowMember MemberResponse
		_ = json.Unmarshal(addNarrowRec.Body.Bytes(), &narrowMember)

		// 1. Self-promotion to organiser -> 403
		selfEsc := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+narrowMember.ID,
			bytes.NewReader([]byte(`{"role_id":"`+mfOrgGroupID+`"}`)))
		authNarrow(selfEsc)
		selfEscRec := httptest.NewRecorder()
		r.ServeHTTP(selfEscRec, selfEsc)
		if selfEscRec.Code != http.StatusForbidden {
			t.Fatalf("AUD-002 self-escalation status=%d, want 403 body=%s", selfEscRec.Code, selfEscRec.Body.String())
		}

		// 2. Assigning organiser to helper1 -> 403
		assignOrg := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_id":"`+mfOrgGroupID+`"}`)))
		authNarrow(assignOrg)
		assignOrgRec := httptest.NewRecorder()
		r.ServeHTTP(assignOrgRec, assignOrg)
		if assignOrgRec.Code != http.StatusForbidden {
			t.Fatalf("AUD-002 assign organiser status=%d, want 403 body=%s", assignOrgRec.Code, assignOrgRec.Body.String())
		}

		// 3. Adding a new member directly as organiser -> 403
		addAsOrg := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"evil-org@example.com","name":"Evil Org","role_ids":["`+mfOrgGroupID+`"]}`)))
		authNarrow(addAsOrg)
		addAsOrgRec := httptest.NewRecorder()
		r.ServeHTTP(addAsOrgRec, addAsOrg)
		if addAsOrgRec.Code != http.StatusForbidden {
			t.Fatalf("AUD-002 add member as organiser status=%d, want 403 body=%s", addAsOrgRec.Code, addAsOrgRec.Body.String())
		}

		// 4. Demoting existing organiser org1 -> 403
		mfPartGroupID, err := festsRepo.GetSystemGroupID(ctx, mf.ID, SystemGroupParticipant)
		if err != nil {
			t.Fatalf("GetSystemGroupID participant: %v", err)
		}
		demoteOrg := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+org1Member.ID,
			bytes.NewReader([]byte(`{"role_id":"`+mfPartGroupID+`"}`)))
		authNarrow(demoteOrg)
		demoteOrgRec := httptest.NewRecorder()
		r.ServeHTTP(demoteOrgRec, demoteOrg)
		if demoteOrgRec.Code != http.StatusForbidden {
			t.Fatalf("AUD-002 demote organiser status=%d, want 403 body=%s", demoteOrgRec.Code, demoteOrgRec.Body.String())
		}

		// 5. Removing existing organiser org1 -> 403
		removeOrg := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+mf.Slug+"/members/"+org1Member.ID, nil)
		authNarrow(removeOrg)
		removeOrgRec := httptest.NewRecorder()
		r.ServeHTTP(removeOrgRec, removeOrg)
		if removeOrgRec.Code != http.StatusForbidden {
			t.Fatalf("AUD-002 remove organiser status=%d, want 403 body=%s", removeOrgRec.Code, removeOrgRec.Body.String())
		}

		// Organiser cannot assign the owner group to helper1 (403).
		escReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_id":"`+ownerGroupID+`"}`)))
		authOrg1(escReq)
		escRec := httptest.NewRecorder()
		r.ServeHTTP(escRec, escReq)
		if escRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when assigning owner group, got %d body=%s", escRec.Code, escRec.Body.String())
		}

		// Assigning multiple roles to one member is rejected with 400 (single role per member invariant).
		var volunteerGroupID string
		for _, g := range gResp.Groups {
			if g.Name == SystemGroupVolunteer {
				volunteerGroupID = g.ID
			}
		}
		multiReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_ids":["`+organiserGroupID+`","`+volunteerGroupID+`"]}`)))
		authOrg1(multiReq)
		multiRec := httptest.NewRecorder()
		r.ServeHTTP(multiRec, multiReq)
		if multiRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when assigning multiple roles to one member, got %d body=%s", multiRec.Code, multiRec.Body.String())
		}

		// DB constraint uq_fest_member_groups_member_id also blocks a second role row directly.
		if _, err := env.pgPool.Exec(ctx, `INSERT INTO fest_member_groups (member_id, group_id) VALUES ($1, $2)`, helper1Member.ID, volunteerGroupID); err == nil {
			t.Fatal("expected DB UNIQUE(member_id) constraint to reject second role for member")
		}

		// Organiser can update helper1's single role via role_id (200) and response exposes Role.
		okRoleReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_id":"`+organiserGroupID+`"}`)))
		authOrg1(okRoleReq)
		okRoleRec := httptest.NewRecorder()
		r.ServeHTTP(okRoleRec, okRoleReq)
		if okRoleRec.Code != http.StatusOK {
			t.Fatalf("expected 200 updating helper1 role, got %d body=%s", okRoleRec.Code, okRoleRec.Body.String())
		}
		var updatedHelper MemberResponse
		_ = json.Unmarshal(okRoleRec.Body.Bytes(), &updatedHelper)
		if updatedHelper.Role == nil || updatedHelper.Role.ID != organiserGroupID {
			t.Fatalf("expected MemberResponse.Role=%s, got %+v", organiserGroupID, updatedHelper.Role)
		}

		// Find owner's member ID; organiser cannot remove or modify owner.
		lmReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+mf.Slug+"/members", nil)
		authOrg1(lmReq)
		lmRec := httptest.NewRecorder()
		r.ServeHTTP(lmRec, lmReq)
		var lmResp MembersResponse
		_ = json.Unmarshal(lmRec.Body.Bytes(), &lmResp)
		var ownerMemberID string
		for _, m := range lmResp.Members {
			if m.Email == "owner@example.com" {
				ownerMemberID = m.ID
			}
		}
		delOwnReq := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+mf.Slug+"/members/"+ownerMemberID, nil)
		authOrg1(delOwnReq)
		delOwnRec := httptest.NewRecorder()
		r.ServeHTTP(delOwnRec, delOwnReq)
		if delOwnRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when organiser tries to remove owner, got %d", delOwnRec.Code)
		}

		// Instant revocation: helper1 can read fest before removal, immediately gets 403 after removal.
		hGet1 := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+mf.Slug, nil)
		authHelper1(hGet1)
		hGet1Rec := httptest.NewRecorder()
		r.ServeHTTP(hGet1Rec, hGet1)
		if hGet1Rec.Code != http.StatusOK {
			t.Fatalf("expected helper1 200 before removal, got %d", hGet1Rec.Code)
		}

		rmHReq := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID, nil)
		authOrg1(rmHReq)
		rmHRec := httptest.NewRecorder()
		r.ServeHTTP(rmHRec, rmHReq)
		if rmHRec.Code != http.StatusOK {
			t.Fatalf("organiser remove helper1 status=%d body=%s", rmHRec.Code, rmHRec.Body.String())
		}

		hGet2 := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+mf.Slug, nil)
		authHelper1(hGet2)
		hGet2Rec := httptest.NewRecorder()
		r.ServeHTTP(hGet2Rec, hGet2)
		if hGet2Rec.Code != http.StatusForbidden {
			t.Fatalf("expected instant revocation 403 for removed member, got %d", hGet2Rec.Code)
		}

		// Bulk add: 1 bound user, 1 lazy pending user with name, 1 duplicate, 1 invalid email.
		seedUser("bulk-bound@example.com", "Bulk Bound")
		bulkPayload := `{
			"members": [
				{"email":"bulk-bound@example.com","name":"Ignored For Bound","role_ids":["` + organiserGroupID + `"]},
				{"email":"bulk-pending@example.com","name":"Pending Person","role_ids":["` + organiserGroupID + `"]},
				{"email":"org1@example.com","name":"Duplicate"},
				{"email":"not-an-email","name":"Invalid"}
			]
		}`
		bulkReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members/bulk", bytes.NewReader([]byte(bulkPayload)))
		authOrg1(bulkReq)
		bulkRec := httptest.NewRecorder()
		r.ServeHTTP(bulkRec, bulkReq)
		if bulkRec.Code != http.StatusOK {
			t.Fatalf("bulk add status=%d body=%s", bulkRec.Code, bulkRec.Body.String())
		}
		var bulkResp BulkAddMembersResponse
		_ = json.Unmarshal(bulkRec.Body.Bytes(), &bulkResp)
		if len(bulkResp.Added) != 2 || len(bulkResp.Skipped) != 1 || len(bulkResp.Errors) != 1 {
			t.Fatalf("unexpected bulk result: added=%d skipped=%d errors=%d (%+v)", len(bulkResp.Added), len(bulkResp.Skipped), len(bulkResp.Errors), bulkResp)
		}
		var pendingMemberID string
		for _, m := range bulkResp.Added {
			if m.Email == "bulk-pending@example.com" {
				pendingMemberID = m.ID
				if !m.Pending || m.Name == nil || *m.Name != "Pending Person" {
					t.Fatalf("expected pending invite with invited_name='Pending Person', got %+v", m)
				}
			}
		}

		// Ownership transfer: non-owner rejected (403), pending invite rejected (400).
		tNonOwner := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/transfer-ownership",
			bytes.NewReader([]byte(`{"member_id":"`+org1Member.ID+`"}`)))
		authOrg1(tNonOwner)
		tNonOwnerRec := httptest.NewRecorder()
		r.ServeHTTP(tNonOwnerRec, tNonOwner)
		if tNonOwnerRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-owner transfer, got %d", tNonOwnerRec.Code)
		}

		tPend := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/transfer-ownership",
			bytes.NewReader([]byte(`{"member_id":"`+pendingMemberID+`"}`)))
		authOwner(tPend)
		tPendRec := httptest.NewRecorder()
		r.ServeHTTP(tPendRec, tPend)
		if tPendRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for transfer to pending invite, got %d body=%s", tPendRec.Code, tPendRec.Body.String())
		}

		// Valid ownership transfer to bound member org1.
		tOK := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/transfer-ownership",
			bytes.NewReader([]byte(`{"member_id":"`+org1Member.ID+`"}`)))
		authOwner(tOK)
		tOKRec := httptest.NewRecorder()
		r.ServeHTTP(tOKRec, tOK)
		if tOKRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for ownership transfer, got %d body=%s", tOKRec.Code, tOKRec.Body.String())
		}

		// Previous owner is now demoted to organiser: gets 403 on DELETE fest, still 200 on GET members.
		prevDel := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+mf.Slug, nil)
		authOwner(prevDel)
		prevDelRec := httptest.NewRecorder()
		r.ServeHTTP(prevDelRec, prevDel)
		if prevDelRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for demoted previous owner DELETE fest, got %d", prevDelRec.Code)
		}

		// New owner (org1) can PATCH the fest (200).
		newOwnPatch := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug, bytes.NewReader([]byte(`{"name":"Transferred Fest"}`)))
		authOrg1(newOwnPatch)
		newOwnPatchRec := httptest.NewRecorder()
		r.ServeHTTP(newOwnPatchRec, newOwnPatch)
		if newOwnPatchRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for new owner PATCH fest, got %d body=%s", newOwnPatchRec.Code, newOwnPatchRec.Body.String())
		}

		// Verify audit events landed in outbox_events.
		var umAuditCount int
		if err := env.pgPool.QueryRow(ctx, `
			SELECT COUNT(*) FROM outbox_events
			WHERE event_type IN ('fest.members_bulk_added', 'fest.ownership_transferred', 'fest.member_updated')
		`).Scan(&umAuditCount); err != nil || umAuditCount < 3 {
			t.Fatalf("expected >=3 user-management audit rows, got %d err=%v", umAuditCount, err)
		}
	})

	// 8. Volunteer & participant defaults + custom role CRUD + GET /roles & GET /permissions.
	t.Run("volunteer and participant roles, permissions catalog, and custom role CRUD", func(t *testing.T) {
		cfReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"Roles Fest"}`)))
		authOwner(cfReq)
		cfRec := httptest.NewRecorder()
		r.ServeHTTP(cfRec, cfReq)
		if cfRec.Code != http.StatusCreated {
			t.Fatalf("create fest status=%d body=%s", cfRec.Code, cfRec.Body.String())
		}
		var rf FestResponse
		_ = json.Unmarshal(cfRec.Body.Bytes(), &rf)

		// GET /permissions lists all seeded permissions grouped by category.
		pReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+rf.Slug+"/permissions", nil)
		authOwner(pReq)
		pRec := httptest.NewRecorder()
		r.ServeHTTP(pRec, pReq)
		if pRec.Code != http.StatusOK {
			t.Fatalf("list permissions status=%d body=%s", pRec.Code, pRec.Body.String())
		}
		var pResp PermissionsResponse
		_ = json.Unmarshal(pRec.Body.Bytes(), &pResp)
		if len(pResp.Categories) < 9 {
			t.Fatalf("expected at least 9 permission categories, got %d (%+v)", len(pResp.Categories), pResp.Categories)
		}
		totalPerms := 0
		for _, cat := range pResp.Categories {
			if len(cat.Permissions) == 0 {
				t.Fatalf("expected non-empty permissions in category %q", cat.Key)
			}
			totalPerms += len(cat.Permissions)
		}
		if totalPerms < 29 {
			t.Fatalf("expected at least 29 granular permissions, got %d", totalPerms)
		}

		// GET /roles returns 3 visible default roles (organiser, volunteer, participant); owner is hidden.
		rReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+rf.Slug+"/roles", nil)
		authOwner(rReq)
		rRec := httptest.NewRecorder()
		r.ServeHTTP(rRec, rReq)
		if rRec.Code != http.StatusOK {
			t.Fatalf("list roles status=%d body=%s", rRec.Code, rRec.Body.String())
		}
		var rResp RolesResponse
		_ = json.Unmarshal(rRec.Body.Bytes(), &rResp)
		if len(rResp.Roles) != 4 {
			t.Fatalf("expected 4 visible default roles (owner hidden), got %d", len(rResp.Roles))
		}
		roleIDs := make(map[string]string, 4)
		for _, role := range rResp.Roles {
			if role.Name == SystemGroupOwner {
				t.Fatalf("owner role must not be returned by GET /roles")
			}
			roleIDs[role.Name] = role.ID
		}

		// Seed volunteer & participant users and assign their respective default roles.
		_, authVol := seedUser("vol@example.com", "Volunteer User")
		_, authPart := seedUser("part@example.com", "Participant User")

		addVol := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"vol@example.com","name":"Volunteer User","role_ids":["`+roleIDs[SystemGroupVolunteer]+`"]}`)))
		authOwner(addVol)
		addVolRec := httptest.NewRecorder()
		r.ServeHTTP(addVolRec, addVol)
		if addVolRec.Code != http.StatusCreated {
			t.Fatalf("add volunteer status=%d body=%s", addVolRec.Code, addVolRec.Body.String())
		}

		addPart := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"part@example.com","name":"Participant User","role_ids":["`+roleIDs[SystemGroupParticipant]+`"]}`)))
		authOwner(addPart)
		addPartRec := httptest.NewRecorder()
		r.ServeHTTP(addPartRec, addPart)
		if addPartRec.Code != http.StatusCreated {
			t.Fatalf("add participant status=%d body=%s", addPartRec.Code, addPartRec.Body.String())
		}

		// Volunteer: is_organiser=true in /mine, can read fest, CANNOT manage members (403) or create roles (403).
		volMine := httptest.NewRequest(http.MethodGet, "/api/v3/fests/mine", nil)
		authVol(volMine)
		volMineRec := httptest.NewRecorder()
		r.ServeHTTP(volMineRec, volMine)
		var volMineResp MyFestsResponse
		_ = json.Unmarshal(volMineRec.Body.Bytes(), &volMineResp)
		if len(volMineResp.Fests) != 1 || !volMineResp.Fests[0].IsOrganiser {
			t.Fatalf("expected volunteer is_organiser=true in /mine, got %+v", volMineResp.Fests)
		}

		volAdd := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"someone@example.com","name":"Someone"}`)))
		authVol(volAdd)
		volAddRec := httptest.NewRecorder()
		r.ServeHTTP(volAddRec, volAdd)
		if volAddRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for volunteer adding member, got %d", volAddRec.Code)
		}

		// Participant (non-organiser): hidden from /mine while fest is draft and show_in_draft_to_non_organisers=false.
		partMine := httptest.NewRequest(http.MethodGet, "/api/v3/fests/mine", nil)
		authPart(partMine)
		partMineRec := httptest.NewRecorder()
		r.ServeHTTP(partMineRec, partMine)
		var partMineResp MyFestsResponse
		_ = json.Unmarshal(partMineRec.Body.Bytes(), &partMineResp)
		if len(partMineResp.Fests) != 0 {
			t.Fatalf("expected participant to see 0 fests while draft is hidden, got %+v", partMineResp.Fests)
		}
		partGet := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+rf.Slug, nil)
		authPart(partGet)
		partGetRec := httptest.NewRecorder()
		r.ServeHTTP(partGetRec, partGet)
		if partGetRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for participant GET fest, got %d", partGetRec.Code)
		}

		// Default roles (volunteer/organiser/participant) CAN be edited, while internal owner role CANNOT (403).
		patchVol := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug+"/roles/"+roleIDs[SystemGroupVolunteer],
			bytes.NewReader([]byte(`{"permissions":["fest.read","fest.members.read"]}`)))
		authOwner(patchVol)
		patchVolRec := httptest.NewRecorder()
		r.ServeHTTP(patchVolRec, patchVol)
		if patchVolRec.Code != http.StatusOK {
			t.Fatalf("expected 200 when editing default volunteer role, got %d body=%s", patchVolRec.Code, patchVolRec.Body.String())
		}
		var editedVol GroupResponse
		_ = json.Unmarshal(patchVolRec.Body.Bytes(), &editedVol)
		if len(editedVol.Permissions) != 2 {
			t.Fatalf("expected 2 permissions on edited volunteer role, got %v", editedVol.Permissions)
		}

		var internalOwnerRoleID string
		if err := env.pgPool.QueryRow(ctx, `SELECT id FROM fest_permission_groups WHERE fest_id = $1 AND is_system = TRUE AND name = $2`, rf.ID, SystemGroupOwner).Scan(&internalOwnerRoleID); err != nil {
			t.Fatalf("lookup internal owner role id: %v", err)
		}
		patchOwnerRole := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug+"/roles/"+internalOwnerRoleID,
			bytes.NewReader([]byte(`{"name":"Hacked Owner"}`)))
		authOwner(patchOwnerRole)
		patchOwnerRoleRec := httptest.NewRecorder()
		r.ServeHTTP(patchOwnerRoleRec, patchOwnerRole)
		if patchOwnerRoleRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when patching owner role, got %d", patchOwnerRoleRec.Code)
		}
		delOwnerRole := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+rf.Slug+"/roles/"+internalOwnerRoleID, nil)
		authOwner(delOwnerRole)
		delOwnerRoleRec := httptest.NewRecorder()
		r.ServeHTTP(delOwnerRoleRec, delOwnerRole)
		if delOwnerRoleRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when deleting owner role, got %d", delOwnerRoleRec.Code)
		}

		// Unknown permission rejected (400).
		badPerm := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Bad Role","is_organiser":false,"permissions":["does.not.exist"]}`)))
		authOwner(badPerm)
		badPermRec := httptest.NewRecorder()
		r.ServeHTTP(badPermRec, badPerm)
		if badPermRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for unknown permission, got %d body=%s", badPermRec.Code, badPermRec.Body.String())
		}

		// Owner creates custom role "Finance Lead".
		createRoleReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Finance Lead","is_organiser":true,"permissions":["fest.read","fest.update"]}`)))
		authOwner(createRoleReq)
		createRoleRec := httptest.NewRecorder()
		r.ServeHTTP(createRoleRec, createRoleReq)
		if createRoleRec.Code != http.StatusCreated {
			t.Fatalf("create custom role status=%d body=%s", createRoleRec.Code, createRoleRec.Body.String())
		}
		var customRole GroupResponse
		_ = json.Unmarshal(createRoleRec.Body.Bytes(), &customRole)
		if customRole.Name != "Finance Lead" || customRole.IsSystem || !customRole.IsOrganiser || len(customRole.Permissions) != 2 {
			t.Fatalf("unexpected custom role: %+v", customRole)
		}

		// Duplicate role name -> 409 Conflict.
		dupRoleReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Finance Lead","is_organiser":false,"permissions":[]}`)))
		authOwner(dupRoleReq)
		dupRoleRec := httptest.NewRecorder()
		r.ServeHTTP(dupRoleRec, dupRoleReq)
		if dupRoleRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for duplicate role name, got %d", dupRoleRec.Code)
		}

		// PATCH custom role without "permissions" key preserves existing permissions.
		patchNameReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug+"/roles/"+customRole.ID,
			bytes.NewReader([]byte(`{"name":"Treasury Lead"}`)))
		authOwner(patchNameReq)
		patchNameRec := httptest.NewRecorder()
		r.ServeHTTP(patchNameRec, patchNameReq)
		if patchNameRec.Code != http.StatusOK {
			t.Fatalf("patch custom role name status=%d body=%s", patchNameRec.Code, patchNameRec.Body.String())
		}
		var updatedRole GroupResponse
		_ = json.Unmarshal(patchNameRec.Body.Bytes(), &updatedRole)
		if updatedRole.Name != "Treasury Lead" || len(updatedRole.Permissions) != 2 {
			t.Fatalf("expected preserved permissions on name-only patch, got %+v", updatedRole)
		}

		// Assign custom role to a new user and verify granular enforcement:
		// has fest.read + fest.update -> can PATCH fest (200), CANNOT list or add members (403).
		_, authFin := seedUser("fin@example.com", "Finance Member")
		addFin := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"fin@example.com","name":"Finance Member","role_ids":["`+customRole.ID+`"]}`)))
		authOwner(addFin)
		addFinRec := httptest.NewRecorder()
		r.ServeHTTP(addFinRec, addFin)
		if addFinRec.Code != http.StatusCreated {
			t.Fatalf("add finance member status=%d body=%s", addFinRec.Code, addFinRec.Body.String())
		}
		finPatch := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug,
			bytes.NewReader([]byte(`{"name":"Roles Fest Renamed"}`)))
		authFin(finPatch)
		finPatchRec := httptest.NewRecorder()
		r.ServeHTTP(finPatchRec, finPatch)
		if finPatchRec.Code != http.StatusOK {
			t.Fatalf("expected finance member with custom fest.update to PATCH fest, got %d body=%s", finPatchRec.Code, finPatchRec.Body.String())
		}
		finListMembers := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+rf.Slug+"/members", nil)
		authFin(finListMembers)
		finListMembersRec := httptest.NewRecorder()
		r.ServeHTTP(finListMembersRec, finListMembers)
		if finListMembersRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for member without fest.members.read, got %d", finListMembersRec.Code)
		}

		// PATCH custom role with explicit "permissions": [] clears permissions.
		clearPermsReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug+"/roles/"+customRole.ID,
			bytes.NewReader([]byte(`{"permissions":[]}`)))
		authOwner(clearPermsReq)
		clearPermsRec := httptest.NewRecorder()
		r.ServeHTTP(clearPermsRec, clearPermsReq)
		if clearPermsRec.Code != http.StatusOK {
			t.Fatalf("clear custom role perms status=%d body=%s", clearPermsRec.Code, clearPermsRec.Body.String())
		}
		var clearedRole GroupResponse
		_ = json.Unmarshal(clearPermsRec.Body.Bytes(), &clearedRole)
		if len(clearedRole.Permissions) != 0 {
			t.Fatalf("expected 0 permissions after explicit clear, got %v", clearedRole.Permissions)
		}

		// DELETE custom role succeeds and removes it from GET /roles.
		delRoleReq := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+rf.Slug+"/roles/"+customRole.ID, nil)
		authOwner(delRoleReq)
		delRoleRec := httptest.NewRecorder()
		r.ServeHTTP(delRoleRec, delRoleReq)
		if delRoleRec.Code != http.StatusOK {
			t.Fatalf("delete custom role status=%d body=%s", delRoleRec.Code, delRoleRec.Body.String())
		}

		rReq2 := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+rf.Slug+"/roles", nil)
		authOwner(rReq2)
		rRec2 := httptest.NewRecorder()
		r.ServeHTTP(rRec2, rReq2)
		var rResp2 RolesResponse
		_ = json.Unmarshal(rRec2.Body.Bytes(), &rResp2)
		if len(rResp2.Roles) != 4 {
			t.Fatalf("expected 4 roles after deleting custom role, got %d", len(rResp2.Roles))
		}

		// Verify all 3 custom role audit events landed in outbox_events.
		var roleAuditCount int
		if err := env.pgPool.QueryRow(ctx, `
			SELECT COUNT(*) FROM outbox_events
			WHERE event_type IN ('fest.role_created', 'fest.role_updated', 'fest.role_deleted')
		`).Scan(&roleAuditCount); err != nil || roleAuditCount < 3 {
			t.Fatalf("expected >=3 role audit rows, got %d err=%v", roleAuditCount, err)
		}

		// No-escalation invariant: delegated role admin cannot mint/edit roles with permissions they lack,
		// nor modify/delete higher-privileged roles like organiser.
		jrRoleReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Junior Role Admin","is_organiser":true,"permissions":["fest.read","fest.roles.read","fest.roles.create","fest.roles.update","fest.roles.delete"]}`)))
		authOwner(jrRoleReq)
		jrRoleRec := httptest.NewRecorder()
		r.ServeHTTP(jrRoleRec, jrRoleReq)
		if jrRoleRec.Code != http.StatusCreated {
			t.Fatalf("create junior role admin status=%d body=%s", jrRoleRec.Code, jrRoleRec.Body.String())
		}
		var jrRole GroupResponse
		_ = json.Unmarshal(jrRoleRec.Body.Bytes(), &jrRole)

		_, authJr := seedUser("jr-admin@example.com", "Junior Admin")
		addJr := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"jr-admin@example.com","name":"Junior Admin","role_id":"`+jrRole.ID+`"}`)))
		authOwner(addJr)
		r.ServeHTTP(httptest.NewRecorder(), addJr)

		// Cannot mint a role with fest.delete (caller doesn't hold it) -> 403.
		escCreate := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Escalated","is_organiser":true,"permissions":["fest.delete"]}`)))
		authJr(escCreate)
		escCreateRec := httptest.NewRecorder()
		r.ServeHTTP(escCreateRec, escCreate)
		if escCreateRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when non-owner grants permission they lack, got %d body=%s", escCreateRec.Code, escCreateRec.Body.String())
		}

		// Can mint a subset role (fest.read) -> 201, then cannot escalate it to fest.audit.read -> 403.
		subCreate := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+rf.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Read Helper","is_organiser":false,"permissions":["fest.read"]}`)))
		authJr(subCreate)
		subCreateRec := httptest.NewRecorder()
		r.ServeHTTP(subCreateRec, subCreate)
		if subCreateRec.Code != http.StatusCreated {
			t.Fatalf("expected 201 creating subset role, got %d body=%s", subCreateRec.Code, subCreateRec.Body.String())
		}
		var subRole GroupResponse
		_ = json.Unmarshal(subCreateRec.Body.Bytes(), &subRole)

		escPatch := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+rf.Slug+"/roles/"+subRole.ID,
			bytes.NewReader([]byte(`{"permissions":["fest.audit.read"]}`)))
		authJr(escPatch)
		escPatchRec := httptest.NewRecorder()
		r.ServeHTTP(escPatchRec, escPatch)
		if escPatchRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when non-owner escalates role permissions, got %d", escPatchRec.Code)
		}

		// Cannot edit or delete organiser role (holds permissions junior admin lacks) -> 403.
		delOrgRole := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+rf.Slug+"/roles/"+roleIDs[SystemGroupOrganiser], nil)
		authJr(delOrgRole)
		delOrgRoleRec := httptest.NewRecorder()
		r.ServeHTTP(delOrgRoleRec, delOrgRole)
		if delOrgRoleRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when junior admin tries to delete higher-privileged organiser role, got %d", delOrgRoleRec.Code)
		}
	})

	// 9. Fest-scoped audit logs end-to-end (outbox -> RabbitMQ -> audit worker -> GET /audit-logs + RBAC).
	t.Run("fest-scoped audit logs respect isolation, filtering, pagination, and fest.audit.read permission", func(t *testing.T) {
		createFest := func(name string) FestResponse {
			req := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"`+name+`"}`)))
			authOwner(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create %s status=%d body=%s", name, rec.Code, rec.Body.String())
			}
			var fr FestResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &fr)
			return fr
		}

		festA := createFest("Audit Fest Alpha")
		festB := createFest("Audit Fest Beta")

		// Add an organiser (no fest.audit.read) and a custom Auditor role (has fest.audit.read) to festA.
		_, authOrg := seedUser("audit-org@example.com", "Audit Org")
		_, authAuditor := seedUser("auditor@example.com", "Fest Auditor")

		addOrg := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+festA.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"audit-org@example.com","name":"Audit Org"}`)))
		authOwner(addOrg)
		addOrgRec := httptest.NewRecorder()
		r.ServeHTTP(addOrgRec, addOrg)
		if addOrgRec.Code != http.StatusCreated {
			t.Fatalf("add org status=%d body=%s", addOrgRec.Code, addOrgRec.Body.String())
		}

		createAudRole := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+festA.Slug+"/roles",
			bytes.NewReader([]byte(`{"name":"Auditor","is_organiser":true,"permissions":["fest.audit.read"]}`)))
		authOwner(createAudRole)
		createAudRoleRec := httptest.NewRecorder()
		r.ServeHTTP(createAudRoleRec, createAudRole)
		if createAudRoleRec.Code != http.StatusCreated {
			t.Fatalf("create auditor role status=%d body=%s", createAudRoleRec.Code, createAudRoleRec.Body.String())
		}
		var audRole GroupResponse
		_ = json.Unmarshal(createAudRoleRec.Body.Bytes(), &audRole)

		addAud := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+festA.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"auditor@example.com","name":"Fest Auditor","role_ids":["`+audRole.ID+`"]}`)))
		authOwner(addAud)
		addAudRec := httptest.NewRecorder()
		r.ServeHTTP(addAudRec, addAud)
		if addAudRec.Code != http.StatusCreated {
			t.Fatalf("add auditor status=%d body=%s", addAudRec.Code, addAudRec.Body.String())
		}

		// Relay pending audit outbox rows through real RabbitMQ into the real audit worker -> audit_logs table.
		auditBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
			URL:            env.rabbitURL,
			QueueName:      auditMod.QueueName,
			DLQName:        auditMod.DLQName,
			ConsumerPrefix: "audit-fest-e2e",
			Prefetch:       20,
			MaxRetries:     2,
			PublishTimeout: 5 * time.Second,
			Logger:         quietLogger,
		})
		if err != nil {
			t.Fatalf("init audit broker: %v", err)
		}
		defer func() { _ = auditBroker.Close() }()

		relay := outbox.NewRelay(env.pgPool, map[string]amqpqueue.Broker{auditMod.QueueName: auditBroker}, outbox.RelayConfig{
			BatchSize: 100,
			Logger:    quietLogger,
		})
		for {
			n, err := relay.ProcessBatch(ctx)
			if err != nil {
				t.Fatalf("relay audit batch: %v", err)
			}
			if n == 0 {
				break
			}
		}

		wCtx, wCancel := context.WithCancel(ctx)
		defer wCancel()
		auditRepo := auditMod.NewRepository(env.pgPool)
		go func() {
			_ = worker.Run(wCtx, []worker.Worker{auditMod.NewWorker(auditBroker, auditRepo, 2, quietLogger)})
		}()

		// Wait until festA has >= 4 persisted audit rows (fest.create, 2x member_added, role_created).
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var cnt int
			if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE fest_id = $1`, festA.ID).Scan(&cnt); err == nil && cnt >= 4 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}

		// Organiser (no fest.audit.read) gets 403.
		orgAuditReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+festA.Slug+"/audit-logs", nil)
		authOrg(orgAuditReq)
		orgAuditRec := httptest.NewRecorder()
		r.ServeHTTP(orgAuditRec, orgAuditReq)
		if orgAuditRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for organiser without fest.audit.read, got %d", orgAuditRec.Code)
		}

		// Custom Auditor role (has fest.audit.read) gets 200 and ONLY festA logs (no festB leakage).
		audReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+festA.Slug+"/audit-logs?limit=10&offset=0", nil)
		authAuditor(audReq)
		audRec := httptest.NewRecorder()
		r.ServeHTTP(audRec, audReq)
		if audRec.Code != http.StatusOK {
			t.Fatalf("auditor GET audit-logs status=%d body=%s", audRec.Code, audRec.Body.String())
		}
		var audResp AuditLogsResponse
		_ = json.Unmarshal(audRec.Body.Bytes(), &audResp)
		if audResp.Total < 4 || len(audResp.Logs) < 4 {
			t.Fatalf("expected >=4 audit logs for festA, got total=%d len=%d", audResp.Total, len(audResp.Logs))
		}
		for _, logRow := range audResp.Logs {
			if logRow.FestID != festA.ID {
				t.Fatalf("audit log isolation violated: got fest_id=%s, want %s", logRow.FestID, festA.ID)
			}
			if logRow.FestID == festB.ID {
				t.Fatalf("festB log leaked into festA audit logs")
			}
		}

		// Action filter + pagination: ?action=fest.create&limit=1 returns exactly 1 row.
		fltReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+festA.Slug+"/audit-logs?action=fest.create&limit=1&offset=0", nil)
		authOwner(fltReq)
		fltRec := httptest.NewRecorder()
		r.ServeHTTP(fltRec, fltReq)
		if fltRec.Code != http.StatusOK {
			t.Fatalf("filtered audit-logs status=%d body=%s", fltRec.Code, fltRec.Body.String())
		}
		var fltResp AuditLogsResponse
		_ = json.Unmarshal(fltRec.Body.Bytes(), &fltResp)
		if fltResp.Total != 1 || len(fltResp.Logs) != 1 || fltResp.Logs[0].Action != "fest.create" {
			t.Fatalf("unexpected filtered audit logs: %+v", fltResp)
		}
	})

	// 10. Fest preferences (draft/archived non-organiser visibility) & editing all fest info.
	t.Run("fest preferences control draft and archived visibility for non-organisers and allow full fest editing", func(t *testing.T) {
		_, authOwner := seedUser("prefs-owner@example.com", "Prefs Owner")
		cfReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"Prefs Fest"}`)))
		authOwner(cfReq)
		cfRec := httptest.NewRecorder()
		r.ServeHTTP(cfRec, cfReq)
		if cfRec.Code != http.StatusCreated {
			t.Fatalf("create fest status=%d body=%s", cfRec.Code, cfRec.Body.String())
		}
		var pf FestResponse
		_ = json.Unmarshal(cfRec.Body.Bytes(), &pf)
		if pf.Preferences.ShowInDraftToNonOrganisers || pf.Preferences.ShowInArchivedToNonOrganisers {
			t.Fatalf("expected default preferences false/false, got %+v", pf.Preferences)
		}

		// Lookup participant role ID and add a participant user.
		rolesReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+pf.Slug+"/roles", nil)
		authOwner(rolesReq)
		rolesRec := httptest.NewRecorder()
		r.ServeHTTP(rolesRec, rolesReq)
		var rolesResp RolesResponse
		_ = json.Unmarshal(rolesRec.Body.Bytes(), &rolesResp)
		var partRoleID string
		for _, rl := range rolesResp.Roles {
			if rl.Name == SystemGroupParticipant {
				partRoleID = rl.ID
			}
		}

		_, authP := seedUser("pref-part@example.com", "Pref Participant")
		addP := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+pf.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"pref-part@example.com","name":"Pref Participant","role_id":"`+partRoleID+`"}`)))
		authOwner(addP)
		addPRec := httptest.NewRecorder()
		r.ServeHTTP(addPRec, addP)
		if addPRec.Code != http.StatusCreated {
			t.Fatalf("add participant status=%d body=%s", addPRec.Code, addPRec.Body.String())
		}

		countMine := func(authFn func(*http.Request)) int {
			req := httptest.NewRequest(http.MethodGet, "/api/v3/fests/mine", nil)
			authFn(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			var resp MyFestsResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			return len(resp.Fests)
		}

		// Draft hidden by default for non-organiser.
		if got := countMine(authP); got != 0 {
			t.Fatalf("expected 0 fests for participant while draft is hidden, got %d", got)
		}

		// Enable show_in_draft_to_non_organisers via PATCH /preferences -> participant now sees it.
		pUpd := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+pf.Slug+"/preferences",
			bytes.NewReader([]byte(`{"show_in_draft_to_non_organisers":true}`)))
		authOwner(pUpd)
		pUpdRec := httptest.NewRecorder()
		r.ServeHTTP(pUpdRec, pUpd)
		if pUpdRec.Code != http.StatusOK {
			t.Fatalf("patch preferences status=%d body=%s", pUpdRec.Code, pUpdRec.Body.String())
		}
		if got := countMine(authP); got != 1 {
			t.Fatalf("expected 1 fest for participant after enabling draft visibility, got %d", got)
		}

		// Move fest to archived: hidden again because show_in_archived_to_non_organisers=false.
		if _, err := env.pgPool.Exec(ctx, `UPDATE fests SET status = 'archived' WHERE id = $1`, pf.ID); err != nil {
			t.Fatalf("archive fest: %v", err)
		}
		if got := countMine(authP); got != 0 {
			t.Fatalf("expected 0 fests for participant while archived is hidden, got %d", got)
		}

		// Edit ALL info + inline preferences via PATCH /{slug}, including setting & clearing dates.
		editAll := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+pf.Slug, bytes.NewReader([]byte(`{
			"name": "Prefs Fest Edited",
			"slug": "prefs-fest-edited",
			"start_date": "2026-10-01T00:00:00Z",
			"end_date": "2026-10-05T00:00:00Z",
			"preferences": { "show_in_archived_to_non_organisers": true }
		}`)))
		authOwner(editAll)
		editAllRec := httptest.NewRecorder()
		r.ServeHTTP(editAllRec, editAll)
		if editAllRec.Code != http.StatusOK {
			t.Fatalf("patch all fest info status=%d body=%s", editAllRec.Code, editAllRec.Body.String())
		}
		var edited FestResponse
		_ = json.Unmarshal(editAllRec.Body.Bytes(), &edited)
		if edited.Name != "Prefs Fest Edited" || edited.Slug != "prefs-fest-edited" ||
			edited.StartDate == nil || edited.EndDate == nil ||
			!edited.Preferences.ShowInArchivedToNonOrganisers {
			t.Fatalf("unexpected edited fest: %+v", edited)
		}

		// With ShowInArchivedToNonOrganisers=true, participants can view the archived fest (SYS-HIGH-10).
		if got := countMine(authP); got != 1 {
			t.Fatalf("expected 1 fest for participant on archived fest with ShowInArchivedToNonOrganisers=true, got %d", got)
		}

		// Clearing end_date to null works cleanly.
		clearEnd := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+edited.Slug, bytes.NewReader([]byte(`{"end_date":null}`)))
		authOwner(clearEnd)
		clearEndRec := httptest.NewRecorder()
		r.ServeHTTP(clearEndRec, clearEnd)
		if clearEndRec.Code != http.StatusOK {
			t.Fatalf("clear end_date status=%d body=%s", clearEndRec.Code, clearEndRec.Body.String())
		}
		var cleared FestResponse
		_ = json.Unmarshal(clearEndRec.Body.Bytes(), &cleared)
		if cleared.EndDate != nil || cleared.StartDate == nil {
			t.Fatalf("expected end_date=nil and start_date preserved, got start=%v end=%v", cleared.StartDate, cleared.EndDate)
		}

		// GET /preferences returns latest values.
		getP := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+edited.Slug+"/preferences", nil)
		authOwner(getP)
		getPRec := httptest.NewRecorder()
		r.ServeHTTP(getPRec, getP)
		if getPRec.Code != http.StatusOK {
			t.Fatalf("get preferences status=%d body=%s", getPRec.Code, getPRec.Body.String())
		}
		var prefResp FestPreferencesResponse
		_ = json.Unmarshal(getPRec.Body.Bytes(), &prefResp)
		if !prefResp.ShowInDraftToNonOrganisers || !prefResp.ShowInArchivedToNonOrganisers {
			t.Fatalf("expected both visibility flags true, got %+v", prefResp)
		}

		// Verify fest.preferences_updated audit event landed in outbox_events.
		var prefAuditCount int
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = 'fest.preferences_updated'`).Scan(&prefAuditCount); err != nil || prefAuditCount < 2 {
			t.Fatalf("expected >=2 fest.preferences_updated outbox rows, got %d err=%v", prefAuditCount, err)
		}
	})
}
