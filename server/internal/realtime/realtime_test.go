package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"devclubxnst.com/cadence/internal/modules/auth"
	"devclubxnst.com/cadence/internal/ratelimit"
	"devclubxnst.com/cadence/internal/realtime"
	"devclubxnst.com/cadence/pkg/utils"
	"github.com/gorilla/websocket"
)

func withDeviceContext(next http.Handler, deviceID string, verified bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), ratelimit.DeviceIDContextKey, deviceID)
		ctx = context.WithValue(ctx, ratelimit.DeviceIDVerifiedContextKey, verified)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func TestTicketStore_SingleUseAndExpiry(t *testing.T) {
	store := realtime.NewMemoryTicketStore()
	ctx := context.Background()

	tok, err := store.Issue(ctx, "user-1", "dev-1", 2*time.Second)
	if err != nil || tok == "" {
		t.Fatalf("Issue failed: err=%v tok=%q", err, tok)
	}

	claims, err := store.Consume(ctx, tok)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if claims.UserID != "user-1" || claims.DeviceID != "dev-1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Replay must fail.
	if _, err := store.Consume(ctx, tok); !errors.Is(err, realtime.ErrTicketInvalid) {
		t.Fatalf("expected ErrTicketInvalid on replay, got %v", err)
	}

	// Expired ticket must fail.
	shortTok, _ := store.Issue(ctx, "user-1", "dev-1", 10*time.Millisecond)
	time.Sleep(25 * time.Millisecond)
	if _, err := store.Consume(ctx, shortTok); !errors.Is(err, realtime.ErrTicketInvalid) {
		t.Fatalf("expected ErrTicketInvalid after expiry, got %v", err)
	}
}

func TestHandler_OriginAndDeviceEnforcementAndPresence(t *testing.T) {
	hub := realtime.NewHub(realtime.HubConfig{
		MaxConns:         50,
		MaxConnsPerUser:  2,
		PresenceDebounce: 25 * time.Millisecond,
		SendBufferSize:   16,
	}, realtime.NewMemoryBroker())
	defer hub.Shutdown(context.Background())

	tickets := realtime.NewMemoryTicketStore()
	authorizer := func(_ context.Context, userID, topic string) (string, error) {
		if topic == "fest:allowed" && (userID == "user-1" || userID == "user-2") {
			return "allowed", nil
		}
		return "", errors.New("forbidden")
	}

	h := realtime.NewHandler(hub, tickets, 30*time.Second, "http://localhost:3000", authorizer, nil)

	mux := http.NewServeMux()
	mux.Handle("/ws/ticket", withDeviceContext(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid := r.Header.Get("X-Test-User")
		ctx := auth.WithUserClaims(r.Context(), &utils.AccessTokenClaims{UserID: uid, DeviceID: "dev-A"})
		h.HandleIssueTicket(w, r.WithContext(ctx))
	}), "dev-A", true))
	mux.Handle("/ws", withDeviceContext(http.HandlerFunc(h.HandleConnect), "dev-A", true))

	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"

	issueTicket := func(userID string) string {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/ws/ticket", nil)
		req.Header.Set("X-Test-User", userID)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("issue ticket request failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 issuing ticket, got %d", resp.StatusCode)
		}
		var body struct {
			Ticket string `json:"ticket"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body.Ticket
	}

	// 1. Wrong Origin must be rejected with 403.
	badTok := issueTicket("user-1")
	badHeader := http.Header{"Origin": {"https://evil.example.com"}}
	if _, resp, err := websocket.DefaultDialer.Dial(wsURL+"?ticket="+badTok, badHeader); err == nil {
		t.Fatal("expected dial with wrong origin to fail")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong origin, got %v", resp)
	}

	// 2. Valid connection for user-1 and user-2.
	goodHeader := http.Header{"Origin": {"http://localhost:3000"}}
	tok1 := issueTicket("user-1")
	c1, _, err := websocket.DefaultDialer.Dial(wsURL+"?ticket="+tok1, goodHeader)
	if err != nil {
		t.Fatalf("dial user-1 failed: %v", err)
	}
	defer c1.Close()

	// Unauthorized topic should return an error envelope.
	_ = c1.WriteJSON(realtime.Envelope{Type: realtime.MsgSubscribe, Topic: "fest:secret", ID: "sub-bad"})
	var errEnv realtime.Envelope
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := c1.ReadJSON(&errEnv); err != nil {
		t.Fatalf("read error envelope failed: %v", err)
	}
	if errEnv.Type != realtime.MsgError || errEnv.ID != "sub-bad" {
		t.Fatalf("expected error envelope for unauthorized topic, got %+v", errEnv)
	}

	// Authorized fest topic subscribes and reports online_count=1.
	_ = c1.WriteJSON(realtime.Envelope{Type: realtime.MsgSubscribe, Topic: "fest:allowed", ID: "sub-1"})
	var subAck realtime.Envelope
	if err := c1.ReadJSON(&subAck); err != nil {
		t.Fatalf("read subscribed ack failed: %v", err)
	}
	if subAck.Type != realtime.MsgSubscribed || subAck.Topic != "fest:allowed" {
		t.Fatalf("unexpected sub ack: %+v", subAck)
	}
	var p1 realtime.PresencePayload
	_ = json.Unmarshal(subAck.Payload, &p1)
	if p1.OnlineCount != 1 {
		t.Fatalf("expected online_count=1, got %d", p1.OnlineCount)
	}

	// Second user joins -> c1 receives presence.update with online_count=2.
	tok2 := issueTicket("user-2")
	c2, _, err := websocket.DefaultDialer.Dial(wsURL+"?ticket="+tok2, goodHeader)
	if err != nil {
		t.Fatalf("dial user-2 failed: %v", err)
	}
	defer c2.Close()

	_ = c2.WriteJSON(realtime.Envelope{Type: realtime.MsgSubscribe, Topic: "fest:allowed", ID: "sub-2"})

	foundCount2 := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = c1.SetReadDeadline(deadline)
		var env realtime.Envelope
		if err := c1.ReadJSON(&env); err != nil {
			break
		}
		if env.Type == realtime.MsgPresenceUpdate && env.Topic == "fest:allowed" {
			var p realtime.PresencePayload
			_ = json.Unmarshal(env.Payload, &p)
			if p.OnlineCount == 2 {
				foundCount2 = true
				break
			}
		}
	}
	if !foundCount2 {
		t.Fatal("expected user-1 to receive presence.update with online_count=2")
	}

	// 3. Per-user cap (MaxConnsPerUser=2): 3rd connection for user-1 evicts 1st.
	tok1b := issueTicket("user-1")
	c1b, _, err := websocket.DefaultDialer.Dial(wsURL+"?ticket="+tok1b, goodHeader)
	if err != nil {
		t.Fatalf("dial user-1 second conn failed: %v", err)
	}
	defer c1b.Close()

	tok1c := issueTicket("user-1")
	c1c, _, err := websocket.DefaultDialer.Dial(wsURL+"?ticket="+tok1c, goodHeader)
	if err != nil {
		t.Fatalf("dial user-1 third conn failed: %v", err)
	}
	defer c1c.Close()

	// Wait briefly for eviction to settle; total active conns should be 3 (2 for user-1 + 1 for user-2).
	time.Sleep(50 * time.Millisecond)
	if got := hub.ActiveConnections(); got != 3 {
		t.Fatalf("expected 3 active connections after per-user cap eviction, got %d", got)
	}
}

func TestHandler_TicketReturns503WhenStoreUnavailable(t *testing.T) {
	hub := realtime.NewHub(realtime.HubConfig{}, realtime.NewMemoryBroker())
	defer hub.Shutdown(context.Background())

	// Nil Redis client simulates unavailable store.
	h := realtime.NewHandler(hub, realtime.NewRedisTicketStore(nil), 30*time.Second, "http://localhost:3000", nil, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v3/ws/ticket", nil)
	ctx := auth.WithUserClaims(req.Context(), &utils.AccessTokenClaims{UserID: "user-1", DeviceID: "dev-1"})
	ctx = context.WithValue(ctx, ratelimit.DeviceIDContextKey, "dev-1")
	ctx = context.WithValue(ctx, ratelimit.DeviceIDVerifiedContextKey, true)
	rec := httptest.NewRecorder()

	h.HandleIssueTicket(rec, req.WithContext(ctx))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when Redis ticket store is unavailable, got %d", rec.Code)
	}
}
