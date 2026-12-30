package bootstrap

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/mailer"
	"devclubxnst.com/cadence/pkg/utils"
)

// DBState tracks whether PostgreSQL has become reachable so the API can start in
// degraded mode and return HTTP 500 until the database comes up.
type DBState struct {
	ready atomic.Bool
}

// NewDBState constructs a DBState with the given initial readiness.
func NewDBState(initialReady bool) *DBState {
	s := &DBState{}
	s.ready.Store(initialReady)
	return s
}

// IsReady reports whether PostgreSQL is ready to serve requests.
func (s *DBState) IsReady() bool {
	if s == nil {
		return true
	}
	return s.ready.Load()
}

// MarkReady transitions the database state to ready and logs recovery once.
func (s *DBState) MarkReady(logger *slog.Logger) {
	if s == nil {
		return
	}
	if !s.ready.Swap(true) && logger != nil {
		logger.Info("PostgreSQL connection established; leaving degraded mode")
	}
}

// StartRecoveryMonitor polls PostgreSQL until it responds to Ping, then marks the DB ready and stops.
func (s *DBState) StartRecoveryMonitor(ctx context.Context, dbPool *pgxpool.Pool, logger *slog.Logger, interval time.Duration) {
	if s == nil || dbPool == nil || s.IsReady() {
		return
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.IsReady() {
					return
				}
				pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
				err := dbPool.Ping(pingCtx)
				cancel()
				if err == nil {
					s.MarkReady(logger)
					return
				}
			}
		}
	}()
}

// RequireDBMiddleware rejects non-health API requests with HTTP 500 while the database is unavailable.
func RequireDBMiddleware(dbState *DBState) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			if dbState != nil && !dbState.IsReady() {
				utils.ErrorJSON(w, http.StatusInternalServerError, "service degraded: database unavailable")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// HealthHandler reports PostgreSQL, Redis, and RabbitMQ connectivity.
func HealthHandler(
	cfg *config.Config,
	dbPool *pgxpool.Pool,
	redisClient *redis.Client,
	mailQueue *mailer.Queue,
) http.HandlerFunc {
	return healthHandlerWithState(cfg, dbPool, redisClient, mailQueue, nil, nil)
}

func healthHandlerWithState(
	cfg *config.Config,
	dbPool *pgxpool.Pool,
	redisClient *redis.Client,
	mailQueue *mailer.Queue,
	dbState *DBState,
	logger *slog.Logger,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pgStatus := "up"
		if dbPool != nil {
			pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := dbPool.Ping(pingCtx); err != nil {
				pgStatus = "down"
			} else if dbState != nil {
				dbState.MarkReady(logger)
			}
		} else {
			pgStatus = "down"
		}

		redisStatus := "up"
		if redisClient != nil {
			pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := redisClient.Ping(pingCtx).Err(); err != nil {
				redisStatus = "down"
			}
		} else {
			redisStatus = "down"
		}

		rabbitStatus := "down"
		if mailQueue != nil {
			if mailQueue.IsHealthy() {
				rabbitStatus = "up"
			}
		} else if cfg != nil && strings.TrimSpace(cfg.RabbitMQURL) != "" {
			pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			if err := pingRabbitMQ(pingCtx, cfg.RabbitMQURL); err == nil {
				rabbitStatus = "up"
			}
			cancel()
		} else if cfg == nil || !cfg.MailEnabled {
			rabbitStatus = "disabled"
		}

		overallStatus := "ok"
		if pgStatus != "up" || redisStatus != "up" || (rabbitStatus != "up" && rabbitStatus != "disabled") {
			overallStatus = "degraded"
		}

		utils.JSON(w, http.StatusOK, map[string]string{
			"status":   overallStatus,
			"env":      cfg.Env,
			"postgres": pgStatus,
			"redis":    redisStatus,
			"rabbitmq": rabbitStatus,
		})
	}
}

func pingRabbitMQ(ctx context.Context, rabbitURL string) error {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	conn, err := amqp.DialConfig(rabbitURL, amqp.Config{
		Dial: func(network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	})
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}
