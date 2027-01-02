package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/config"
	auditMod "devclubxnst.com/cadence/internal/modules/audit"
	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/testinfra"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func TestTasksModule_FullStackWithTestcontainers(t *testing.T) {
	stack := testinfra.StartStack(t, testinfra.StackOptions{
		Postgres: true,
	})
	ctx := context.Background()

	cfg := &config.Config{
		JWTAccessSecret: "tasks-test-jwt-secret-32-bytes-ok",
		JWTAccessExpiry: time.Hour,
	}
	cm := utils.NewCookieManager("tasks-test-cookie-secret-32-bytes", "", false, "lax")

	outboxWriter := outbox.NewWriter(stack.PGPool)
	auditRecorder := auditMod.NewOutboxRecorder(outboxWriter)

	festsRepo := fests.NewRepository(stack.PGPool, outboxWriter, auditRecorder)
	festsSvc := fests.NewService(festsRepo, nil)
	festsHandler := fests.NewHandler(festsSvc)

	tasksRepo := NewRepository(stack.PGPool, auditRecorder)
	tasksSvc := NewService(tasksRepo, festsSvc)
	tasksHandler := NewHandler(tasksSvc)

	r := chi.NewRouter()
	r.Use(ratelimit.DeviceIDMiddleware(cm))
	r.Route("/api/v3", func(r chi.Router) {
		fests.RegisterRoutes(r, festsHandler, auth.AuthMiddleware(cfg, cm))
		RegisterRoutes(r, tasksHandler, auth.AuthMiddleware(cfg, cm))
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

	ownerID, authOwner := seedUser("owner@example.com", "Fest Owner")
	_, authOrg := seedUser("org@example.com", "Fest Organiser")
	volID, authVol := seedUser("vol@example.com", "Fest Volunteer")
	_, authVol2 := seedUser("vol2@example.com", "Other Volunteer")
	_, authPart := seedUser("part@example.com", "Fest Participant")

	// Create fest
	cfReq := httptest.NewRequest(http.MethodPost, "/api/v3/fests", bytes.NewReader([]byte(`{"name":"TaskFest 2026"}`)))
	authOwner(cfReq)
	cfRec := httptest.NewRecorder()
	r.ServeHTTP(cfRec, cfReq)
	if cfRec.Code != http.StatusCreated {
		t.Fatalf("create fest status=%d body=%s", cfRec.Code, cfRec.Body.String())
	}
	var fest fests.FestResponse
	_ = json.Unmarshal(cfRec.Body.Bytes(), &fest)

	// Fetch roles
	rlReq := httptest.NewRequest(http.MethodGet, "/api/v3/fests/"+fest.Slug+"/roles", nil)
	authOwner(rlReq)
	rlRec := httptest.NewRecorder()
	r.ServeHTTP(rlRec, rlReq)
	var rolesResp fests.RolesResponse
	_ = json.Unmarshal(rlRec.Body.Bytes(), &rolesResp)
	roleByName := make(map[string]string)
	for _, rl := range rolesResp.Roles {
		roleByName[rl.Name] = rl.ID
	}

	addMember := func(email, roleName string) fests.MemberResponse {
		req := httptest.NewRequest(http.MethodPost, "/api/v3/fests/"+fest.Slug+"/members",
			bytes.NewReader([]byte(`{"email":"`+email+`","name":"`+roleName+`","role_id":"`+roleByName[roleName]+`"}`)))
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

	_ = addMember("org@example.com", fests.SystemGroupOrganiser)
	volMember := addMember("vol@example.com", fests.SystemGroupVolunteer)
	_ = addMember("vol2@example.com", fests.SystemGroupVolunteer)
	partMember := addMember("part@example.com", fests.SystemGroupParticipant)

	baseURL := "/api/v3/fests/" + fest.Slug + "/tasks"
	linkedEventID := uuid.NewString()
	if _, err := stack.PGPool.Exec(ctx, `
		INSERT INTO events (id, fest_id, slug, name, start_time, end_time, status, visibility, participation_mode, created_by)
		VALUES ($1::uuid, $2::uuid, $3, 'Audio Test Event', CURRENT_TIMESTAMP + INTERVAL '1 day', CURRENT_TIMESTAMP + INTERVAL '2 days', 'published', 'public', 'solo', $4::uuid)
	`, linkedEventID, fest.ID, "audio-test-"+linkedEventID[:8], ownerID); err != nil {
		t.Fatalf("seed linked event: %v", err)
	}

	t.Run("task CRUD, polymorphic links, organiser/volunteer assignee validation, independent subtask/task toggles, and comments", func(t *testing.T) {
		// Assigning a participant (non-organiser) must fail with 400.
		badAssign, _ := json.Marshal(map[string]any{
			"title":               "Invalid Assignee Task",
			"assignee_member_ids": []string{partMember.ID},
		})
		baReq := httptest.NewRequest(http.MethodPost, baseURL, bytes.NewReader(badAssign))
		authOrg(baReq)
		baRec := httptest.NewRecorder()
		r.ServeHTTP(baRec, baReq)
		if baRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 assigning non-organiser participant, got %d body=%s", baRec.Code, baRec.Body.String())
		}

		// Organiser creates a task linked to an event with 2 subtasks, priority=high, deadline, and volunteer assignee.
		deadline := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
		createBody, _ := json.Marshal(map[string]any{
			"title":               "Setup Stage Audio",
			"description":         "Coordinate mics and speakers with vendor",
			"priority":            "high",
			"deadline":            deadline,
			"linked_type":         "event",
			"linked_id":           linkedEventID,
			"assignee_member_ids": []string{volMember.ID},
			"subtasks": []map[string]any{
				{"title": "Test wireless mics"},
				{"title": "Check backup generator"},
			},
		})
		cReq := httptest.NewRequest(http.MethodPost, baseURL, bytes.NewReader(createBody))
		authOrg(cReq)
		cRec := httptest.NewRecorder()
		r.ServeHTTP(cRec, cReq)
		if cRec.Code != http.StatusCreated {
			t.Fatalf("create task status=%d body=%s", cRec.Code, cRec.Body.String())
		}
		var task TaskResponse
		_ = json.Unmarshal(cRec.Body.Bytes(), &task)
		if task.Status != StatusTodo || task.Priority != PriorityHigh ||
			len(task.Assignees) != 1 || len(task.Subtasks) != 2 ||
			task.LinkedType == nil || *task.LinkedType != "event" {
			t.Fatalf("unexpected created task: %+v", task)
		}

		// Participant has no fest.tasks.read -> 403.
		pList := httptest.NewRequest(http.MethodGet, baseURL, nil)
		authPart(pList)
		pListRec := httptest.NewRecorder()
		r.ServeHTTP(pListRec, pList)
		if pListRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for participant listing tasks, got %d", pListRec.Code)
		}

		// Filter by linked_type=event & linked_id & mine=true for assigned volunteer.
		lReq := httptest.NewRequest(http.MethodGet, baseURL+"?linked_type=event&linked_id="+linkedEventID+"&mine=true", nil)
		authVol(lReq)
		lRec := httptest.NewRecorder()
		r.ServeHTTP(lRec, lReq)
		if lRec.Code != http.StatusOK {
			t.Fatalf("list volunteer tasks status=%d body=%s", lRec.Code, lRec.Body.String())
		}
		var listResp TasksResponse
		_ = json.Unmarshal(lRec.Body.Bytes(), &listResp)
		if len(listResp.Tasks) != 1 || listResp.Tasks[0].ID != task.ID {
			t.Fatalf("expected 1 linked task for volunteer, got %+v", listResp.Tasks)
		}

		// Unassigned volunteer (vol2, no fest.tasks.update) CANNOT toggle subtask (403).
		unassignedToggle := httptest.NewRequest(http.MethodPost, baseURL+"/"+task.ID+"/subtasks/"+task.Subtasks[0].ID+"/toggle", nil)
		authVol2(unassignedToggle)
		unassignedRec := httptest.NewRecorder()
		r.ServeHTTP(unassignedRec, unassignedToggle)
		if unassignedRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for unassigned volunteer toggling subtask, got %d", unassignedRec.Code)
		}

		// Assigned volunteer (vol) CAN toggle subtask -> is_completed=true, parent task stays todo (independent!).
		stToggle := httptest.NewRequest(http.MethodPost, baseURL+"/"+task.ID+"/subtasks/"+task.Subtasks[0].ID+"/toggle", nil)
		authVol(stToggle)
		stRec := httptest.NewRecorder()
		r.ServeHTTP(stRec, stToggle)
		if stRec.Code != http.StatusOK {
			t.Fatalf("assignee toggle subtask status=%d body=%s", stRec.Code, stRec.Body.String())
		}
		var toggledSub SubtaskResponse
		_ = json.Unmarshal(stRec.Body.Bytes(), &toggledSub)
		if !toggledSub.IsCompleted || toggledSub.CompletedBy == nil || *toggledSub.CompletedBy != volID {
			t.Fatalf("expected subtask completed by vol, got %+v", toggledSub)
		}

		// Also toggle subtask 2 -> both subtasks done, parent task MUST still be todo (independent).
		st2Toggle := httptest.NewRequest(http.MethodPost, baseURL+"/"+task.ID+"/subtasks/"+task.Subtasks[1].ID+"/toggle", nil)
		authVol(st2Toggle)
		r.ServeHTTP(httptest.NewRecorder(), st2Toggle)

		getAfterSubs := httptest.NewRequest(http.MethodGet, baseURL+"/"+task.ID, nil)
		authVol(getAfterSubs)
		getAfterSubsRec := httptest.NewRecorder()
		r.ServeHTTP(getAfterSubsRec, getAfterSubs)
		var afterSubs TaskResponse
		_ = json.Unmarshal(getAfterSubsRec.Body.Bytes(), &afterSubs)
		if afterSubs.Status != StatusTodo {
			t.Fatalf("expected parent task status to stay todo after subtasks checked, got %s", afterSubs.Status)
		}

		// Assigned volunteer toggles full task -> status=done, completed_by=volID.
		tToggle := httptest.NewRequest(http.MethodPost, baseURL+"/"+task.ID+"/toggle", nil)
		authVol(tToggle)
		tToggleRec := httptest.NewRecorder()
		r.ServeHTTP(tToggleRec, tToggle)
		if tToggleRec.Code != http.StatusOK {
			t.Fatalf("assignee toggle full task status=%d body=%s", tToggleRec.Code, tToggleRec.Body.String())
		}
		var doneTask TaskResponse
		_ = json.Unmarshal(tToggleRec.Body.Bytes(), &doneTask)
		if doneTask.Status != StatusDone || doneTask.CompletedBy == nil || *doneTask.CompletedBy != volID {
			t.Fatalf("expected task status=done by vol, got %+v", doneTask)
		}

		// Assigned volunteer comments on the task, lists comments, and deletes own comment.
		cAdd := httptest.NewRequest(http.MethodPost, baseURL+"/"+task.ID+"/comments", bytes.NewReader([]byte(`{"body":"Audio check complete!"}`)))
		authVol(cAdd)
		cAddRec := httptest.NewRecorder()
		r.ServeHTTP(cAddRec, cAdd)
		if cAddRec.Code != http.StatusCreated {
			t.Fatalf("add comment status=%d body=%s", cAddRec.Code, cAddRec.Body.String())
		}
		var comment CommentResponse
		_ = json.Unmarshal(cAddRec.Body.Bytes(), &comment)
		if comment.Body != "Audio check complete!" || comment.AuthorID != volID {
			t.Fatalf("unexpected comment: %+v", comment)
		}

		cList := httptest.NewRequest(http.MethodGet, baseURL+"/"+task.ID+"/comments", nil)
		authOrg(cList)
		cListRec := httptest.NewRecorder()
		r.ServeHTTP(cListRec, cList)
		var cListResp CommentsResponse
		_ = json.Unmarshal(cListRec.Body.Bytes(), &cListResp)
		if len(cListResp.Comments) != 1 {
			t.Fatalf("expected 1 comment, got %d", len(cListResp.Comments))
		}

		// Organiser deletes the task -> 200.
		delReq := httptest.NewRequest(http.MethodDelete, baseURL+"/"+task.ID, nil)
		authOrg(delReq)
		delRec := httptest.NewRecorder()
		r.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusOK {
			t.Fatalf("delete task status=%d body=%s", delRec.Code, delRec.Body.String())
		}

		// Verify task audit events landed in outbox_events.
		var auditCnt int
		if err := stack.PGPool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT event_type)
			FROM outbox_events
			WHERE event_type IN (
				'fest.task_created', 'fest.task_subtask_toggled',
				'fest.task_toggled', 'fest.task_comment_added', 'fest.task_deleted'
			)
		`).Scan(&auditCnt); err != nil || auditCnt != 5 {
			t.Fatalf("expected all 5 task audit event types in outbox_events, got %d err=%v", auditCnt, err)
		}
	})
}
