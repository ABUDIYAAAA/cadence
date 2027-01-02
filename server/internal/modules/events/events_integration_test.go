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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/media"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/modules/tasks"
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
	festsRepo.
		WithEventBoundsChecker(eventsRepo.HasEventsOutsideBoundsTx).
		WithExtraMediaKeysCollector(eventsRepo.CollectFestBannerKeysTx)
	eventsSvc := NewService(eventsRepo, festsSvc, stack.Store)
	eventsHandler := NewHandler(eventsSvc)

	tasksRepo := tasks.NewRepository(stack.PGPool, auditRecorder)
	tasksSvc := tasks.NewService(tasksRepo, festsSvc).
		WithEventOrganiserChecker(eventsSvc.IsEventOrganiserForLink)
	tasksHandler := tasks.NewHandler(tasksSvc)

	eventsSvc.WithFestTasksProvider(func(
		ctx context.Context,
		festID, userID string,
		canReadAllTasks bool,
		organiserEventIDs, organiserItemIDs []string,
		from, to *time.Time,
		includeUnscheduled bool,
	) ([]FestTimelineTask, error) {
		rows, err := tasksSvc.ListTasksForFestTimeline(ctx, festID, userID, canReadAllTasks, organiserEventIDs, organiserItemIDs, from, to, includeUnscheduled)
		if err != nil {
			return nil, err
		}
		out := make([]FestTimelineTask, 0, len(rows))
		for _, row := range rows {
			out = append(out, FestTimelineTask{
				ID:          row.ID,
				Title:       row.Title,
				Description: row.Description,
				Status:      row.Status,
				Priority:    row.Priority,
				Deadline:    row.Deadline,
				LinkedType:  row.LinkedType,
				LinkedID:    row.LinkedID,
			})
		}
		return out, nil
	})

	r := chi.NewRouter()
	r.Use(ratelimit.DeviceIDMiddleware(cm))
	r.Route("/api/v3", func(r chi.Router) {
		media.RegisterRoutes(r, stack.Store)
		fests.RegisterRoutes(r, festsHandler, auth.AuthMiddleware(cfg, cm))
		RegisterRoutes(r, eventsHandler, auth.AuthMiddleware(cfg, cm))
		tasks.RegisterRoutes(r, tasksHandler, auth.AuthMiddleware(cfg, cm))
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
	_, authPart4 := seedUser("p4@example.com", "Player Four")
	_, authOutsider := seedUser("outsider@example.com", "Outsider User")

	// Create fest with explicit future date boundaries relative to now, active so members can view it.
	festStart := time.Now().UTC().Truncate(time.Second).Add(24 * time.Hour)
	festEnd := festStart.Add(5 * 24 * time.Hour)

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
	var partRoleID, orgRoleID string
	for _, rl := range rolesResp.Roles {
		if rl.Name == fests.SystemGroupParticipant {
			partRoleID = rl.ID
		}
		if rl.Name == fests.SystemGroupOrganiser {
			orgRoleID = rl.ID
		}
	}

	// Add organiser & participant members.
	addMember := func(email, roleID string) fests.MemberResponse {
		name := strings.Split(email, "@")[0]
		payload := `{"email":"` + email + `","name":"` + name + `"}`
		if roleID != "" {
			payload = `{"email":"` + email + `","name":"` + name + `","role_id":"` + roleID + `"}`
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
	orgMember := addMember("org@example.com", orgRoleID)
	part1Member := addMember("p1@example.com", partRoleID)
	_ = addMember("p2@example.com", partRoleID)
	_ = addMember("p3@example.com", partRoleID)
	_ = addMember("p4@example.com", partRoleID)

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

		// Lazy email added to fest as participant & signs in later -> ClaimPendingAllowlist -> gets 200.
		vipID, authVIP := seedUser(lazyVIP, "VIP Guest")
		_ = addMember(lazyVIP, partRoleID)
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

	// 4. Full team lifecycle: short code join, size bounds, multi-team guard, leader transfer, leave, kick, unified registration lock & auto-disband.
	t.Run("team lifecycle: short code join, leader transfer, registration lock, kick, and sole-leader auto-disband", func(t *testing.T) {
		baseURL := "/api/v3/fests/" + fest.Slug + "/events/" + teamEvent.Slug + "/teams"
		regURL := "/api/v3/fests/" + fest.Slug + "/events/" + teamEvent.Slug + "/registrations"

		// Player 1 creates team -> 8-char join_code, leader=p1, no active registration yet.
		ctReq := httptest.NewRequest(http.MethodPost, baseURL, bytes.NewReader([]byte(`{"name":"Byte Busters"}`)))
		authPart1(ctReq)
		ctRec := httptest.NewRecorder()
		r.ServeHTTP(ctRec, ctReq)
		if ctRec.Code != http.StatusCreated {
			t.Fatalf("create team status=%d body=%s", ctRec.Code, ctRec.Body.String())
		}
		var team TeamResponse
		_ = json.Unmarshal(ctRec.Body.Bytes(), &team)
		if team.RegistrationStatus != nil || team.LeaderID != part1ID || len(team.JoinCode) != 8 {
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

		// Leader (Player 2) submits team registration -> pending_approval, which immediately locks the roster!
		subReq := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/register", nil)
		authPart2(subReq)
		subRec := httptest.NewRecorder()
		r.ServeHTTP(subRec, subReq)
		if subRec.Code != http.StatusCreated {
			t.Fatalf("submit team registration status=%d body=%s", subRec.Code, subRec.Body.String())
		}
		var teamReg RegistrationResponse
		_ = json.Unmarshal(subRec.Body.Bytes(), &teamReg)
		if teamReg.Status != RegStatusPendingApproval {
			t.Fatalf("expected pending_approval, got %s", teamReg.Status)
		}

		// Organiser approves the registration -> confirmed!
		appReq := httptest.NewRequest(http.MethodPatch, regURL+"/"+teamReg.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(appReq)
		appRec := httptest.NewRecorder()
		r.ServeHTTP(appRec, appReq)
		if appRec.Code != http.StatusOK {
			t.Fatalf("approve team registration status=%d body=%s", appRec.Code, appRec.Body.String())
		}

		// Active registration lock: Player 3 cannot join (409), Player 1 cannot leave (409), Leader cannot disband (409).
		j3Locked := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authPart3(j3Locked)
		j3LockedRec := httptest.NewRecorder()
		r.ServeHTTP(j3LockedRec, j3Locked)
		if j3LockedRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 joining locked team, got %d", j3LockedRec.Code)
		}
		l1Locked := httptest.NewRequest(http.MethodPost, baseURL+"/"+team.ID+"/leave", nil)
		authPart1(l1Locked)
		l1LockedRec := httptest.NewRecorder()
		r.ServeHTTP(l1LockedRec, l1Locked)
		if l1LockedRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 leaving locked team, got %d", l1LockedRec.Code)
		}
		dLocked := httptest.NewRequest(http.MethodDelete, baseURL+"/"+team.ID, nil)
		authPart2(dLocked)
		dLockedRec := httptest.NewRecorder()
		r.ServeHTTP(dLockedRec, dLocked)
		if dLockedRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 disbanding team with active registration, got %d", dLockedRec.Code)
		}

		// Leader cancels registration (disband_team_on_cancel=false) -> roster unlocks!
		canReq := httptest.NewRequest(http.MethodPost, regURL+"/"+teamReg.ID+"/cancel", nil)
		authPart2(canReq)
		canRec := httptest.NewRecorder()
		r.ServeHTTP(canRec, canReq)
		if canRec.Code != http.StatusOK {
			t.Fatalf("cancel team registration status=%d body=%s", canRec.Code, canRec.Body.String())
		}

		// Now Player 3 joins (3/3), Player 4 blocked (max_team_size=3), Player 1 leaves, Leader kicks Player 3, Leader leaves -> auto-disbands!
		j3OK := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authPart3(j3OK)
		j3OKRec := httptest.NewRecorder()
		r.ServeHTTP(j3OKRec, j3OK)
		if j3OKRec.Code != http.StatusOK {
			t.Fatalf("player 3 join after unlock status=%d body=%s", j3OKRec.Code, j3OKRec.Body.String())
		}

		// Now at max_team_size=3 -> Player 4 join rejected with 409 ErrTeamFull.
		jFull := httptest.NewRequest(http.MethodPost, baseURL+"/join", bytes.NewReader([]byte(`{"join_code":"`+team.JoinCode+`"}`)))
		authPart4(jFull)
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

		// Verify audit events for sponsors, events, teams, and registrations landed in outbox_events.
		var auditCnt int
		if err := stack.PGPool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT event_type)
			FROM outbox_events
			WHERE event_type IN (
				'fest.sponsor_created', 'fest.event_created',
				'fest.team_created', 'fest.team_member_joined',
				'fest.team_leader_transferred', 'fest.registration_reviewed',
				'fest.team_member_kicked', 'fest.team_disbanded'
			)
		`).Scan(&auditCnt); err != nil || auditCnt != 8 {
			t.Fatalf("expected all 8 distinct sponsor/event/team/reg audit types in outbox_events, got %d err=%v", auditCnt, err)
		}
	})

	// 5. Event registrations: fest-membership gate, solo capacity/waitlist, auto_fifo vs manual promotion,
	//    allow_reregister preference, team registration + approval capacity check, and disband_team_on_cancel.
	t.Run("event registrations, preferences, capacity/waitlist promotion, and team registration approval", func(t *testing.T) {
		// Create a solo event with max_capacity=1, waitlist_enabled=true, reg_start in the past, reg_end=event.EndTime.
		now := time.Now().UTC()
		soloStart := festStart.Add(4 * time.Hour)
		soloEnd := festEnd.Add(-1 * time.Hour)
		regStart := now.Add(-1 * time.Hour)
		regEnd := soloEnd

		soloBody, _ := json.Marshal(map[string]any{
			"name":               "Solo Speedrun",
			"start_time":         soloStart,
			"end_time":           soloEnd,
			"reg_start":          regStart,
			"reg_end":            regEnd,
			"max_capacity":       1,
			"waitlist_enabled":   true,
			"status":             "published",
			"visibility":         "public",
			"participation_mode": "solo",
			"preferences": map[string]any{
				"waitlist_promotion_mode": "manual",
				"allow_reregister":        false,
			},
		})
		reqSolo := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(soloBody))
		authOrg(reqSolo)
		recSolo := httptest.NewRecorder()
		r.ServeHTTP(recSolo, reqSolo)
		if recSolo.Code != http.StatusCreated {
			t.Fatalf("create solo event status=%d body=%s", recSolo.Code, recSolo.Body.String())
		}
		var soloEv EventResponse
		_ = json.Unmarshal(recSolo.Body.Bytes(), &soloEv)

		regBase := "/api/v3/fests/" + fest.Slug + "/events/" + soloEv.Slug + "/registrations"

		// Outsider (not a fest member) is blocked with 403 even on a public event.
		outReg := httptest.NewRequest(http.MethodPost, regBase, nil)
		authOutsider(outReg)
		outRegRec := httptest.NewRecorder()
		r.ServeHTTP(outRegRec, outReg)
		if outRegRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-fest-member registration, got %d body=%s", outRegRec.Code, outRegRec.Body.String())
		}

		// Player 1 registers -> confirmed (1/1).
		r1 := httptest.NewRequest(http.MethodPost, regBase, nil)
		authPart1(r1)
		r1Rec := httptest.NewRecorder()
		r.ServeHTTP(r1Rec, r1)
		if r1Rec.Code != http.StatusCreated {
			t.Fatalf("p1 solo register status=%d body=%s", r1Rec.Code, r1Rec.Body.String())
		}
		var reg1 RegistrationResponse
		_ = json.Unmarshal(r1Rec.Body.Bytes(), &reg1)
		if reg1.Status != RegStatusConfirmed {
			t.Fatalf("expected p1 confirmed, got %s", reg1.Status)
		}

		// Player 2 registers -> waitlisted (capacity 1 full, waitlist enabled).
		r2 := httptest.NewRequest(http.MethodPost, regBase, nil)
		authPart2(r2)
		r2Rec := httptest.NewRecorder()
		r.ServeHTTP(r2Rec, r2)
		if r2Rec.Code != http.StatusCreated {
			t.Fatalf("p2 solo register status=%d body=%s", r2Rec.Code, r2Rec.Body.String())
		}
		var reg2 RegistrationResponse
		_ = json.Unmarshal(r2Rec.Body.Bytes(), &reg2)
		if reg2.Status != RegStatusWaitlisted {
			t.Fatalf("expected p2 waitlisted, got %s", reg2.Status)
		}

		// Manual mode: Player 1 cancels -> Player 2 stays waitlisted until organiser manually promotes.
		c1 := httptest.NewRequest(http.MethodPost, regBase+"/"+reg1.ID+"/cancel", nil)
		authPart1(c1)
		c1Rec := httptest.NewRecorder()
		r.ServeHTTP(c1Rec, c1)
		if c1Rec.Code != http.StatusOK {
			t.Fatalf("p1 cancel status=%d body=%s", c1Rec.Code, c1Rec.Body.String())
		}
		var c1Resp CancelRegistrationResponse
		_ = json.Unmarshal(c1Rec.Body.Bytes(), &c1Resp)
		if c1Resp.AutoPromoted != nil {
			t.Fatalf("expected no auto-promotion in manual mode, got %+v", c1Resp.AutoPromoted)
		}

		// allow_reregister=false -> Player 1 cannot re-register (409).
		re1 := httptest.NewRequest(http.MethodPost, regBase, nil)
		authPart1(re1)
		re1Rec := httptest.NewRecorder()
		r.ServeHTTP(re1Rec, re1)
		if re1Rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 when allow_reregister=false, got %d body=%s", re1Rec.Code, re1Rec.Body.String())
		}

		// Organiser manually promotes Player 2 -> confirmed.
		prom2 := httptest.NewRequest(http.MethodPost, regBase+"/"+reg2.ID+"/promote", nil)
		authOrg(prom2)
		prom2Rec := httptest.NewRecorder()
		r.ServeHTTP(prom2Rec, prom2)
		if prom2Rec.Code != http.StatusOK {
			t.Fatalf("manual promote p2 status=%d body=%s", prom2Rec.Code, prom2Rec.Body.String())
		}

		// Flip event preferences to waitlist_promotion_mode=auto_fifo, allow_reregister=true!
		prefPatch := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+soloEv.Slug+"/preferences",
			bytes.NewReader([]byte(`{"waitlist_promotion_mode":"auto_fifo","allow_reregister":true}`)))
		authOrg(prefPatch)
		prefPatchRec := httptest.NewRecorder()
		r.ServeHTTP(prefPatchRec, prefPatch)
		if prefPatchRec.Code != http.StatusOK {
			t.Fatalf("patch event preferences status=%d body=%s", prefPatchRec.Code, prefPatchRec.Body.String())
		}

		// Player 3 joins waitlist; Player 2 cancels -> Player 3 is auto-promoted atomically!
		r3 := httptest.NewRequest(http.MethodPost, regBase, nil)
		authPart3(r3)
		r3Rec := httptest.NewRecorder()
		r.ServeHTTP(r3Rec, r3)
		var reg3 RegistrationResponse
		_ = json.Unmarshal(r3Rec.Body.Bytes(), &reg3)
		if reg3.Status != RegStatusWaitlisted {
			t.Fatalf("expected p3 waitlisted, got %s", reg3.Status)
		}

		c2 := httptest.NewRequest(http.MethodPost, regBase+"/"+reg2.ID+"/cancel", nil)
		authPart2(c2)
		c2Rec := httptest.NewRecorder()
		r.ServeHTTP(c2Rec, c2)
		if c2Rec.Code != http.StatusOK {
			t.Fatalf("p2 cancel status=%d body=%s", c2Rec.Code, c2Rec.Body.String())
		}
		var c2Resp CancelRegistrationResponse
		_ = json.Unmarshal(c2Rec.Body.Bytes(), &c2Resp)
		if c2Resp.AutoPromoted == nil || c2Resp.AutoPromoted.ID != reg3.ID || c2Resp.AutoPromoted.Status != RegStatusConfirmed {
			t.Fatalf("expected p3 auto-promoted in auto_fifo mode, got %+v", c2Resp.AutoPromoted)
		}

		// Team registration with teams_require_approval=true & max_capacity=1:
		// Configure hackathon event (teamEvent) with max_capacity=1, waitlist_enabled=true, disband_team_on_cancel=true.
		updHack := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+teamEvent.Slug,
			bytes.NewReader([]byte(`{"max_capacity":1,"waitlist_enabled":true,"preferences":{"disband_team_on_cancel":true}}`)))
		authOrg(updHack)
		updHackRec := httptest.NewRecorder()
		r.ServeHTTP(updHackRec, updHack)
		if updHackRec.Code != http.StatusOK {
			t.Fatalf("update teamEvent cap status=%d body=%s", updHackRec.Code, updHackRec.Body.String())
		}

		tBase := "/api/v3/fests/" + fest.Slug + "/events/" + teamEvent.Slug + "/teams"
		tRegBase := "/api/v3/fests/" + fest.Slug + "/events/" + teamEvent.Slug + "/registrations"

		// Team A (p1 + p2) creates & submits -> pending_approval (does NOT consume capacity).
		ctA := httptest.NewRequest(http.MethodPost, tBase, bytes.NewReader([]byte(`{"name":"Team Alpha"}`)))
		authPart1(ctA)
		ctARec := httptest.NewRecorder()
		r.ServeHTTP(ctARec, ctA)
		var teamA TeamResponse
		_ = json.Unmarshal(ctARec.Body.Bytes(), &teamA)

		// Submitting before min_team_size=2 -> 409.
		subEarly := httptest.NewRequest(http.MethodPost, tBase+"/"+teamA.ID+"/register", nil)
		authPart1(subEarly)
		subEarlyRec := httptest.NewRecorder()
		r.ServeHTTP(subEarlyRec, subEarly)
		if subEarlyRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 submitting team below min_team_size, got %d", subEarlyRec.Code)
		}

		// p2 joins Team A -> now 2 members -> leader submits -> pending_approval.
		jp2 := httptest.NewRequest(http.MethodPost, tBase+"/join", bytes.NewReader([]byte(`{"join_code":"`+teamA.JoinCode+`"}`)))
		authPart2(jp2)
		r.ServeHTTP(httptest.NewRecorder(), jp2)

		subA := httptest.NewRequest(http.MethodPost, tBase+"/"+teamA.ID+"/register", nil)
		authPart1(subA)
		subARec := httptest.NewRecorder()
		r.ServeHTTP(subARec, subA)
		if subARec.Code != http.StatusCreated {
			t.Fatalf("submit team A status=%d body=%s", subARec.Code, subARec.Body.String())
		}
		var regA RegistrationResponse
		_ = json.Unmarshal(subARec.Body.Bytes(), &regA)
		if regA.Status != RegStatusPendingApproval {
			t.Fatalf("expected pending_approval, got %s", regA.Status)
		}

		// Organiser approves Team A registration -> confirmed (1/1 capacity consumed).
		revA := httptest.NewRequest(http.MethodPatch, tRegBase+"/"+regA.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(revA)
		revARec := httptest.NewRecorder()
		r.ServeHTTP(revARec, revA)
		if revARec.Code != http.StatusOK {
			t.Fatalf("approve reg A status=%d body=%s", revARec.Code, revARec.Body.String())
		}
		var approvedA RegistrationResponse
		_ = json.Unmarshal(revARec.Body.Bytes(), &approvedA)
		if approvedA.Status != RegStatusConfirmed {
			t.Fatalf("expected confirmed after approval, got %s", approvedA.Status)
		}

		// Leader cancels Team A registration with disband_team_on_cancel=true -> team disbanded,
		// AND cancelled registration row is preserved in DB with team_name_snapshot='Team Alpha'!
		canA := httptest.NewRequest(http.MethodPost, tRegBase+"/"+regA.ID+"/cancel", nil)
		authPart1(canA)
		canARec := httptest.NewRecorder()
		r.ServeHTTP(canARec, canA)
		if canARec.Code != http.StatusOK {
			t.Fatalf("cancel reg A status=%d body=%s", canARec.Code, canARec.Body.String())
		}
		var canAResp CancelRegistrationResponse
		_ = json.Unmarshal(canARec.Body.Bytes(), &canAResp)
		if !canAResp.TeamDisbanded || canAResp.Registration.TeamName == nil || *canAResp.Registration.TeamName != "Team Alpha" {
			t.Fatalf("expected team_disbanded=true with preserved team_name_snapshot='Team Alpha', got %+v", canAResp)
		}
		var preservedStatus string
		if err := stack.PGPool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE id = $1`, regA.ID).Scan(&preservedStatus); err != nil || preservedStatus != RegStatusCancelled {
			t.Fatalf("expected cancelled registration row preserved after team disband (ON DELETE SET NULL), got status=%q err=%v", preservedStatus, err)
		}

		// Organiser disbanding a confirmed team atomically cancels registration AND auto-promotes waitlisted team!
		updAuto := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+teamEvent.Slug+"/preferences",
			bytes.NewReader([]byte(`{"waitlist_promotion_mode":"auto_fifo"}`)))
		authOrg(updAuto)
		r.ServeHTTP(httptest.NewRecorder(), updAuto)

		// Team B (p1+p2) confirmed, Team C (p3+p4) waitlisted.
		ctB := httptest.NewRequest(http.MethodPost, tBase, bytes.NewReader([]byte(`{"name":"Team Bravo"}`)))
		authPart1(ctB)
		ctBRec := httptest.NewRecorder()
		r.ServeHTTP(ctBRec, ctB)
		var teamB TeamResponse
		_ = json.Unmarshal(ctBRec.Body.Bytes(), &teamB)
		r.ServeHTTP(httptest.NewRecorder(), func() *http.Request {
			req := httptest.NewRequest(http.MethodPost, tBase+"/join", bytes.NewReader([]byte(`{"join_code":"`+teamB.JoinCode+`"}`)))
			authPart2(req)
			return req
		}())
		subB := httptest.NewRequest(http.MethodPost, tBase+"/"+teamB.ID+"/register", nil)
		authPart1(subB)
		subBRec := httptest.NewRecorder()
		r.ServeHTTP(subBRec, subB)
		var regB RegistrationResponse
		_ = json.Unmarshal(subBRec.Body.Bytes(), &regB)
		revB := httptest.NewRequest(http.MethodPatch, tRegBase+"/"+regB.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(revB)
		r.ServeHTTP(httptest.NewRecorder(), revB)

		ctC := httptest.NewRequest(http.MethodPost, tBase, bytes.NewReader([]byte(`{"name":"Team Charlie"}`)))
		authPart3(ctC)
		ctCRec := httptest.NewRecorder()
		r.ServeHTTP(ctCRec, ctC)
		var teamC TeamResponse
		_ = json.Unmarshal(ctCRec.Body.Bytes(), &teamC)
		r.ServeHTTP(httptest.NewRecorder(), func() *http.Request {
			req := httptest.NewRequest(http.MethodPost, tBase+"/join", bytes.NewReader([]byte(`{"join_code":"`+teamC.JoinCode+`"}`)))
			authPart4(req)
			return req
		}())
		subC := httptest.NewRequest(http.MethodPost, tBase+"/"+teamC.ID+"/register", nil)
		authPart3(subC)
		subCRec := httptest.NewRecorder()
		r.ServeHTTP(subCRec, subC)
		var regC RegistrationResponse
		_ = json.Unmarshal(subCRec.Body.Bytes(), &regC)
		revC := httptest.NewRequest(http.MethodPatch, tRegBase+"/"+regC.ID+"/review", bytes.NewReader([]byte(`{"status":"approved"}`)))
		authOrg(revC)
		revCRec := httptest.NewRecorder()
		r.ServeHTTP(revCRec, revC)
		var reviewedC RegistrationResponse
		_ = json.Unmarshal(revCRec.Body.Bytes(), &reviewedC)
		if reviewedC.Status != RegStatusWaitlisted {
			t.Fatalf("expected Team Charlie waitlisted (capacity 1 full), got %s", reviewedC.Status)
		}

		// Organiser disbands Team Bravo -> regB becomes cancelled AND Team Charlie is auto-promoted to confirmed!
		disB := httptest.NewRequest(http.MethodDelete, tBase+"/"+teamB.ID, nil)
		authOrg(disB)
		disBRec := httptest.NewRecorder()
		r.ServeHTTP(disBRec, disB)
		if disBRec.Code != http.StatusOK {
			t.Fatalf("organiser disband Team Bravo status=%d body=%s", disBRec.Code, disBRec.Body.String())
		}
		var regCStatus string
		if err := stack.PGPool.QueryRow(ctx, `SELECT status FROM event_registrations WHERE id = $1`, regC.ID).Scan(&regCStatus); err != nil || regCStatus != RegStatusConfirmed {
			t.Fatalf("expected Team Charlie auto-promoted to confirmed when organiser disbanded Team Bravo, got %q err=%v", regCStatus, err)
		}

		// Concurrency race test: 8 concurrent users racing for max_capacity=2 (waitlist_enabled=false) ->
		// MUST confirm exactly 2 and reject 6 with 409 Conflict (zero oversell).
		raceBody, _ := json.Marshal(map[string]any{
			"name":               "Capacity Race Solo",
			"start_time":         festStart.Add(2 * time.Hour),
			"end_time":           festEnd.Add(-2 * time.Hour),
			"max_capacity":       2,
			"waitlist_enabled":   false,
			"status":             "published",
			"visibility":         "public",
			"participation_mode": "solo",
		})
		raceEvReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(raceBody))
		authOrg(raceEvReq)
		raceEvRec := httptest.NewRecorder()
		r.ServeHTTP(raceEvRec, raceEvReq)
		if raceEvRec.Code != http.StatusCreated {
			t.Fatalf("create race event status=%d body=%s", raceEvRec.Code, raceEvRec.Body.String())
		}
		var raceEv EventResponse
		_ = json.Unmarshal(raceEvRec.Body.Bytes(), &raceEv)

		const racers = 8
		authRacers := make([]func(*http.Request), racers)
		for i := 0; i < racers; i++ {
			em := "racer-" + uuid.NewString()[:8] + "@example.com"
			_, authFn := seedUser(em, "Racer")
			_ = addMember(em, partRoleID)
			authRacers[i] = authFn
		}

		var (
			wg        sync.WaitGroup
			createdOK atomic.Int32
			conflictN atomic.Int32
		)
		startCh := make(chan struct{})
		for i := 0; i < racers; i++ {
			wg.Add(1)
			authFn := authRacers[i]
			go func() {
				defer wg.Done()
				<-startCh
				req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+raceEv.Slug+"/registrations", nil)
				authFn(req)
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				switch rec.Code {
				case http.StatusCreated:
					createdOK.Add(1)
				case http.StatusConflict:
					conflictN.Add(1)
				default:
					t.Errorf("unexpected race status=%d body=%s", rec.Code, rec.Body.String())
				}
			}()
		}
		close(startCh)
		wg.Wait()
		if createdOK.Load() != 2 || conflictN.Load() != racers-2 {
			t.Fatalf("expected exactly 2 confirmed and %d conflicts, got confirmed=%d conflicts=%d", racers-2, createdOK.Load(), conflictN.Load())
		}
	})

	// 6. Event Organisers: full event-scoped management (except deleting the event or managing event organisers),
	//    zero permissions elsewhere, and full CRUD on linked event tasks.
	t.Run("event organisers get full event-scoped access including linked tasks, except event deletion and other events", func(t *testing.T) {
		// Create two draft events: evA (where p4 will be Event Organiser) and evB (where p4 has NO access).
		makeDraftEvent := func(name string) EventResponse {
			body, _ := json.Marshal(map[string]any{
				"name":               name,
				"start_time":         festStart.Add(3 * time.Hour),
				"end_time":           festEnd.Add(-3 * time.Hour),
				"status":             "draft",
				"visibility":         "restricted",
				"participation_mode": "solo",
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(body))
			authOrg(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create draft event %s status=%d body=%s", name, rec.Code, rec.Body.String())
			}
			var ev EventResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &ev)
			return ev
		}
		evA := makeDraftEvent("Scoped Event Alpha")
		evB := makeDraftEvent("Other Draft Event Beta")

		// Add a dedicated participant with ZERO fest permissions and promote them to Event Organiser on evA only.
		_, authEvOrg := seedUser("ev-org@example.com", "Scoped Event Org")
		evOrgMember := addMember("ev-org@example.com", partRoleID)

		addEO := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/organisers",
			bytes.NewReader([]byte(`{"member_id":"`+evOrgMember.ID+`"}`)))
		authOrg(addEO)
		addEORec := httptest.NewRecorder()
		r.ServeHTTP(addEORec, addEO)
		if addEORec.Code != http.StatusCreated {
			t.Fatalf("add event organiser status=%d body=%s", addEORec.Code, addEORec.Body.String())
		}

		// 1. Can view & edit evA (even while draft + restricted!), and update preferences.
		getA := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug, nil)
		authEvOrg(getA)
		getARec := httptest.NewRecorder()
		r.ServeHTTP(getARec, getA)
		if getARec.Code != http.StatusOK {
			t.Fatalf("event organiser GET draft evA status=%d body=%s", getARec.Code, getARec.Body.String())
		}

		patchA := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug,
			bytes.NewReader([]byte(`{"venue":"Hall 42","status":"published","visibility":"public"}`)))
		authEvOrg(patchA)
		patchARec := httptest.NewRecorder()
		r.ServeHTTP(patchARec, patchA)
		if patchARec.Code != http.StatusOK {
			t.Fatalf("event organiser PATCH evA status=%d body=%s", patchARec.Code, patchARec.Body.String())
		}
		// Ensure fest owner publishes evA so participants can register below (in case event-level publish routes to approval).
		pubA := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug,
			bytes.NewReader([]byte(`{"status":"published","visibility":"public"}`)))
		authOwner(pubA)
		pubARec := httptest.NewRecorder()
		r.ServeHTTP(pubARec, pubA)
		if pubARec.Code != http.StatusOK {
			t.Fatalf("owner publish evA status=%d body=%s", pubARec.Code, pubARec.Body.String())
		}

		prefA := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/preferences",
			bytes.NewReader([]byte(`{"waitlist_promotion_mode":"auto_fifo"}`)))
		authEvOrg(prefA)
		prefARec := httptest.NewRecorder()
		r.ServeHTTP(prefARec, prefA)
		if prefARec.Code != http.StatusOK {
			t.Fatalf("event organiser PATCH evA preferences status=%d body=%s", prefARec.Code, prefARec.Body.String())
		}

		// 2. CANNOT delete evA (403).
		delA := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug, nil)
		authEvOrg(delA)
		delARec := httptest.NewRecorder()
		r.ServeHTTP(delARec, delA)
		if delARec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser deleting evA, got %d", delARec.Code)
		}

		// 3. CANNOT self-delegate: event organiser adding a co-organiser is blocked (403);
		// fest-level organiser/owner must add & remove co-organisers.
		addOtherEO := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/organisers",
			bytes.NewReader([]byte(`{"member_id":"`+part1Member.ID+`"}`)))
		authEvOrg(addOtherEO)
		addOtherEORec := httptest.NewRecorder()
		r.ServeHTTP(addOtherEORec, addOtherEO)
		if addOtherEORec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser adding a co-organiser, got %d", addOtherEORec.Code)
		}
		addByOwner := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/organisers",
			bytes.NewReader([]byte(`{"member_id":"`+part1Member.ID+`"}`)))
		authOwner(addByOwner)
		addByOwnerRec := httptest.NewRecorder()
		r.ServeHTTP(addByOwnerRec, addByOwner)
		if addByOwnerRec.Code != http.StatusCreated {
			t.Fatalf("expected 201 for owner adding a co-organiser, got %d", addByOwnerRec.Code)
		}
		rmOtherEO := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/organisers/"+part1Member.ID, nil)
		authOwner(rmOtherEO)
		rmOtherEORec := httptest.NewRecorder()
		r.ServeHTTP(rmOtherEORec, rmOtherEO)
		if rmOtherEORec.Code != http.StatusOK {
			t.Fatalf("expected 200 removing temporary co-organiser, got %d", rmOtherEORec.Code)
		}

		// 4. CANNOT edit evB (403).
		patchB := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+evB.Slug,
			bytes.NewReader([]byte(`{"venue":"Hijacked"}`)))
		authEvOrg(patchB)
		patchBRec := httptest.NewRecorder()
		r.ServeHTTP(patchBRec, patchB)
		if patchBRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser editing unrelated evB, got %d", patchBRec.Code)
		}

		// 5. Can manage registrations inside evA (p1 registers, evOrg lists & cancels p1's registration).
		p1Reg := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/registrations", nil)
		authPart1(p1Reg)
		p1RegRec := httptest.NewRecorder()
		r.ServeHTTP(p1RegRec, p1Reg)
		var regP1 RegistrationResponse
		_ = json.Unmarshal(p1RegRec.Body.Bytes(), &regP1)

		listRegs := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/registrations", nil)
		authEvOrg(listRegs)
		listRegsRec := httptest.NewRecorder()
		r.ServeHTTP(listRegsRec, listRegs)
		if listRegsRec.Code != http.StatusOK {
			t.Fatalf("event organiser list registrations status=%d body=%s", listRegsRec.Code, listRegsRec.Body.String())
		}
		var regsResp RegistrationsResponse
		_ = json.Unmarshal(listRegsRec.Body.Bytes(), &regsResp)
		if len(regsResp.Registrations) != 1 {
			t.Fatalf("expected event organiser to see all 1 registrations, got %d", len(regsResp.Registrations))
		}

		// 6. Can create, list, toggle, and delete tasks linked to evA, but CANNOT create fest-wide or evB tasks!
		taskBase := "/api/v3/fests/" + fest.Slug + "/tasks"
		tA, _ := json.Marshal(map[string]any{
			"title":       "Prepare evA Slides",
			"linked_type": "event",
			"linked_id":   evA.ID,
		})
		ctAReq := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(tA))
		authEvOrg(ctAReq)
		ctARec := httptest.NewRecorder()
		r.ServeHTTP(ctARec, ctAReq)
		if ctARec.Code != http.StatusCreated {
			t.Fatalf("event organiser create linked task for evA status=%d body=%s", ctARec.Code, ctARec.Body.String())
		}
		var createdTask tasks.TaskResponse
		_ = json.Unmarshal(ctARec.Body.Bytes(), &createdTask)

		// Can delete their linked task in evA (200).
		delTask := httptest.NewRequest(http.MethodDelete, taskBase+"/"+createdTask.ID, nil)
		authEvOrg(delTask)
		delTaskRec := httptest.NewRecorder()
		r.ServeHTTP(delTaskRec, delTask)
		if delTaskRec.Code != http.StatusOK {
			t.Fatalf("event organiser delete linked task status=%d body=%s", delTaskRec.Code, delTaskRec.Body.String())
		}

		// CANNOT create an unlinked fest-wide task (403) or a task linked to evB (403).
		tWide := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader([]byte(`{"title":"Fest Wide Task"}`)))
		authEvOrg(tWide)
		tWideRec := httptest.NewRecorder()
		r.ServeHTTP(tWideRec, tWide)
		if tWideRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser creating fest-wide task, got %d", tWideRec.Code)
		}

		tB, _ := json.Marshal(map[string]any{"title": "Sneaky evB Task", "linked_type": "event", "linked_id": evB.ID})
		ctBReq := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(tB))
		authEvOrg(ctBReq)
		ctBRec := httptest.NewRecorder()
		r.ServeHTTP(ctBRec, ctBReq)
		if ctBRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser creating task on evB, got %d", ctBRec.Code)
		}

		// Removing event organiser immediately revokes access to evA (403 on PATCH).
		rmEO := httptest.NewRequest(http.MethodDelete, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug+"/organisers/"+evOrgMember.ID, nil)
		authOrg(rmEO)
		rmEORec := httptest.NewRecorder()
		r.ServeHTTP(rmEORec, rmEO)
		if rmEORec.Code != http.StatusOK {
			t.Fatalf("remove event organiser status=%d body=%s", rmEORec.Code, rmEORec.Body.String())
		}

		patchAfterRm := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+evA.Slug, bytes.NewReader([]byte(`{"venue":"Nope"}`)))
		authEvOrg(patchAfterRm)
		patchAfterRmRec := httptest.NewRecorder()
		r.ServeHTTP(patchAfterRmRec, patchAfterRm)
		if patchAfterRmRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 after event organiser removed, got %d", patchAfterRmRec.Code)
		}
	})

	t.Run("Prizes_Links_Files_Timeline_And_TimelineTasks", func(t *testing.T) {
		evStart := festStart.Add(6 * time.Hour)
		evEnd := evStart.Add(24 * time.Hour)

		// 1. Create event with optional text prizes.
		createBody, _ := json.Marshal(map[string]any{
			"name":         "Hackathon 2026",
			"venue":        "Main Auditorium",
			"start_time":   evStart,
			"end_time":     evEnd,
			"status":       "published",
			"visibility":   "public",
			"first_prize":  "₹50,000 + MacBook Air",
			"second_prize": "₹25,000",
			"third_prize":  "₹10,000 + Swag Kit",
		})
		ceReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(createBody))
		authOrg(ceReq)
		ceRec := httptest.NewRecorder()
		r.ServeHTTP(ceRec, ceReq)
		if ceRec.Code != http.StatusCreated {
			t.Fatalf("create hackathon status=%d body=%s", ceRec.Code, ceRec.Body.String())
		}
		var ev EventResponse
		_ = json.Unmarshal(ceRec.Body.Bytes(), &ev)
		if ev.FirstPrize == nil || *ev.FirstPrize != "₹50,000 + MacBook Air" ||
			ev.SecondPrize == nil || *ev.SecondPrize != "₹25,000" ||
			ev.ThirdPrize == nil || *ev.ThirdPrize != "₹10,000 + Swag Kit" {
			t.Fatalf("unexpected prizes: %+v %+v %+v", ev.FirstPrize, ev.SecondPrize, ev.ThirdPrize)
		}
		if ev.TimelinePublic {
			t.Fatalf("expected timeline_public to default to false")
		}

		// Clear third_prize to null via PATCH.
		patchPrize := httptest.NewRequest(http.MethodPatch, "/api/v3/fests/"+fest.Slug+"/events/"+ev.Slug,
			bytes.NewReader([]byte(`{"third_prize":null}`)))
		authOrg(patchPrize)
		patchPrizeRec := httptest.NewRecorder()
		r.ServeHTTP(patchPrizeRec, patchPrize)
		if patchPrizeRec.Code != http.StatusOK {
			t.Fatalf("clear third_prize status=%d body=%s", patchPrizeRec.Code, patchPrizeRec.Body.String())
		}
		var evPatched EventResponse
		_ = json.Unmarshal(patchPrizeRec.Body.Bytes(), &evPatched)
		if evPatched.ThirdPrize != nil || evPatched.FirstPrize == nil {
			t.Fatalf("expected third_prize nil and first_prize preserved, got first=%v third=%v", evPatched.FirstPrize, evPatched.ThirdPrize)
		}

		// Promote a fresh participant user to Event Organiser for this event (zero fest-level perms).
		_, authLead := seedUser("tl-lead@example.com", "Timeline Lead")
		leadMember := addMember("tl-lead@example.com", partRoleID)

		addEOReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+ev.Slug+"/organisers",
			bytes.NewReader([]byte(`{"member_id":"`+leadMember.ID+`"}`)))
		authOrg(addEOReq)
		addEORec := httptest.NewRecorder()
		r.ServeHTTP(addEORec, addEOReq)
		if addEORec.Code != http.StatusCreated {
			t.Fatalf("add event organiser status=%d body=%s", addEORec.Code, addEORec.Body.String())
		}

		evBase := "/api/v3/fests/" + fest.Slug + "/events/" + ev.Slug

		// 2. Event Links CRUD (performed by Event Organiser).
		addLinkReq := httptest.NewRequest(http.MethodPost, evBase+"/links",
			bytes.NewReader([]byte(`{"name":"Rulebook","url":"https://example.com/rules","sort_order":1}`)))
		authLead(addLinkReq)
		addLinkRec := httptest.NewRecorder()
		r.ServeHTTP(addLinkRec, addLinkReq)
		if addLinkRec.Code != http.StatusCreated {
			t.Fatalf("create event link status=%d body=%s", addLinkRec.Code, addLinkRec.Body.String())
		}
		var link EventLinkResponse
		_ = json.Unmarshal(addLinkRec.Body.Bytes(), &link)

		updLinkReq := httptest.NewRequest(http.MethodPatch, evBase+"/links/"+link.ID,
			bytes.NewReader([]byte(`{"name":"Official Rulebook"}`)))
		authLead(updLinkReq)
		updLinkRec := httptest.NewRecorder()
		r.ServeHTTP(updLinkRec, updLinkReq)
		if updLinkRec.Code != http.StatusOK {
			t.Fatalf("update event link status=%d body=%s", updLinkRec.Code, updLinkRec.Body.String())
		}

		// 3. Event File Uploads (PDF allowed -> stored in MinIO -> served via /api/v3/media/*; .html rejected).
		uploadMultipart := func(filename, displayName string, content []byte, authFn func(*http.Request)) *httptest.ResponseRecorder {
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			if displayName != "" {
				_ = mw.WriteField("name", displayName)
			}
			fw, err := mw.CreateFormFile("file", filename)
			if err != nil {
				t.Fatalf("create form file: %v", err)
			}
			_, _ = fw.Write(content)
			_ = mw.Close()

			req := httptest.NewRequest(http.MethodPost, evBase+"/files", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			authFn(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			return rec
		}

		// Reject disallowed .html file (400).
		badRec := uploadMultipart("xss.html", "Bad File", []byte("<html><script>alert(1)</script></html>"), authLead)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for .html upload, got %d body=%s", badRec.Code, badRec.Body.String())
		}

		// Upload valid PDF.
		pdfPayload := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
		pdfRec := uploadMultipart("problem-statement.pdf", "Problem Statement", pdfPayload, authLead)
		if pdfRec.Code != http.StatusCreated {
			t.Fatalf("upload pdf status=%d body=%s", pdfRec.Code, pdfRec.Body.String())
		}
		var uploadedFile EventFileResponse
		_ = json.Unmarshal(pdfRec.Body.Bytes(), &uploadedFile)
		if uploadedFile.ContentType != "application/pdf" || uploadedFile.SizeBytes != int64(len(pdfPayload)) {
			t.Fatalf("unexpected uploaded file metadata: %+v", uploadedFile)
		}

		// Verify GET /api/v3/media/* streams the uploaded PDF with application/pdf.
		mediaReq := httptest.NewRequest(http.MethodGet, uploadedFile.FileURL, nil)
		authOwner(mediaReq)
		mediaRec := httptest.NewRecorder()
		r.ServeHTTP(mediaRec, mediaReq)
		if mediaRec.Code != http.StatusOK {
			t.Fatalf("GET media proxy for uploaded PDF status=%d body=%s", mediaRec.Code, mediaRec.Body.String())
		}
		if ct := mediaRec.Header().Get("Content-Type"); ct != "application/pdf" {
			t.Fatalf("expected Content-Type application/pdf, got %q", ct)
		}
		if !bytes.Equal(mediaRec.Body.Bytes(), pdfPayload) {
			t.Fatalf("downloaded PDF bytes do not match uploaded payload")
		}

		// Verify GET /events/{eventSlug} hydrates both links and files.
		getEvReq := httptest.NewRequest(http.MethodGet, evBase, nil)
		authPart1(getEvReq)
		getEvRec := httptest.NewRecorder()
		r.ServeHTTP(getEvRec, getEvReq)
		if getEvRec.Code != http.StatusOK {
			t.Fatalf("GET event status=%d body=%s", getEvRec.Code, getEvRec.Body.String())
		}
		var hydrated EventResponse
		_ = json.Unmarshal(getEvRec.Body.Bytes(), &hydrated)
		if len(hydrated.Links) != 1 || hydrated.Links[0].Name != "Official Rulebook" {
			t.Fatalf("expected 1 hydrated link, got %+v", hydrated.Links)
		}
		if len(hydrated.Files) != 1 || hydrated.Files[0].ID != uploadedFile.ID {
			t.Fatalf("expected 1 hydrated file, got %+v", hydrated.Files)
		}

		// Delete file -> succeeds and enqueues R2 cleanup job.
		delFileReq := httptest.NewRequest(http.MethodDelete, evBase+"/files/"+uploadedFile.ID, nil)
		authLead(delFileReq)
		delFileRec := httptest.NewRecorder()
		r.ServeHTTP(delFileRec, delFileReq)
		if delFileRec.Code != http.StatusOK {
			t.Fatalf("delete event file status=%d body=%s", delFileRec.Code, delFileRec.Body.String())
		}

		// 4. Event Timeline CRUD & boundary enforcement.
		// Out-of-bounds timeline item rejected with 409.
		oobBody, _ := json.Marshal(map[string]any{
			"title":      "Too Late Ceremony",
			"start_time": evEnd.Add(1 * time.Hour),
		})
		oobReq := httptest.NewRequest(http.MethodPost, evBase+"/timeline", bytes.NewReader(oobBody))
		authLead(oobReq)
		oobRec := httptest.NewRecorder()
		r.ServeHTTP(oobRec, oobReq)
		if oobRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for out-of-bounds timeline item, got %d body=%s", oobRec.Code, oobRec.Body.String())
		}

		// Create two timeline steps inside [evStart, evEnd].
		step1Start := evStart.Add(1 * time.Hour)
		step1End := evStart.Add(2 * time.Hour)
		step1Body, _ := json.Marshal(map[string]any{
			"title":       "Opening Ceremony",
			"description": "Kickoff & theme reveal",
			"venue":       "Auditorium A",
			"start_time":  step1Start,
			"end_time":    step1End,
		})
		s1Req := httptest.NewRequest(http.MethodPost, evBase+"/timeline", bytes.NewReader(step1Body))
		authLead(s1Req)
		s1Rec := httptest.NewRecorder()
		r.ServeHTTP(s1Rec, s1Req)
		if s1Rec.Code != http.StatusCreated {
			t.Fatalf("create timeline step 1 status=%d body=%s", s1Rec.Code, s1Rec.Body.String())
		}
		var step1 TimelineItemResponse
		_ = json.Unmarshal(s1Rec.Body.Bytes(), &step1)

		step2Start := evStart.Add(18 * time.Hour)
		step2Body, _ := json.Marshal(map[string]any{
			"title":      "Final Judging",
			"start_time": step2Start,
		})
		s2Req := httptest.NewRequest(http.MethodPost, evBase+"/timeline", bytes.NewReader(step2Body))
		authLead(s2Req)
		s2Rec := httptest.NewRecorder()
		r.ServeHTTP(s2Rec, s2Req)
		if s2Rec.Code != http.StatusCreated {
			t.Fatalf("create timeline step 2 status=%d body=%s", s2Rec.Code, s2Rec.Body.String())
		}
		var step2 TimelineItemResponse
		_ = json.Unmarshal(s2Rec.Body.Bytes(), &step2)

		// Shrinking event end_time before step2Start must fail with 409.
		shrinkBody, _ := json.Marshal(map[string]any{"end_time": evStart.Add(12 * time.Hour)})
		shrinkReq := httptest.NewRequest(http.MethodPatch, evBase, bytes.NewReader(shrinkBody))
		authOrg(shrinkReq)
		shrinkRec := httptest.NewRecorder()
		r.ServeHTTP(shrinkRec, shrinkReq)
		if shrinkRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 shrinking event end_time across timeline item, got %d body=%s", shrinkRec.Code, shrinkRec.Body.String())
		}

		// 5. Timeline visibility gating: participant gets 403 while private, 200 after making public.
		partTLReq := httptest.NewRequest(http.MethodGet, evBase+"/timeline", nil)
		authPart1(partTLReq)
		partTLRec := httptest.NewRecorder()
		r.ServeHTTP(partTLRec, partTLReq)
		if partTLRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for participant reading private timeline, got %d body=%s", partTLRec.Code, partTLRec.Body.String())
		}

		// Event Organiser CAN read private timeline (200).
		leadTLReq := httptest.NewRequest(http.MethodGet, evBase+"/timeline", nil)
		authLead(leadTLReq)
		leadTLRec := httptest.NewRecorder()
		r.ServeHTTP(leadTLRec, leadTLReq)
		if leadTLRec.Code != http.StatusOK {
			t.Fatalf("expected 200 for event organiser reading private timeline, got %d", leadTLRec.Code)
		}

		// Toggle timeline_public = true.
		pubReq := httptest.NewRequest(http.MethodPatch, evBase+"/timeline/visibility", bytes.NewReader([]byte(`{"timeline_public":true}`)))
		authLead(pubReq)
		pubRec := httptest.NewRecorder()
		r.ServeHTTP(pubRec, pubReq)
		if pubRec.Code != http.StatusOK {
			t.Fatalf("toggle timeline visibility status=%d body=%s", pubRec.Code, pubRec.Body.String())
		}

		// Participant can now read timeline (200) and sees both items in chronological order.
		partTLReq2 := httptest.NewRequest(http.MethodGet, evBase+"/timeline", nil)
		authPart1(partTLReq2)
		partTLRec2 := httptest.NewRecorder()
		r.ServeHTTP(partTLRec2, partTLReq2)
		if partTLRec2.Code != http.StatusOK {
			t.Fatalf("expected 200 for participant reading public timeline, got %d body=%s", partTLRec2.Code, partTLRec2.Body.String())
		}
		var tlResp EventTimelineResponse
		_ = json.Unmarshal(partTLRec2.Body.Bytes(), &tlResp)
		if !tlResp.TimelinePublic || len(tlResp.Items) != 2 || tlResp.Items[0].ID != step1.ID || tlResp.Items[1].ID != step2.ID {
			t.Fatalf("unexpected timeline response: %+v", tlResp)
		}

		// 6. Tasks on the timeline: Event Organiser creates a task ON step1 AND a task IN BETWEEN steps on the event.
		taskBase := "/api/v3/fests/" + fest.Slug + "/tasks"
		stepTaskBody, _ := json.Marshal(map[string]any{
			"title":       "Mic check for Opening Ceremony",
			"deadline":    step1Start.Add(-15 * time.Minute),
			"linked_type": "timeline_item",
			"linked_id":   step1.ID,
		})
		stReq := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(stepTaskBody))
		authLead(stReq)
		stRec := httptest.NewRecorder()
		r.ServeHTTP(stRec, stReq)
		if stRec.Code != http.StatusCreated {
			t.Fatalf("event organiser create timeline_item task status=%d body=%s", stRec.Code, stRec.Body.String())
		}
		var stepTask tasks.TaskResponse
		_ = json.Unmarshal(stRec.Body.Bytes(), &stepTask)

		// Event Organiser can list tasks filtered by linked_type=timeline_item&linked_id=step1.ID.
		listStepTasks := httptest.NewRequest(http.MethodGet, taskBase+"?linked_type=timeline_item&linked_id="+step1.ID, nil)
		authLead(listStepTasks)
		listStepTasksRec := httptest.NewRecorder()
		r.ServeHTTP(listStepTasksRec, listStepTasks)
		if listStepTasksRec.Code != http.StatusOK {
			t.Fatalf("event organiser list timeline_item tasks status=%d body=%s", listStepTasksRec.Code, listStepTasksRec.Body.String())
		}

		// Create an in-between task linked to the parent event with deadline between step1 and step2.
		midTaskBody, _ := json.Marshal(map[string]any{
			"title":       "Distribute midnight snacks",
			"deadline":    evStart.Add(10 * time.Hour),
			"linked_type": "event",
			"linked_id":   ev.ID,
		})
		mtReq := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(midTaskBody))
		authLead(mtReq)
		mtRec := httptest.NewRecorder()
		r.ServeHTTP(mtRec, mtReq)
		if mtRec.Code != http.StatusCreated {
			t.Fatalf("event organiser create in-between event task status=%d body=%s", mtRec.Code, mtRec.Body.String())
		}
		var midTask tasks.TaskResponse
		_ = json.Unmarshal(mtRec.Body.Bytes(), &midTask)

		// Event Organiser can re-link midTask onto step2 (within their same event), but CANNOT detach it to fest-wide (403).
		relinkBody, _ := json.Marshal(map[string]any{"linked_type": "timeline_item", "linked_id": step2.ID})
		relinkReq := httptest.NewRequest(http.MethodPatch, taskBase+"/"+midTask.ID, bytes.NewReader(relinkBody))
		authLead(relinkReq)
		relinkRec := httptest.NewRecorder()
		r.ServeHTTP(relinkRec, relinkReq)
		if relinkRec.Code != http.StatusOK {
			t.Fatalf("expected 200 re-linking task to step2 in same event, got %d body=%s", relinkRec.Code, relinkRec.Body.String())
		}

		detachReq := httptest.NewRequest(http.MethodPatch, taskBase+"/"+midTask.ID, bytes.NewReader([]byte(`{"linked_type":null,"linked_id":null}`)))
		authLead(detachReq)
		detachRec := httptest.NewRecorder()
		r.ServeHTTP(detachRec, detachReq)
		if detachRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 detaching event task to fest-wide, got %d body=%s", detachRec.Code, detachRec.Body.String())
		}

		// Cleanup link & timeline item.
		delLinkReq := httptest.NewRequest(http.MethodDelete, evBase+"/links/"+link.ID, nil)
		authLead(delLinkReq)
		delLinkRec := httptest.NewRecorder()
		r.ServeHTTP(delLinkRec, delLinkReq)
		if delLinkRec.Code != http.StatusOK {
			t.Fatalf("delete event link status=%d", delLinkRec.Code)
		}

		delStepReq := httptest.NewRequest(http.MethodDelete, evBase+"/timeline/"+step2.ID, nil)
		authLead(delStepReq)
		delStepRec := httptest.NewRecorder()
		r.ServeHTTP(delStepRec, delStepReq)
		if delStepRec.Code != http.StatusOK {
			t.Fatalf("delete timeline step status=%d", delStepRec.Code)
		}

		// 7. Fest-level Unified Timeline & Tasks Calendar View.
		// Create an unscheduled fest-wide ops task + a scheduled fest-wide task on day 2.
		unschedBody, _ := json.Marshal(map[string]any{"title": "Order extra lanyards", "priority": "low"})
		uReq := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(unschedBody))
		authOrg(uReq)
		uRec := httptest.NewRecorder()
		r.ServeHTTP(uRec, uReq)
		if uRec.Code != http.StatusCreated {
			t.Fatalf("create unscheduled task status=%d body=%s", uRec.Code, uRec.Body.String())
		}

		day2Deadline := evStart.Add(30 * time.Hour)
		day2Body, _ := json.Marshal(map[string]any{"title": "Print certificates", "deadline": day2Deadline, "priority": "high"})
		d2Req := httptest.NewRequest(http.MethodPost, taskBase, bytes.NewReader(day2Body))
		authOrg(d2Req)
		d2Rec := httptest.NewRecorder()
		r.ServeHTTP(d2Rec, d2Req)
		if d2Rec.Code != http.StatusCreated {
			t.Fatalf("create day2 task status=%d body=%s", d2Rec.Code, d2Rec.Body.String())
		}

		// Fest Organiser GET /fests/{slug}/timeline?include_unscheduled=true sees events, timeline_items, scheduled tasks, and unscheduled tasks.
		festTLReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/timeline?include_unscheduled=true", nil)
		authOrg(festTLReq)
		festTLRec := httptest.NewRecorder()
		r.ServeHTTP(festTLRec, festTLReq)
		if festTLRec.Code != http.StatusOK {
			t.Fatalf("fest timeline status=%d body=%s", festTLRec.Code, festTLRec.Body.String())
		}
		var festTL FestTimelineResponse
		_ = json.Unmarshal(festTLRec.Body.Bytes(), &festTL)
		var sawEvent, sawStep, sawTask bool
		for _, it := range festTL.Items {
			switch it.Kind {
			case TimelineKindEvent:
				if it.ID == ev.ID {
					sawEvent = true
				}
			case TimelineKindTimelineItem:
				if it.ID == step1.ID {
					sawStep = true
				}
			case TimelineKindTask:
				if it.ID == stepTask.ID {
					sawTask = true
				}
			}
		}
		if !sawEvent || !sawStep || !sawTask {
			t.Fatalf("expected fest timeline to contain event (%v), timeline_item (%v), and task (%v)", sawEvent, sawStep, sawTask)
		}
		if len(festTL.UnscheduledTasks) == 0 {
			t.Fatalf("expected unscheduled_tasks when include_unscheduled=true")
		}

		// Participant GET /fests/{slug}/timeline sees published events & public timeline items, but ZERO internal ops tasks.
		partFestTLReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/timeline", nil)
		authPart1(partFestTLReq)
		partFestTLRec := httptest.NewRecorder()
		r.ServeHTTP(partFestTLRec, partFestTLReq)
		if partFestTLRec.Code != http.StatusOK {
			t.Fatalf("participant fest timeline status=%d body=%s", partFestTLRec.Code, partFestTLRec.Body.String())
		}
		var partFestTL FestTimelineResponse
		_ = json.Unmarshal(partFestTLRec.Body.Bytes(), &partFestTL)
		for _, it := range partFestTL.Items {
			if it.Kind == TimelineKindTask {
				t.Fatalf("participant should not see unassigned internal task %q on fest timeline", it.Title)
			}
		}

		// Tasks Calendar View: GET /fests/{slug}/tasks/calendar?from=...&to=...&tz=Asia/Kolkata&include_unscheduled=true
		calFrom := festStart.Format("2006-01-02")
		calTo := festEnd.Format("2006-01-02")
		calReq := httptest.NewRequest(http.MethodGet, taskBase+"/calendar?from="+calFrom+"&to="+calTo+"&tz=Asia/Kolkata&include_unscheduled=true", nil)
		authOrg(calReq)
		calRec := httptest.NewRecorder()
		r.ServeHTTP(calRec, calReq)
		if calRec.Code != http.StatusOK {
			t.Fatalf("task calendar status=%d body=%s", calRec.Code, calRec.Body.String())
		}
		var calResp tasks.TaskCalendarResponse
		_ = json.Unmarshal(calRec.Body.Bytes(), &calResp)
		if calResp.Timezone != "Asia/Kolkata" || calResp.TotalScheduled < 2 || len(calResp.Days) == 0 || calResp.UnscheduledCount < 1 || len(calResp.Unscheduled) < 1 {
			t.Fatalf("unexpected calendar response: tz=%s scheduled=%d days=%d unschedCount=%d unschedLen=%d",
				calResp.Timezone, calResp.TotalScheduled, len(calResp.Days), calResp.UnscheduledCount, len(calResp.Unscheduled))
		}

		// Event Organiser can view calendar filtered to their timeline_item (200), but NOT unfiltered fest calendar (403).
		evOrgCalReq := httptest.NewRequest(http.MethodGet, taskBase+"/calendar?from="+calFrom+"&to="+calTo+"&linked_type=timeline_item&linked_id="+step1.ID, nil)
		authLead(evOrgCalReq)
		evOrgCalRec := httptest.NewRecorder()
		r.ServeHTTP(evOrgCalRec, evOrgCalReq)
		if evOrgCalRec.Code != http.StatusOK {
			t.Fatalf("event organiser scoped task calendar status=%d body=%s", evOrgCalRec.Code, evOrgCalRec.Body.String())
		}
		unscopedCalReq := httptest.NewRequest(http.MethodGet, taskBase+"/calendar?from="+calFrom+"&to="+calTo, nil)
		authLead(unscopedCalReq)
		unscopedCalRec := httptest.NewRecorder()
		r.ServeHTTP(unscopedCalRec, unscopedCalReq)
		if unscopedCalRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for event organiser accessing unscoped fest task calendar, got %d", unscopedCalRec.Code)
		}
	})

	t.Run("CSV_Import_Teams_And_Solo_On_Hidden_Draft_Events_With_Lazy_Email_Binding", func(t *testing.T) {
		// 1. Create a HIDDEN (draft + restricted) team event (min=2, max=4).
		evStart := festStart.Add(8 * time.Hour)
		evEnd := evStart.Add(10 * time.Hour)
		hiddenTeamBody, _ := json.Marshal(map[string]any{
			"name":               "Secret Finals",
			"start_time":         evStart,
			"end_time":           evEnd,
			"status":             "draft",
			"visibility":         "restricted",
			"participation_mode": "team",
			"min_team_size":      2,
			"max_team_size":      4,
		})
		ctReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(hiddenTeamBody))
		authOrg(ctReq)
		ctRec := httptest.NewRecorder()
		r.ServeHTTP(ctRec, ctReq)
		if ctRec.Code != http.StatusCreated {
			t.Fatalf("create hidden team event status=%d body=%s", ctRec.Code, ctRec.Body.String())
		}
		var hiddenTeamEv EventResponse
		_ = json.Unmarshal(ctRec.Body.Bytes(), &hiddenTeamEv)

		// Upload multipart CSV with 2 valid teams (mixing existing + never-logged-in emails) + 1 undersized team.
		csvData := strings.Join([]string{
			"team_name,email,name,role",
			"Team Alpha,p1@example.com,Player One,member",
			"Team Alpha,newleader@example.com,New Leader,leader",
			"Team Beta,beta1@example.com,Beta One,",
			"Team Beta,beta2@example.com,Beta Two,",
			"Team Tiny,tiny@example.com,Solo Guy,",
		}, "\n")

		uploadTeamCSV := func() ImportTeamsResponse {
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			fw, _ := mw.CreateFormFile("file", "teams.csv")
			_, _ = fw.Write([]byte(csvData))
			_ = mw.Close()

			req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+hiddenTeamEv.Slug+"/teams/import?confirm_add_to_fest=true", &body)
			req.Header.Set("Content-Type", mw.FormDataContentType())
			authOrg(req)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("import teams CSV status=%d body=%s", rec.Code, rec.Body.String())
			}
			var resp ImportTeamsResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			return resp
		}

		imp := uploadTeamCSV()
		if imp.CreatedCount != 2 || imp.ErrorCount != 1 || imp.SkippedCount != 0 {
			t.Fatalf("expected created=2 error=1 skipped=0, got %+v", imp)
		}

		// Verify GET /teams returns both teams with confirmed registration and pending=true for newleader@example.com.
		listReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+hiddenTeamEv.Slug+"/teams", nil)
		authOrg(listReq)
		listRec := httptest.NewRecorder()
		r.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("list imported teams status=%d body=%s", listRec.Code, listRec.Body.String())
		}
		var teamsResp TeamsResponse
		_ = json.Unmarshal(listRec.Body.Bytes(), &teamsResp)
		if len(teamsResp.Teams) != 2 {
			t.Fatalf("expected 2 imported teams, got %d", len(teamsResp.Teams))
		}
		var alpha TeamResponse
		for _, tm := range teamsResp.Teams {
			if tm.Name == "Team Alpha" {
				alpha = tm
			}
		}
		if alpha.RegistrationStatus == nil || *alpha.RegistrationStatus != RegStatusConfirmed {
			t.Fatalf("expected Team Alpha auto-confirmed, got %v", alpha.RegistrationStatus)
		}
		if alpha.LeaderEmail != "newleader@example.com" || alpha.LeaderID != "" {
			t.Fatalf("expected pending leader_email=newleader@example.com with empty leader_id, got email=%q id=%q", alpha.LeaderEmail, alpha.LeaderID)
		}

		// Simulate newleader@example.com signing in via Kael -> ClaimPendingMemberships + ClaimPendingAllowlist bind user_id!
		newLeaderUID, _ := seedUser("newleader@example.com", "New Leader Real")
		if err := festsSvc.ClaimPendingMemberships(ctx, newLeaderUID, "newleader@example.com"); err != nil {
			t.Fatalf("claim fest memberships: %v", err)
		}
		if err := eventsSvc.ClaimPendingAllowlist(ctx, newLeaderUID, "newleader@example.com"); err != nil {
			t.Fatalf("claim event imports: %v", err)
		}

		getAlphaReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+hiddenTeamEv.Slug+"/teams/"+alpha.ID, nil)
		authOrg(getAlphaReq)
		getAlphaRec := httptest.NewRecorder()
		r.ServeHTTP(getAlphaRec, getAlphaReq)
		var alphaBound TeamResponse
		_ = json.Unmarshal(getAlphaRec.Body.Bytes(), &alphaBound)
		if alphaBound.LeaderID != newLeaderUID {
			t.Fatalf("expected leader_id=%s after Kael login claim, got %q", newLeaderUID, alphaBound.LeaderID)
		}

		// Re-importing the same CSV skips existing teams cleanly.
		imp2 := uploadTeamCSV()
		if imp2.CreatedCount != 0 || imp2.SkippedCount != 2 || imp2.ErrorCount != 1 {
			t.Fatalf("expected re-import created=0 skipped=2 error=1, got %+v", imp2)
		}

		// 2. Hidden (draft) solo event CSV import via text/csv.
		hiddenSoloBody, _ := json.Marshal(map[string]any{
			"name":               "Secret Solo Quiz",
			"start_time":         evStart,
			"end_time":           evEnd,
			"status":             "draft",
			"visibility":         "restricted",
			"participation_mode": "solo",
		})
		csReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events", bytes.NewReader(hiddenSoloBody))
		authOrg(csReq)
		csRec := httptest.NewRecorder()
		r.ServeHTTP(csRec, csReq)
		if csRec.Code != http.StatusCreated {
			t.Fatalf("create hidden solo event status=%d body=%s", csRec.Code, csRec.Body.String())
		}
		var hiddenSoloEv EventResponse
		_ = json.Unmarshal(csRec.Body.Bytes(), &hiddenSoloEv)

		soloCSV := "email,name\np1@example.com,Player One\nnewsolo@example.com,New Solo\n"
		soloImpReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/events/"+hiddenSoloEv.Slug+"/registrations/import?confirm_add_to_fest=true", strings.NewReader(soloCSV))
		soloImpReq.Header.Set("Content-Type", "text/csv")
		authOrg(soloImpReq)
		soloImpRec := httptest.NewRecorder()
		r.ServeHTTP(soloImpRec, soloImpReq)
		if soloImpRec.Code != http.StatusOK {
			t.Fatalf("import solo CSV status=%d body=%s", soloImpRec.Code, soloImpRec.Body.String())
		}
		var soloResp ImportSoloRegistrationsResponse
		_ = json.Unmarshal(soloImpRec.Body.Bytes(), &soloResp)
		if soloResp.CreatedCount != 2 || soloResp.ErrorCount != 0 {
			t.Fatalf("expected 2 solo registrations imported, got %+v", soloResp)
		}

		// Simulate newsolo@example.com logging in via Kael -> binds user_id on event_registrations.
		newSoloUID, _ := seedUser("newsolo@example.com", "New Solo Real")
		if err := eventsSvc.ClaimPendingAllowlist(ctx, newSoloUID, "newsolo@example.com"); err != nil {
			t.Fatalf("claim solo registration: %v", err)
		}

		listSoloRegs := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/events/"+hiddenSoloEv.Slug+"/registrations", nil)
		authOrg(listSoloRegs)
		listSoloRegsRec := httptest.NewRecorder()
		r.ServeHTTP(listSoloRegsRec, listSoloRegs)
		var soloRegs RegistrationsResponse
		_ = json.Unmarshal(listSoloRegsRec.Body.Bytes(), &soloRegs)
		var foundBound bool
		for _, reg := range soloRegs.Registrations {
			if reg.UserID != nil && *reg.UserID == newSoloUID && reg.Status == RegStatusConfirmed {
				foundBound = true
			}
		}
		if !foundBound {
			t.Fatalf("expected newsolo@example.com registration bound to %s, got %+v", newSoloUID, soloRegs.Registrations)
		}
	})
}
