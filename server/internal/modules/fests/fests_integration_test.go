package fests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/database"
	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/storage"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcminio "github.com/testcontainers/testcontainers-go/modules/minio"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcrabbit "github.com/testcontainers/testcontainers-go/modules/rabbitmq"
	"github.com/testcontainers/testcontainers-go/wait"
)

type festsTestEnv struct {
	pgPool    *pgxpool.Pool
	rabbitURL string
	store     *storage.R2Store
	cleanup   func()
}

func startFestsTestEnv(t *testing.T) *festsTestEnv {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	var (
		pgCont, rmqCont, minioCont testcontainers.Container
		pgURL, rmqURL, minioEP     string
		pgErr, rmqErr, minioErr    error
		wg                         sync.WaitGroup
	)

	wg.Add(3)
	go func() {
		defer wg.Done()
		c, err := tcpostgres.Run(ctx,
			"postgres:16",
			tcpostgres.WithDatabase("cadence_fests_test"),
			tcpostgres.WithUsername("testuser"),
			tcpostgres.WithPassword("testpass"),
			testcontainers.WithWaitStrategy(
				wait.ForLog("database system is ready to accept connections").
					WithOccurrence(2).
					WithStartupTimeout(60*time.Second),
			),
		)
		if err != nil {
			pgErr = err
			return
		}
		pgCont = c
		pgURL, pgErr = c.ConnectionString(ctx, "sslmode=disable")
	}()

	go func() {
		defer wg.Done()
		c, err := tcrabbit.Run(ctx, "rabbitmq:4.3.6-management")
		if err != nil {
			rmqErr = err
			return
		}
		rmqCont = c
		rmqURL, rmqErr = c.AmqpURL(ctx)
	}()

	go func() {
		defer wg.Done()
		c, err := tcminio.Run(ctx,
			"cgr.dev/chainguard/minio:latest",
			tcminio.WithUsername("minioadmin"),
			tcminio.WithPassword("minioadmin"),
		)
		if err != nil {
			minioErr = err
			return
		}
		minioCont = c
		minioEP, minioErr = c.ConnectionString(ctx)
	}()
	wg.Wait()

	cleanup := func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer ccancel()
		for _, c := range []testcontainers.Container{pgCont, rmqCont, minioCont} {
			if c != nil {
				_ = c.Terminate(cctx)
			}
		}
	}

	if pgErr != nil {
		cleanup()
		t.Fatalf("start postgres: %v", pgErr)
	}
	if rmqErr != nil {
		cleanup()
		t.Fatalf("start rabbitmq: %v", rmqErr)
	}
	if minioErr != nil {
		cleanup()
		t.Fatalf("start minio: %v", minioErr)
	}

	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		cleanup()
		t.Fatal("resolve test file path")
	}
	migrationsDir := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "..", "migrations"))
	mig, err := migrate.New("file://"+migrationsDir, pgURL)
	if err != nil {
		cleanup()
		t.Fatalf("init migrate: %v", err)
	}
	if err := mig.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		cleanup()
		t.Fatalf("run migrations: %v", err)
	}
	_, _ = mig.Close()

	pool, err := database.NewPool(ctx, pgURL)
	if err != nil {
		cleanup()
		t.Fatalf("connect postgres: %v", err)
	}

	r2Store, err := storage.NewR2Store(storage.R2Config{
		Endpoint:        minioEP,
		AccessKeyID:     "minioadmin",
		SecretAccessKey: "minioadmin",
		Bucket:          "cadence-media-test",
		PublicBaseURL:   "/api/v3/media",
		UseSSL:          false,
		Region:          "us-east-1",
	})
	if err != nil {
		pool.Close()
		cleanup()
		t.Fatalf("init minio store: %v", err)
	}
	if err := r2Store.EnsureBucket(ctx); err != nil {
		pool.Close()
		cleanup()
		t.Fatalf("ensure minio bucket: %v", err)
	}

	return &festsTestEnv{
		pgPool:    pool,
		rabbitURL: rmqURL,
		store:     r2Store,
		cleanup: func() {
			pool.Close()
			cleanup()
		},
	}
}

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
	env := startFestsTestEnv(t)
	defer env.cleanup()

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
			if g.Name == SystemGroupOrganiser && len(g.Permissions) != 0 {
				t.Fatalf("expected organiser group to have 0 permissions for now, got %v", g.Permissions)
			}
		}

		// Verify strongly-typed audit event landed in outbox_events.
		var auditCount int
		if err := env.pgPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = 'fest.create'`).Scan(&auditCount); err != nil || auditCount < 2 {
			t.Fatalf("expected >=2 fest.create outbox rows, got %d err=%v", auditCount, err)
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
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for non-image upload, got %d", rec.Code)
		}
	})
}
