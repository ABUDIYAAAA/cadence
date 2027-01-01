package checkins

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTicketSignerRoundTripAndTamper(t *testing.T) {
	signer := NewTicketSigner("test-secret-key")
	now := time.Now().UTC().Truncate(time.Second)
	tok, err := signer.IssueWithTTL("fest-1", "user-1", "member-1", 2*time.Hour, now)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if !strings.HasPrefix(tok, "ct2.") {
		t.Fatalf("expected ct2. prefix, got %q", tok)
	}

	payload, err := signer.VerifyAt(tok, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("VerifyAt failed: %v", err)
	}
	if payload.FestID != "fest-1" || payload.UserID != "user-1" || payload.MemberID != "member-1" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if payload.IssuedAt != now.Unix() || payload.ExpiresAt != now.Add(2*time.Hour).Unix() {
		t.Fatalf("unexpected iat/exp: %+v", payload)
	}

	// Expired ticket must reject.
	if _, err := signer.VerifyAt(tok, now.Add(2*time.Hour+time.Second)); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for expired ticket, got %v", err)
	}

	// Wrong secret must reject.
	other := NewTicketSigner("different-secret")
	if _, err := other.VerifyAt(tok, now); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for wrong secret, got %v", err)
	}

	// Legacy ct1 prefix must reject.
	badPrefix := "ct1." + strings.TrimPrefix(tok, "ct2.")
	if _, err := signer.VerifyAt(badPrefix, now); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for legacy ct1 prefix, got %v", err)
	}

	// Tampered signature must reject.
	parts := strings.Split(tok, ".")
	parts[2] = parts[2] + "x"
	if _, err := signer.Verify(strings.Join(parts, ".")); !errors.Is(err, ErrInvalidTicket) {
		t.Fatalf("expected ErrInvalidTicket for tampered signature, got %v", err)
	}
}

func TestRotatingCodeAndGraceWindow(t *testing.T) {
	secret, err := GenerateRotatingSecret()
	if err != nil {
		t.Fatalf("GenerateRotatingSecret failed: %v", err)
	}
	rot := 120
	now := time.Unix(1_700_000_040, 0).UTC()

	code, exp := CurrentRotatingCode(secret, rot, now)
	if len(code) != 6 {
		t.Fatalf("expected 6-char code, got %q", code)
	}
	if !exp.After(now) {
		t.Fatalf("expected expiry after now, got exp=%v now=%v", exp, now)
	}

	// Current bucket succeeds (case-insensitive).
	if !VerifyRotatingCode(secret, rot, strings.ToLower(code), now) {
		t.Fatalf("expected current rotating code to verify")
	}

	// Previous bucket succeeds (grace window).
	nextBucket := now.Add(time.Duration(rot) * time.Second)
	if !VerifyRotatingCode(secret, rot, code, nextBucket) {
		t.Fatalf("expected previous bucket code to verify within grace window")
	}

	// Two buckets later fails.
	expired := now.Add(2 * time.Duration(rot) * time.Second)
	if VerifyRotatingCode(secret, rot, code, expired) {
		t.Fatalf("expected code from 2 buckets ago to fail")
	}
}

func TestCheckGateOpen(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	past := now.Add(-1 * time.Hour)
	future := now.Add(1 * time.Hour)

	if err := checkGateOpen(&Gate{IsActive: false}, now); !errors.Is(err, ErrGateInactive) {
		t.Fatalf("expected ErrGateInactive, got %v", err)
	}
	if err := checkGateOpen(&Gate{IsActive: true, OpensAt: &future}, now); !errors.Is(err, ErrGateClosed) {
		t.Fatalf("expected ErrGateClosed before OpensAt, got %v", err)
	}
	if err := checkGateOpen(&Gate{IsActive: true, ClosesAt: &past}, now); !errors.Is(err, ErrGateClosed) {
		t.Fatalf("expected ErrGateClosed after ClosesAt, got %v", err)
	}
	if err := checkGateOpen(&Gate{IsActive: true, OpensAt: &past, ClosesAt: &future}, now); err != nil {
		t.Fatalf("expected open gate, got %v", err)
	}
}

func TestHandlersRequireAuth(t *testing.T) {
	h := NewHandler(nil)
	checks := []struct {
		name string
		fn   http.HandlerFunc
	}{
		{"GetMyTicket", h.HandleGetMyTicket},
		{"ListAvailableGates", h.HandleListAvailableGates},
		{"SelfCheckin", h.HandleSelfCheckin},
		{"ListGates", h.HandleListGates},
		{"CreateGate", h.HandleCreateGate},
		{"UpdateGate", h.HandleUpdateGate},
		{"DeleteGate", h.HandleDeleteGate},
		{"GetGateCode", h.HandleGetGateCode},
		{"RegenerateGateCode", h.HandleRegenerateGateCode},
		{"ScanTicket", h.HandleScanTicket},
		{"FestAnalytics", h.HandleFestAnalytics},
		{"GateAnalytics", h.HandleGateAnalytics},
		{"ListRecords", h.HandleListRecords},
		{"ExportGateCSV", h.HandleExportGateCSV},
	}

	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", rec.Code)
			}
		})
	}
}

func TestValidateGateEventInFest_RejectsCrossTenant(t *testing.T) {
	evB := "event-in-fest-b"
	svc := (&Service{}).WithEventOwnershipChecker(func(_ context.Context, festID, eventID string) (bool, error) {
		return festID == "fest-b" && eventID == evB, nil
	})
	if err := svc.validateGateEventInFest(context.Background(), "fest-a", &evB); err != ErrForbidden {
		t.Fatalf("AUD-008: expected ErrForbidden for cross-tenant gate event_id, got %v", err)
	}
	if err := svc.validateGateEventInFest(context.Background(), "fest-b", &evB); err != nil {
		t.Fatalf("expected valid same-fest event_id to pass, got %v", err)
	}
	if err := svc.validateGateEventInFest(context.Background(), "fest-a", nil); err != nil {
		t.Fatalf("expected nil event_id to pass, got %v", err)
	}
}
