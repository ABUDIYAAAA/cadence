package bootstrap

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/mailer"
	"devclubxnst.com/cadence/pkg/utils"
)

// HealthHandler reports PostgreSQL, Redis, and RabbitMQ connectivity.
func HealthHandler(
	cfg *config.Config,
	dbPool *pgxpool.Pool,
	redisClient *redis.Client,
	mailQueue *mailer.Queue,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pgStatus := "up"
		if dbPool != nil {
			pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := dbPool.Ping(pingCtx); err != nil {
				pgStatus = "down"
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

		rabbitStatus := "disabled"
		if cfg.MailEnabled {
			if mailQueue != nil && mailQueue.IsHealthy() {
				rabbitStatus = "up"
			} else {
				rabbitStatus = "down"
			}
		}

		overallStatus := "ok"
		if pgStatus != "up" || redisStatus != "up" || (cfg.MailEnabled && rabbitStatus != "up") {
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
