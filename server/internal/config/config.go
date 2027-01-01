package config

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

type Config struct {
	// Server
	Port        string `env:"PORT,required"`
	Env         string `env:"APP_ENV,required"`
	FrontendURL string `env:"FRONTEND_URL,required"`

	// Database, Redis & RabbitMQ
	DatabaseURL       string `env:"DATABASE_URL,required"`
	RedisURL          string `env:"REDIS_URL,required"`
	RabbitMQURL       string `env:"RABBITMQ_URL,required"`
	// Optional Connection Pool Tuning
	PGMaxConns        int32         `env:"PG_MAX_CONNS" envDefault:"25"`
	PGMinConns        int32         `env:"PG_MIN_CONNS" envDefault:"5"`
	RedisPoolSize     int           `env:"REDIS_POOL_SIZE" envDefault:"25"`
	RedisMinIdleConns int           `env:"REDIS_MIN_IDLE_CONNS" envDefault:"5"`

	// Realtime WebSocket Tuning
	WSMaxConns        int           `env:"WS_MAX_CONNS" envDefault:"2000"`
	WSMaxConnsPerUser int           `env:"WS_MAX_CONNS_PER_USER" envDefault:"3"`
	WSTicketTTL       time.Duration `env:"WS_TICKET_TTL" envDefault:"30s"`

	// SMTP Settings (only initialized when MAIL_ENABLED=true)
	MailEnabled   bool   `env:"MAIL_ENABLED" envDefault:"false"`
	SMTPHost      string `env:"SMTP_HOST"`
	SMTPPort      int    `env:"SMTP_PORT" envDefault:"1025"`
	SMTPUsername  string `env:"SMTP_USERNAME"`
	SMTPPassword  string `env:"SMTP_PASSWORD"`
	SMTPFromEmail string `env:"SMTP_FROM_EMAIL"`
	SMTPFromName  string `env:"SMTP_FROM_NAME"`
	SMTPSSL       bool   `env:"SMTP_SSL"`

	// JWT Settings (Cadence-owned access tokens; refresh tokens are opaque random strings hashed with SHA-256)
	JWTAccessSecret     string        `env:"JWT_ACCESS_SECRET,required"`
	JWTAccessExpiry     time.Duration `env:"JWT_ACCESS_EXPIRY,required"`
	JWTRefreshExpiry    time.Duration `env:"JWT_REFRESH_EXPIRY,required"`
	CheckinTicketSecret string        `env:"CHECKIN_TICKET_SECRET"`

	// Cookie Settings (cookie TTLs derive from JWTAccessExpiry / JWTRefreshExpiry)
	CookieSecret   string `env:"COOKIE_SECRET,required"`
	CookieDomain   string `env:"COOKIE_DOMAIN"`
	CookieSecure   bool   `env:"COOKIE_SECURE"`
	CookieSameSite string `env:"COOKIE_SAMESITE,required"`

	// Kael OIDC Settings
	KaelIssuer               string `env:"KAEL_ISSUER" envDefault:"https://api.kael.devclubxnst.com"`
	KaelClientID             string `env:"KAEL_CLIENT_ID,required"`
	KaelClientSecret         string `env:"KAEL_CLIENT_SECRET,required"`
	KaelRedirectURI          string `env:"KAEL_REDIRECT_URI"`
	FrontendOAuthRedirectURL string `env:"FRONTEND_OAUTH_REDIRECT_URL"`

	// Telemetry & Metrics Scrape Authentication
	MetricsScrapeToken string `env:"METRICS_SCRAPE_TOKEN"`

	// Global Rate Limiting (sliding window per-minute request quota)
	GlobalRateLimit int64 `env:"GLOBAL_RATE_LIMIT" envDefault:"500"`
	UnauthRateLimit int64 `env:"UNAUTH_RATE_LIMIT" envDefault:"1000"`

	// Event-day shared per-IP ceiling for unauthenticated traffic behind campus NAT.
	CampusIPRateLimit int64 `env:"CAMPUS_IP_RATE_LIMIT" envDefault:"30000"`

	// Background workers that send queued emails. Raise if SMTP allows.
	MailWorkers int `env:"MAIL_WORKERS" envDefault:"8"`

	// Transactional Outbox & Standalone Worker Process
	OutboxPollInterval time.Duration `env:"OUTBOX_POLL_INTERVAL" envDefault:"500ms"`
	OutboxBatchSize    int           `env:"OUTBOX_BATCH_SIZE" envDefault:"100"`
	OutboxRetention    time.Duration `env:"OUTBOX_RETENTION" envDefault:"168h"`
	WorkerTypes        string        `env:"WORKER_TYPES" envDefault:"all"`
	WorkerConcurrency  int           `env:"WORKER_CONCURRENCY" envDefault:"4"`

	// Dedicated Cloudflare R2 Media Bucket (public fest logos, isolated from DB backups)
	R2MediaBucket          string `env:"R2_MEDIA_BUCKET"`
	R2MediaPublicURL       string `env:"R2_MEDIA_PUBLIC_URL"`
	R2MediaEndpoint        string `env:"R2_MEDIA_ENDPOINT"`
	R2MediaAccessKeyID     string `env:"R2_MEDIA_ACCESS_KEY_ID"`
	R2MediaSecretAccessKey string `env:"R2_MEDIA_SECRET_ACCESS_KEY"`
	R2MediaUseSSL          bool   `env:"R2_MEDIA_USE_SSL" envDefault:"true"`

	// Scheduled Database Backups to Cloudflare R2 (disabled unless R2_BUCKET is set and BACKUP_DISABLED is false)
	BackupDisabled    bool          `env:"BACKUP_DISABLED" envDefault:"false"`
	R2AccountID       string        `env:"R2_ACCOUNT_ID"`
	R2AccessKeyID     string        `env:"R2_ACCESS_KEY_ID"`
	R2SecretAccessKey string        `env:"R2_SECRET_ACCESS_KEY"`
	R2Bucket          string        `env:"R2_BUCKET"`
	R2Endpoint        string        `env:"R2_ENDPOINT"`
	BackupInterval    time.Duration `env:"BACKUP_INTERVAL" envDefault:"30m"`
	BackupPrefix      string        `env:"BACKUP_PREFIX" envDefault:"db-backups"`
	BackupRetention   time.Duration `env:"BACKUP_RETENTION"`

	// CanvasFlow OAuth App & Forms Integration (optional; disabled if CLIENT_ID/SECRET unset)
	CanvasFlowAPIOrigin      string `env:"CANVASFLOW_API_ORIGIN" envDefault:"https://api.canvasflow.devclubxnst.com"`
	CanvasFlowClientID       string `env:"CANVASFLOW_CLIENT_ID"`
	CanvasFlowClientSecret   string `env:"CANVASFLOW_CLIENT_SECRET"`
	CanvasFlowRedirectURI    string `env:"CANVASFLOW_REDIRECT_URI"`
	CanvasFlowWebhookSecrets string `env:"CANVASFLOW_WEBHOOK_SECRETS"`
	CanvasFlowTokenEncKey    string `env:"CANVASFLOW_TOKEN_ENC_KEY"`
}

func (c *Config) IsProduction() bool {
	return c.Env == "production"
}

// BackupEnabled reports whether R2 backups are enabled and credentials are present.
func (c *Config) BackupEnabled() bool {
	if c.BackupDisabled {
		return false
	}
	return c.R2Bucket != "" && c.R2AccessKeyID != "" && c.R2SecretAccessKey != "" &&
		(c.R2Endpoint != "" || c.R2AccountID != "")
}

// BackupEndpoint returns the R2 S3 endpoint host, derived from the account ID unless overridden.
func (c *Config) BackupEndpoint() string {
	if c.R2Endpoint != "" {
		return c.R2Endpoint
	}
	return c.R2AccountID + ".r2.cloudflarestorage.com"
}

// MediaStorageEnabled reports whether the dedicated R2 media bucket is configured.
func (c *Config) MediaStorageEnabled() bool {
	return c.R2MediaBucket != "" && c.MediaAccessKeyID() != "" && c.MediaSecretAccessKey() != "" && c.MediaEndpoint() != ""
}

// MediaEndpoint returns the R2 media S3 endpoint host, falling back to the shared R2 endpoint/account.
func (c *Config) MediaEndpoint() string {
	if c.R2MediaEndpoint != "" {
		return c.R2MediaEndpoint
	}
	if c.R2Endpoint != "" {
		return c.R2Endpoint
	}
	if c.R2AccountID != "" {
		return c.R2AccountID + ".r2.cloudflarestorage.com"
	}
	return ""
}

func (c *Config) MediaAccessKeyID() string {
	if c.R2MediaAccessKeyID != "" {
		return c.R2MediaAccessKeyID
	}
	return c.R2AccessKeyID
}

func (c *Config) MediaSecretAccessKey() string {
	if c.R2MediaSecretAccessKey != "" {
		return c.R2MediaSecretAccessKey
	}
	return c.R2SecretAccessKey
}

// GetR2MediaPublicURL returns the public base URL for served media, defaulting to the API proxy /api/v3/media.
func (c *Config) GetR2MediaPublicURL() string {
	if trimmed := strings.TrimRight(strings.TrimSpace(c.R2MediaPublicURL), "/"); trimmed != "" {
		return trimmed
	}
	return "/api/v3/media"
}

// GetKaelIssuer returns the configured Kael OIDC issuer URL without trailing slash.
func (c *Config) GetKaelIssuer() string {
	issuer := strings.TrimRight(strings.TrimSpace(c.KaelIssuer), "/")
	if issuer != "" {
		return issuer
	}
	return "https://api.kael.devclubxnst.com"
}

// GetKaelRedirectURI returns the registered Kael OIDC redirect callback URL.
func (c *Config) GetKaelRedirectURI() string {
	if c.KaelRedirectURI != "" {
		return c.KaelRedirectURI
	}
	return fmt.Sprintf("http://localhost:%s/api/v3/auth/callback", c.Port)
}

// GetFrontendOAuthRedirectURL returns the frontend URL where the user is sent after OAuth completes.
func (c *Config) GetFrontendOAuthRedirectURL() string {
	if c.FrontendOAuthRedirectURL != "" {
		return c.FrontendOAuthRedirectURL
	}
	return c.FrontendURL
}

// CanvasFlowEnabled reports whether CanvasFlow OAuth credentials and redirect URI are configured.
func (c *Config) CanvasFlowEnabled() bool {
	return strings.TrimSpace(c.CanvasFlowClientID) != "" &&
		strings.TrimSpace(c.CanvasFlowClientSecret) != "" &&
		strings.TrimSpace(c.CanvasFlowRedirectURI) != ""
}

// GetCanvasFlowAPIOrigin returns the CanvasFlow API origin without a trailing slash.
func (c *Config) GetCanvasFlowAPIOrigin() string {
	origin := strings.TrimRight(strings.TrimSpace(c.CanvasFlowAPIOrigin), "/")
	if origin != "" {
		return origin
	}
	return "https://api.canvasflow.devclubxnst.com"
}

// GetCanvasFlowRedirectURI returns the exact OAuth callback URL registered with CanvasFlow.
func (c *Config) GetCanvasFlowRedirectURI() string {
	return strings.TrimSpace(c.CanvasFlowRedirectURI)
}

// CanvasFlowWebhookSecretList parses comma-separated webhook signing secrets for rotation support.
func (c *Config) CanvasFlowWebhookSecretList() []string {
	var out []string
	for _, part := range strings.Split(c.CanvasFlowWebhookSecrets, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// CanvasFlowTokenEncryptionKey returns a 32-byte AES-256 key derived from CANVASFLOW_TOKEN_ENC_KEY
// (raw 32-byte hex/base64 or hashed passphrase), falling back to SHA-256(COOKIE_SECRET) in dev.
func (c *Config) CanvasFlowTokenEncryptionKey() []byte {
	raw := strings.TrimSpace(c.CanvasFlowTokenEncKey)
	if raw != "" {
		if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
			return b
		}
		if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
			return b
		}
		sum := sha256.Sum256([]byte(raw))
		return sum[:]
	}
	sum := sha256.Sum256([]byte("canvasflow:" + c.CookieSecret))
	return sum[:]
}

// GetCheckinTicketSecret returns the dedicated CHECKIN_TICKET_SECRET when configured,
// falling back to a domain-separated derivation of JWTAccessSecret for local/upgrade compatibility.
func (c *Config) GetCheckinTicketSecret() string {
	if s := strings.TrimSpace(c.CheckinTicketSecret); s != "" {
		return s
	}
	return "checkin-ticket-fallback:" + c.JWTAccessSecret
}

func NewConfig() (*Config, error) {
	_ = godotenv.Load()

	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		return nil, fmt.Errorf("parse config environment variables: %w", err)
	}

	return &cfg, nil
}
