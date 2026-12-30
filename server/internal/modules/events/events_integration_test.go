package events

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
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/testinfra"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func makeTestPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x % 256), G: uint8(y % 256), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestEventsSponsorsTeams_FullStackWithTestcontainers(t *testing.T) {
	stack := testinfra.StartStack(t, testinfra.StackOptions{
		Postgres:    true,
		RabbitMQ:    true,
		MinIO:       true,
		MinIOBucket: "cadence-events-test",
		MinIOPublic: "/api/v3/media",
	})

	ctx := context.Background()
	quietLogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := &config.Config{
		JWTAccessSecret: "events-test-jwt-secret-32-bytes-ok",
		JWTAccessExpiry: time.Hour,
	}
	cm := utils.NewCookieManager("events-test-cookie-secret-32-bytes", "", false, "lax")

	outboxWriter := outbox.NewWriter(stack.PGPool)
	auditRecorder := auditMod.NewOutboxRecorder(outboxWriter)

	festsRepo := fests.NewRepository(stack.PGPool, outboxWriter, auditRecorder)
	festsSvc := fests.NewService(festsRepo, stack.Store)
	festsHandler := fests.NewHandler(festsSvc)

	eventsRepo := NewRepository(stack.PGPool, outboxWriter, auditRecorder)
	eventsSvc := NewService(eventsRepo, festsSvc, stack.Store)
	eventsHandler := NewHandler(eventsSvc)

	r := chi.NewRouter()
	r.Use(ratelimit.DeviceIDMiddleware(cm))
	r.Route("/api/v3", func(r chi.Router) {
		media.RegisterRoutes(r, stack.Store)
		fests.RegisterRoutes(r, festsHandler, auth.AuthMiddleware(cfg, cm))
		RegisterRoutes(r, eventsHandler, auth.AuthMiddleware(cfg, cm))
	})

	seedUser := func(email, name string) (string, func(*http.Request)) {
		uid := uuid.NewString()
		if _, err := stack.PGPool.Exec(ctx, `INSERT INTO users (id, email, name) VALUES ($1, $2, $3)`, uid, email, name); err != nil {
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

	_, authOwner := seedUser("owner@example.com", "Fest Owner")
	_, authOrg := seedUser("org@example.com", "Event Organiser")
	part1ID, authPart1 := seedUser("p1@example.com", "Player One")
	part2ID, authPart2 := seedUser("p2@example.com", "Player Two")
	part3ID, authPart3 := seedUser("p3@example.com", "Player Three")
	_, authOutsider := seedUser("outsider@example.com", "Outsider User")

	// Create fest with explicit date boundaries: Oct 10..Oct 15, 2026, active so participants can view it.
	festStart := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	festEnd := time.Date(2026, 10, 15, 23, 59, 0, 0, time.UTC)

	createFestBody, _ := json.Marshal(map[string]any{
		"name":       "MegaFest 2026",
		"start_date": festStart,
		"end_date":   festEnd,
	})
	cfReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader(createFestBody))
	authOwner(cfReq)
	cfRec := httptest.NewRecorder()
	r.ServeHTTP(cfRec, cfReq)
	if cfRec.Code != http.StatusCreated {
		t.Fatalf("create fest status=%d body=%s", cfRec.Code, cfRec.Body.String())
	}
	var fest fests.FestResponse
	_ = json.Unmarshal(cfRec.Body.Bytes(), &fest)
	if _, err := stack.PGPool.Exec(ctx, `UPDATE fests SET status = 'active' WHERE id = $1`, fest.ID); err != nil {
		t.Fatalf("activate fest: %v", err)
	}

	// Fetch participant role ID.
	rlReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/roles", nil)
	authOwner(rlReq)
	rlRec := httptest.NewRecorder()
	r.ServeHTTP(rlRec, rlReq)
	var rolesResp fests.RolesResponse
	_ = json.Unmarshal(rlRec.Body.Bytes(), &rolesResp)
	var partRoleID string
	for _, rl := range rolesResp.Roles {
		if rl.Name == fests.SystemGroupParticipant {
			partRoleID = rl.ID
		}
	}

	// Add organiser & participant members.
	addMember := func(email, roleID string) fests.MemberResponse {
		payload := `{"email":"` + email + `"}`
		if roleID != "" {
			payload = `{"email":"` + email + `","role_id":"` + roleID + `"}`
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/members", bytes.NewReader([]byte(payload)))
		authOwner(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("add member %s status=%d body=%s", email, rec.Code, rec.Body.String())
		}
		var m fests.MemberResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}
	orgMember := addMember("org@example.com", "")
	part1Member := addMember("p1@example.com", partRoleID)

	// Start shared multi-kind WebP media worker (sponsor logos + event banners) on real RabbitMQ + MinIO.
	mediaBroker, err := amqpqueue.NewAMQPBroker(amqpqueue.Config{
		URL:            stack.RabbitURL,
		QueueName:      media.QueueName,
		DLQName:        media.DLQName,
		ConsumerPrefix: "events-media-e2e",
		Prefetch:       4,
		MaxRetries:     2,
		PublishTimeout: 5 * time.Second,
		Logger:         quietLogger,
	})
	if err != nil {
		t.Fatalf("init media broker: %v", err)
	}
	defer func() { _ = mediaBroker.Close() }()

	relay := outbox.NewRelay(stack.PGPool, map[string]amqpqueue.Broker{media.QueueName: mediaBroker}, outbox.RelayConfig{
		BatchSize: 50,
		Logger:    quietLogger,
	})
	wCtx, wCancel := context.WithCancel(ctx)
	defer wCancel()
	go func() {
		_ = worker.Run(wCtx, []worker.Worker{media.NewMultiWorker(mediaBroker, stack.Store, map[string]media.ImageUpdater{
			media.KindFestLogo:    media.AdaptFestLogoUpdater(festsRepo),
			media.KindSponsorLogo: festsRepo.SponsorLogoUpdater(),
			media.KindEventBanner: eventsRepo.BannerUpdater(),
		}, 2, quietLogger)})
	}()

	// 1. Fest Sponsors CRUD + WebP logo upload.
	var sponsor fests.SponsorResponse
	t.Run("fest sponsors CRUD and async WebP logo upload", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/sponsors",
			bytes.NewReader([]byte(`{"name":"Acme Corp","title":"Title Sponsor","website_url":"https://acme.example.com","sort_order":1}`)))
		authOrg(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create sponsor status=%d body=%s", rec.Code, rec.Body.String())
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &sponsor)

		// Upload sponsor logo -> relay -> worker -> MinIO WebP.
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		part, _ := mw.CreateFormFile("logo", "acme.png")
		_, _ = part.Write(makeTestPNG(t, 600, 600))
		_ = mw.Close()

		upReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/sponsors/"+sponsor.ID+"/logo", &body)
		upReq.Header.Set("Content-Type", mw.FormDataContentType())
		authOrg(upReq)
		upRec := httptest.NewRecorder()
		r.ServeHTTP(upRec, upReq)
		if upRec.Code != http.StatusAccepted {
			t.Fatalf("upload sponsor logo status=%d body=%s", upRec.Code, upRec.Body.String())
		}
		if _, err := relay.ProcessBatch(ctx); err != nil {
			t.Fatalf("relay sponsor logo: %v", err)
		}

		deadline := time.Now().Add(15 * time.Second)
		var ready *fests.Sponsor
		for time.Now().Before(deadline) {
			sp, err := festsRepo.GetSponsorByID(ctx, fest.ID, sponsor.ID)
			if err == nil && sp.LogoStatus == fests.LogoStatusReady && sp.LogoURL != nil {
				ready = sp
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if ready == nil {
			t.Fatal("timed out waiting for sponsor logo WebP conversion")
		}
		proxyRec := httptest.NewRecorder()
		r.ServeHTTP(proxyRec, httptest.NewRequest(http.MethodGet, *ready.LogoURL, nil))
		if proxyRec.Code != http.StatusOK || proxyRec.Header().Get("Content-Type") != "image/webp" {
			t.Fatalf("sponsor logo proxy failed: status=%d ct=%q", proxyRec.Code, proxyRec.Header().Get("Content-Type"))
		}
	})

	// 2. Event CRUD, fest boundary enforcement, POC & sponsor validation, Markdown, and WebP banner.
	var teamEvent EventResponse
	t.Run("event CRUD enforces fest date bounds, organiser POCs, same-fest sponsors, markdown, and banner WebP", func(t *testing.T) {
		// Outside fest start_date -> 400.
		badStart, _ := json.Marshal(map[string]any{
			"name":       "Too Early Event",
			"start_time": festStart.Add(-2 * time.Hour),
			"end_time":   festStart.Add(2 * time.Hour),
		})
		reqBad := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(badStart))
		authOrg(reqBad)
		recBad := httptest.NewRecorder()
		r.ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for event outside fest boundary, got %d body=%s", recBad.Code, recBad.Body.String())
		}

		// Non-organiser participant as POC -> 400.
		badPOC, _ := json.Marshal(map[string]any{
			"name":           "Bad POC Event",
			"start_time":     festStart.Add(1 * time.Hour),
			"end_time":       festStart.Add(3 * time.Hour),
			"poc_member_ids": []string{part1Member.ID},
		})
		reqPOC := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(badPOC))
		authOrg(reqPOC)
		recPOC := httptest.NewRecorder()
		r.ServeHTTP(recPOC, reqPOC)
		if recPOC.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for non-organiser POC, got %d body=%s", recPOC.Code, recPOC.Body.String())
		}

		// Valid published team event with Markdown, organiser POC, linked sponsor, approval required, size 2..3.
		mdDesc := "# Hackathon 2026\n\n- Build cool stuff\n- **No sleep**"
		validBody, _ := json.Marshal(map[string]any{
			"name":                   "Hackathon 2026",
			"description":            mdDesc,
			"venue":                  "Main Auditorium",
			"start_time":             festStart.Add(24 * time.Hour),
			"end_time":               festStart.Add(48 * time.Hour),
			"status":                 "published",
			"visibility":             "public",
			"participation_mode":     "team",
			"can_form_teams":         true,
			"min_team_size":          2,
			"max_team_size":          3,
			"teams_require_approval": true,
			"allow_multiple_teams":   false,
			"poc_member_ids":         []string{orgMember.ID},
			"sponsor_ids":            []string{sponsor.ID},
		})
		reqOK := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(validBody))
		authOrg(reqOK)
		recOK := httptest.NewRecorder()
		r.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusCreated {
			t.Fatalf("create event status=%d body=%s", recOK.Code, recOK.Body.String())
		}
		_ = json.Unmarshal(recOK.Body.Bytes(), &teamEvent)
		if teamEvent.Slug != "hackathon-2026" || teamEvent.Description != mdDesc ||
			len(teamEvent.POCs) != 1 || len(teamEvent.Sponsors) != 1 || teamEvent.Sponsors[0].ID != sponsor.ID {
			t.Fatalf("unexpected created event: %+v", teamEvent)
		}

		// Attempting to shrink fest end_date before event end_time -> 409 Conflict!
		shrinkFest, _ := json.Marshal(map[string]any{"end_date": festStart.Add(12 * time.Hour)})
		shReq := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug, bytes.NewReader(shrinkFest))
		authOwner(shReq)
		shRec := httptest.NewRecorder()
		r.ServeHTTP(shRec, shReq)
		if shRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when shrinking fest dates across existing event, got %d body=%s", shRec.Code, shRec.Body.String())
		}

		// Upload event banner -> WebP conversion on MinIO -> public proxy.
		var bBuf bytes.Buffer
		mw := multipart.NewWriter(&bBuf)
		part, _ := mw.CreateFormFile("banner", "hack.png")
		_, _ = part.Write(makeTestPNG(t, 1600, 900))
		_ = mw.Close()

		banReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+teamEvent.Slug+"/banner", &bBuf)
		banReq.Header.Set("Content-Type", mw.FormDataContentType())
		authOrg(banReq)
		banRec := httptest.NewRecorder()
		r.ServeHTTP(banRec, banReq)
		if banRec.Code != http.StatusAccepted {
			t.Fatalf("upload banner status=%d body=%s", banRec.Code, banRec.Body.String())
		}
		if _, err := relay.ProcessBatch(ctx); err != nil {
			t.Fatalf("relay banner job: %v", err)
		}
		deadline := time.Now().Add(15 * time.Second)
		var readyEv *Event
		for time.Now().Before(deadline) {
			ev, err := eventsRepo.GetEventBySlug(ctx, fest.ID, teamEvent.Slug, false)
			if err == nil && ev.BannerStatus == BannerStatusReady && ev.BannerURL != nil {
				readyEv = ev
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if readyEv == nil {
			t.Fatal("timed out waiting for event banner WebP conversion")
		}
		proxyRec := httptest.NewRecorder()
		r.ServeHTTP(proxyRec, httptest.NewRequest(http.MethodGet, *readyEv.BannerURL, nil))
		if proxyRec.Code != http.StatusOK || proxyRec.Header().Get("Content-Type") != "image/webp" {
			t.Fatalf("event banner proxy failed: status=%d ct=%q", proxyRec.Code, proxyRec.Header().Get("Content-Type"))
		}
	})

	// 3. Restricted event visibility (lazy email allowlist + role allowlist).
	t.Run("restricted event visibility honors lazy email allowlist and fest role allowlist", func(t *testing.T) {
		const lazyVIP = "vip-lazy@example.com"
		body, _ := json.Marshal(map[string]any{
			"name":             "VIP Roundtable",
			"start_time":       festStart.Add(6 * time.Hour),
			"end_time":         festStart.Add(8 * time.Hour),
			"status":           "published",
			"visibility":       "restricted",
			"allowed_emails":   []string{lazyVIP},
			"allowed_role_ids": []string{partRoleID},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(body))
		authOrg(req)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create restricted event status=%d body=%s", rec.Code, rec.Body.String())
		}
		var vipEv EventResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &vipEv)

		// Outsider gets 403.
		outReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+vipEv.Slug, nil)
		authOutsider(outReq)
		outRec := httptest.NewRecorder()
		r.ServeHTTP(outRec, outReq)
		if outRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for outsider on restricted event, got %d", outRec.Code)
		}

		// Participant1 (holds allowed_role_ids) gets 200.
		p1Req := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+vipEv.Slug, nil)
		authPart1(p1Req)
		p1Rec := httptest.NewRecorder()
		r.ServeHTTP(p1Rec, p1Req)
		if p1Rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for allowlisted role on restricted event, got %d body=%s", p1Rec.Code, p1Rec.Body.String())
		}

		// Lazy email signs in later -> ClaimPendingAllowlist -> gets 200.
		vipID, authVIP := seedUser(lazyVIP, "VIP Guest")
		if err := eventsSvc.ClaimPendingAllowlist(ctx, vipID, lazyVIP); err != nil {
			t.Fatalf("ClaimPendingAllowlist: %v", err)
		}
		vipReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+vipEv.Slug, nil)
		authVIP(vipReq)
		vipRec := httptest.NewRecorder()
		r.ServeHTTP(vipRec, vipReq)
		if vipRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for lazy-claimed allowlisted email, got %d body=%s", vipRec.Code, vipRec.Body.String())
		}
	})

	// 4. Full team lifecycle: short code join, size bounds, multi-team guard, leader transfer, leave, kick, approval & lock.
	t.Run("team lifecycle: short code join, leader transfer, approval size bounds, post-approval lock, and multi-team toggle", func(t *testing.T) {
		baseURL := "/api/v3/fests/" + fest.Slug + "/events/" + teamEvent.Slug + "/teams"

		// Player 1 creates team -> status=pending, 8-char join_code, leader=p1.
		ctReq := httptest.NewRequest(http.MethodPost, baseURL, bytes.NewReader([]byte(`{"name":"Byte Busters"}`)))
		authPart1(ctReq)
		ctRec := httptest.NewRecorder()
		r.ServeHTTP(ctRec, ctReq)
		if ctRec.Code != http.StatusCreated {
			t.Fatalf("create team status=%d body=%s", ctRec.Code, ctRec.Body.String())
		}
		var team TeamResponse
		_ = json.Unmarshal(ctRec.Body.Bytes(), &team)
		if team.Status != TeamStatusPending || team.LeaderID != part1ID || len(team.JoinCode) != 8 {
			t.Fatalf("unexpected team: %+v", team)
		}

		// allow_multiple_teams=false -> Player 1 cannot create a second team (409).
		dupCreate := httptest.NewRequest(http.MethodPost, baseURL, bytes.NewReader([]byte(`{"name":"Second Team"}`)))
		authPart1(dupCreate)
		dupCreateRec := httptest.NewRecorder()
		r.ServeHTTP(dupCreateRec, dupCreate)
		if dupCreateRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when creating 2nd team with allow_multiple_teams=false, got %d", dupCreateRec.Code)
		}

		// Organiser trying to approve a 1-member team when min_team_size=2 -> 409.
		earlyApp := httptest.NewRequest(http.MethodPatch, baseURL+"/"+team.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(earlyApp)
		earlyAppRec := httptest.NewRecorder()
		r.ServeHTTP(earlyAppRec, earlyApp)
		if earlyAppRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 approving team below min_team_size, got %d body=%s", earlyAppRec.Code, earlyAppRec.Body.String())
		}

		// Player 2 joins via lowercase short code -> 200.
		j2Req := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+strings.ToLower(team.JoinCode)+`"}`)))
		authPart2(j2Req)
		j2Rec := httptest.NewRecorder()
		r.ServeHTTP(j2Rec, j2Req)
		if j2Rec.Code != http.StatusOK {
			t.Fatalf("player 2 join status=%d body=%s", j2Rec.Code, j2Rec.Body.String())
		}

		// Leader (Player 1) cannot leave while Player 2 remains (409).
		badLeave := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/leave", nil)
		authPart1(badLeave)
		badLeaveRec := httptest.NewRecorder()
		r.ServeHTTP(badLeaveRec, badLeave)
		if badLeaveRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for leader leaving while members remain, got %d", badLeaveRec.Code)
		}

		// Leader transfers leadership to Player 2 -> 200.
		trReq := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/transfer-leadership",
			bytes.NewReader([]byte(`{"user_id":"`+part2ID+`"}`)))
		authPart1(trReq)
		trRec := httptest.NewRecorder()
		r.ServeHTTP(trRec, trReq)
		if trRec.Code != http.StatusOK {
			t.Fatalf("transfer leadership status=%d body=%s", trRec.Code, trRec.Body.String())
		}
		var transferred TeamResponse
		_ = json.Unmarshal(trRec.Body.Bytes(), &transferred)
		if transferred.LeaderID != part2ID {
			t.Fatalf("expected leader_id=%s, got %s", part2ID, transferred.LeaderID)
		}

		// Organiser approves the 2-member team -> 200 (status=approved, now locked!).
		appReq := httptest.NewRequest(http.MethodPatch, baseURL+"/"+team.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(appReq)
		appRec := httptest.NewRecorder()
		r.ServeHTTP(appRec, appReq)
		if appRec.Code != http.StatusOK {
			t.Fatalf("approve team status=%d body=%s", appRec.Code, appRec.Body.String())
		}

		// Post-approval lock: Player 3 cannot join (409) and Player 1 cannot leave (409).
		j3Locked := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authPart3(j3Locked)
		j3LockedRec := httptest.NewRecorder()
		r.ServeHTTP(j3LockedRec, j3Locked)
		if j3LockedRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 joining locked approved team, got %d", j3LockedRec.Code)
		}
		l1Locked := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/leave", nil)
		authPart1(l1Locked)
		l1LockedRec := httptest.NewRecorder()
		r.ServeHTTP(l1LockedRec, l1Locked)
		if l1LockedRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 leaving locked approved team, got %d", l1LockedRec.Code)
		}

		// Organiser unapproves back to pending -> Player 3 joins (3/3), Player 1 leaves (2/3), Leader kicks Player 3 (1/3), Leader leaves -> auto-disbands!
		unapp := httptest.NewRequest(http.MethodPatch, baseURL+"/"+team.ID+"/review", bytes.NewReader([]byte(`{"status":"pending"}`)))
		authOrg(unapp)
		unappRec := httptest.NewRecorder()
		r.ServeHTTP(unappRec, unapp)
		if unappRec.Code != http.StatusOK {
			t.Fatalf("unapprove team status=%d", unappRec.Code)
		}

		j3OK := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authPart3(j3OK)
		j3OKRec := httptest.NewRecorder()
		r.ServeHTTP(j3OKRec, j3OK)
		if j3OKRec.Code != http.StatusOK {
			t.Fatalf("player 3 join after unlock status=%d body=%s", j3OKRec.Code, j3OKRec.Body.String())
		}

		// Now at max_team_size=3 -> outsider join rejected with 409 ErrTeamFull.
		jFull := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authOutsider(jFull)
		jFullRec := httptest.NewRecorder()
		r.ServeHTTP(jFullRec, jFull)
		if jFullRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when team is full, got %d body=%s", jFullRec.Code, jFullRec.Body.String())
		}

		// Player 1 leaves, Player 2 (leader) kicks Player 3, then Player 2 leaves -> auto-disbands.
		l1OK := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/leave", nil)
		authPart1(l1OK)
		l1OKRec := httptest.NewRecorder()
		r.ServeHTTP(l1OKRec, l1OK)
		if l1OKRec.Code != http.StatusOK {
			t.Fatalf("player 1 leave status=%d body=%s", l1OKRec.Code, l1OKRec.Body.String())
		}

		kick3 := httptest.NewRequest(http.MethodDelete, baseURL+"/"+team.ID+"/members/"+part3ID, nil)
		authPart2(kick3)
		kick3Rec := httptest.NewRecorder()
		r.ServeHTTP(kick3Rec, kick3)
		if kick3Rec.Code != http.StatusOK {
			t.Fatalf("kick player 3 status=%d body=%s", kick3Rec.Code, kick3Rec.Body.String())
		}

		soleLeave := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/leave", nil)
		authPart2(soleLeave)
		soleLeaveRec := httptest.NewRecorder()
		r.ServeHTTP(soleLeaveRec, soleLeave)
		if soleLeaveRec.Code != http.StatusOK || !strings.Contains(soleLeaveRec.Body.String(), `"disbanded":true`) {
			t.Fatalf("expected auto-disband on sole leader leave, got status=%d body=%s", soleLeaveRec.Code, soleLeaveRec.Body.String())
		}

		// Verify audit events for sponsors, events, and teams landed in outbox_events.
		var auditCnt int
		if err := stack.PGPool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT event_type)
			FROM outbox_events
			WHERE event_type IN (
				'fest.sponsor_created', 'fest.event_created',
				'fest.team_created', 'fest.team_member_joined',
				'fest.team_leader_transferred', 'fest.team_reviewed',
				'fest.team_member_kicked', 'fest.team_disbanded'
			)
		`).Scan(&auditCnt); err != nil || auditCnt != 8 {
			t.Fatalf("expected all 8 distinct sponsor/event/team audit types in outbox_events, got %d err=%v", auditCnt, err)
		}
	})
}
