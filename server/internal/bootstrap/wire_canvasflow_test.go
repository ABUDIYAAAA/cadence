package bootstrap

import (
	"log/slog"
	"testing"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/modules/events"
	"devclubxnst.com/cadence/internal/modules/fests"
)

func TestNewCanvasFlowService_WorkerCompatibleWithoutRedis(t *testing.T) {
	festsRepo := fests.NewRepository(nil, nil, nil)
	festsSvc := fests.NewService(festsRepo, nil)
	eventsRepo := events.NewRepository(nil, nil, nil)

	t.Run("disabled", func(t *testing.T) {
		cfg := &config.Config{FrontendURL: "http://localhost:3000"}
		repo, svc := NewCanvasFlowService(cfg, nil, nil, nil, festsRepo, festsSvc, eventsRepo, nil, slog.Default())
		if repo == nil || svc == nil {
			t.Fatal("expected non-nil repository and service")
		}
		if svc.IsConfigured() {
			t.Fatal("expected service to be unconfigured when CanvasFlow env is unset")
		}
	})

	t.Run("configured with valid key", func(t *testing.T) {
		cfg := &config.Config{
			FrontendURL:            "http://localhost:3000",
			CanvasFlowClientID:     "cid",
			CanvasFlowClientSecret: "csec",
			CanvasFlowRedirectURI:  "http://localhost:8080/api/v3/canvasflow/callback",
			CookieSecret:           "test-cookie-secret-that-is-long-enough",
		}
		repo, svc := NewCanvasFlowService(cfg, nil, nil, nil, festsRepo, festsSvc, eventsRepo, nil, slog.Default())
		if repo == nil || svc == nil {
			t.Fatal("expected non-nil repository and service")
		}
		if !svc.IsConfigured() {
			t.Fatal("expected service to be configured when client ID, secret, and key are valid")
		}
	})
}
