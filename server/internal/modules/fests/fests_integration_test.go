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

		// Concurrent auto-slug creation with the exact same name: all 6 must succeed with unique slugs.
		const concurrent = 6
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
				authOwner(creq)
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

		// Verify default groups: owner (all perms + is_organiser=true) and organiser (is_organiser=true only).
		gReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+created.Slug+"/groups", nil)
		authOwner(gReq)
		gRec := httptest.NewRecorder()
		r.ServeHTTP(gRec, gReq)
		if gRec.Code != http.StatusOK {
			t.Fatalf("list groups status=%d body=%s", gRec.Code, gRec.Body.String())
		}
		var gResp GroupsResponse
		_ = json.Unmarshal(gRec.Body.Bytes(), &gResp)
		if len(gResp.Groups) != 2 {
			t.Fatalf("expected 2 default groups, got %d", len(gResp.Groups))
		}
		for _, g := range gResp.Groups {
			if !g.IsOrganiser || !g.IsSystem {
				t.Fatalf("expected system organiser group, got %+v", g)
			}
			if g.Name == SystemGroupOwner && len(g.Permissions) < 6 {
				t.Fatalf("expected owner group to have all 6 permissions, got %v", g.Permissions)
			}
			if g.Name == SystemGroupOrganiser && len(g.Permissions) != 2 {
				t.Fatalf("expected organiser group to have 2 permissions (fest.read, fest.members.manage), got %v", g.Permissions)
			}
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
		const inviteEmail = "lazy-org@example.com"
		addReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+created.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"`+inviteEmail+`"}`)))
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

		// Fetch groups to get ownerGroupID and organiserGroupID.
		gReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+mf.Slug+"/groups", nil)
		authOwner(gReq)
		gRec := httptest.NewRecorder()
		r.ServeHTTP(gRec, gReq)
		var gResp GroupsResponse
		_ = json.Unmarshal(gRec.Body.Bytes(), &gResp)
		var ownerGroupID, organiserGroupID string
		for _, g := range gResp.Groups {
			if g.Name == SystemGroupOwner {
				ownerGroupID = g.ID
			}
			if g.Name == SystemGroupOrganiser {
				organiserGroupID = g.ID
			}
		}

		// Seed two bound users: organiser1 and helper1.
		_, authOrg1 := seedUser("org1@example.com", "Organiser One")
		_, authHelper1 := seedUser("helper1@example.com", "Helper One")

		// Owner adds org1 (defaults to organiser group).
		addOrgReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members", bytes.NewReader([]byte(`{"email":"org1@example.com"}`)))
		authOwner(addOrgReq)
		addOrgRec := httptest.NewRecorder()
		r.ServeHTTP(addOrgRec, addOrgReq)
		if addOrgRec.Code != http.StatusCreated {
			t.Fatalf("add org1 status=%d body=%s", addOrgRec.Code, addOrgRec.Body.String())
		}
		var org1Member MemberResponse
		_ = json.Unmarshal(addOrgRec.Body.Bytes(), &org1Member)

		// Organiser adds helper1 (allowed via fest.members.manage).
		addHReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+mf.Slug+"/members", bytes.NewReader([]byte(`{"email":"helper1@example.com"}`)))
		authOrg1(addHReq)
		addHRec := httptest.NewRecorder()
		r.ServeHTTP(addHRec, addHReq)
		if addHRec.Code != http.StatusCreated {
			t.Fatalf("organiser add helper1 status=%d body=%s", addHRec.Code, addHRec.Body.String())
		}
		var helper1Member MemberResponse
		_ = json.Unmarshal(addHRec.Body.Bytes(), &helper1Member)

		// Organiser cannot assign the owner group to helper1 (403).
		escReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_ids":["`+ownerGroupID+`"]}`)))
		authOrg1(escReq)
		escRec := httptest.NewRecorder()
		r.ServeHTTP(escRec, escReq)
		if escRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 when assigning owner group, got %d body=%s", escRec.Code, escRec.Body.String())
		}

		// Organiser can update helper1's roles to organiserGroupID (200).
		okRoleReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+mf.Slug+"/members/"+helper1Member.ID,
			bytes.NewReader([]byte(`{"role_ids":["`+organiserGroupID+`"]}`)))
		authOrg1(okRoleReq)
		okRoleRec := httptest.NewRecorder()
		r.ServeHTTP(okRoleRec, okRoleReq)
		if okRoleRec.Code != http.StatusOK {
			t.Fatalf("expected 200 updating helper1 roles, got %d body=%s", okRoleRec.Code, okRoleRec.Body.String())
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
}
