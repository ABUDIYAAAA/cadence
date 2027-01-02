package backup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"

	"devclubxnst.com/cadence/internal/config"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/audit"
	"devclubxnst.com/cadence/pkg/metrics"
)

const (
	dumpTimeout   = 10 * time.Minute
	uploadTimeout = 10 * time.Minute
)

// Service periodically dumps PostgreSQL with pg_dump and uploads the archive to Cloudflare R2.
type Service struct {
	dbURL     string
	bucket    string
	prefix    string
	interval  time.Duration
	retention time.Duration
	client    *minio.Client
	logger    *slog.Logger
	auditor   audit.Recorder

	mu         sync.Mutex    // serialises runs so a slow backup never overlaps the next tick
	lastFailed   bool          // audit only transitions, so a healthy schedule adds no noise
	isProduction bool          // fail closed when redis distributed lock is unavailable in production
	redis        *redis.Client // optional distributed lock across multiple worker replicas
}

// WithRedisLock attaches an optional Redis client so multi-replica deployments
// never execute overlapping pg_dump uploads simultaneously (SYS-MED-02).
func (s *Service) WithRedisLock(client *redis.Client) *Service {
	s.redis = client
	return s
}

var releaseLockScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
end
return 0
`)

func (s *Service) acquireDistributedLock(ctx context.Context) (func(), bool) {
	if s.redis == nil {
		if s.isProduction {
			s.logger.Warn("backup skipped; Redis distributed lock is required in production")
			return nil, false
		}
		return func() {}, true
	}
	const lockKey = "cadence:backup:pg_dump:lock"
	token := uuid.NewString()
	ok, err := s.redis.SetNX(ctx, lockKey, token, dumpTimeout+uploadTimeout).Result()
	if err != nil {
		s.logger.Warn("backup lock unavailable; skipping tick to avoid overlapping pg_dump", slog.Any("error", err))
		return nil, false
	}
	if !ok {
		s.logger.Info("backup skipped; another replica holds the distributed lock")
		return nil, false
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = releaseLockScript.Run(releaseCtx, s.redis, []string{lockKey}, token).Err()
	}, true
}

// New builds a backup service from config. It returns nil, nil when R2 is not configured.
func New(cfg *config.Config, logger *slog.Logger, auditor audit.Recorder) (*Service, error) {
	if !cfg.BackupEnabled() {
		return nil, nil
	}
	if cfg.BackupInterval <= 0 {
		return nil, errors.New("BACKUP_INTERVAL must be positive")
	}

	client, err := minio.New(cfg.BackupEndpoint(), &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.R2AccessKeyID, cfg.R2SecretAccessKey, ""),
		Secure: true,
		Region: "auto",
	})
	if err != nil {
		return nil, fmt.Errorf("init r2 client: %w", err)
	}

	return &Service{
		dbURL:     cfg.DatabaseURL,
		bucket:    cfg.R2Bucket,
		prefix:    strings.Trim(cfg.BackupPrefix, "/"),
		interval:  cfg.BackupInterval,
		retention: cfg.BackupRetention,
		client:    client,
		logger:       logger,
		auditor:      auditor,
		isProduction: cfg.IsProduction(),
	}, nil
}

// Start runs a backup immediately, then on every interval until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	w := s.AsWorker()
	go func() {
		_ = w.Run(ctx)
	}()
}

// AsWorker adapts the backup scheduler into a first-class worker.Worker so cmd/worker
// can manage its selection (--worker=backup) and graceful shutdown via WaitGroup (V2-HIGH-15).
func (s *Service) AsWorker() worker.Worker {
	return &backupWorker{svc: s}
}

type backupWorker struct {
	svc *Service
}

func (w *backupWorker) Name() string {
	return "backup"
}

func (w *backupWorker) Run(ctx context.Context) error {
	s := w.svc
	metrics.BackupEnabled.Set(1)
	defer metrics.BackupEnabled.Set(0)

	s.logger.Info("database backups enabled",
		slog.String("bucket", s.bucket), slog.Duration("interval", s.interval))

	s.runLogged(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.runLogged(ctx)
		}
	}
}

func (s *Service) runLogged(ctx context.Context) {
	err := s.Run(ctx)
	if ctx.Err() != nil {
		return // shutting down: not a backup failure
	}
	if err != nil {
		s.logger.Error("database backup failed", slog.Any("error", err))
		s.audit(ctx, audit.ActionSystemBackupFailed, "Scheduled database backup failed", audit.SystemBackupMetadata{Bucket: s.bucket, Error: err.Error()})
		s.lastFailed = true
		return
	}
	if s.lastFailed {
		s.audit(ctx, audit.ActionSystemBackupRecovered, "Scheduled database backup succeeded again after a failure", audit.SystemBackupMetadata{Bucket: s.bucket})
		s.lastFailed = false
	}
}

// audit records a system event; there is no human actor.
func (s *Service) audit(ctx context.Context, action audit.Action, desc string, meta audit.SystemBackupMetadata) {
	if s.auditor == nil {
		return
	}
	ev, err := audit.NewEvent(action, audit.TargetSystem, "", desc, meta)
	if err != nil {
		s.logger.Warn("failed to build backup audit event", slog.Any("error", err))
		return
	}
	if err := s.auditor.Record(ctx, ev); err != nil {
		s.logger.Warn("failed to record backup audit event", slog.Any("error", err))
	}
}

// Run performs a single dump-and-upload cycle and records metrics.
func (s *Service) Run(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	release, ok := s.acquireDistributedLock(ctx)
	if !ok {
		return nil
	}
	defer release()

	metrics.BackupLastRunTimestamp.SetToCurrentTime()

	started := time.Now().UTC()
	file, err := os.CreateTemp("", "cadence-backup-*.dump")
	if err != nil {
		metrics.BackupRunsTotal.WithLabelValues("dump_failed").Inc()
		return fmt.Errorf("create temp file: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	dumpStart := time.Now()
	if err := s.dump(ctx, file); err != nil {
		metrics.BackupRunsTotal.WithLabelValues("dump_failed").Inc()
		return err
	}
	metrics.BackupDuration.WithLabelValues("dump").Observe(time.Since(dumpStart).Seconds())

	info, err := file.Stat()
	if err != nil {
		metrics.BackupRunsTotal.WithLabelValues("dump_failed").Inc()
		return fmt.Errorf("stat dump: %w", err)
	}

	key := path.Join(s.prefix, fmt.Sprintf("cadence-%s.dump", started.Format("20060102-150405Z")))
	if _, err := file.Seek(0, 0); err != nil {
		metrics.BackupRunsTotal.WithLabelValues("upload_failed").Inc()
		return fmt.Errorf("rewind dump: %w", err)
	}

	uploadCtx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	uploadStart := time.Now()
	_, err = s.client.PutObject(uploadCtx, s.bucket, key, file, info.Size(), minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	})
	if err != nil {
		metrics.BackupRunsTotal.WithLabelValues("upload_failed").Inc()
		return fmt.Errorf("upload %s: %w", key, err)
	}
	metrics.BackupDuration.WithLabelValues("upload").Observe(time.Since(uploadStart).Seconds())

	metrics.BackupRunsTotal.WithLabelValues("success").Inc()
	metrics.BackupLastSuccessTimestamp.SetToCurrentTime()
	metrics.BackupLastSizeBytes.Set(float64(info.Size()))
	s.logger.Info("database backup uploaded",
		slog.String("key", key), slog.Int64("bytes", info.Size()),
		slog.Duration("elapsed", time.Since(started)))

	s.prune(ctx)
	return nil
}

// dump writes a custom-format (compressed) pg_dump archive into out.
// Credentials go through PGPASSWORD so they never show up in the process list.
func (s *Service) dump(ctx context.Context, out *os.File) error {
	u, err := url.Parse(s.dbURL)
	if err != nil {
		return fmt.Errorf("parse database url: %w", errors.New("invalid DATABASE_URL"))
	}
	if u.User == nil {
		return errors.New("DATABASE_URL is missing user info")
	}
	password, _ := u.User.Password()
	q := u.Query()
	sslmode := q.Get("sslmode")
	if sslmode == "" {
		sslmode = "prefer"
	}

	ctx, cancel := context.WithTimeout(ctx, dumpTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "pg_dump",
		"--format=custom", "--no-owner", "--no-privileges",
		"--host", u.Hostname(), "--port", portOrDefault(u),
		"--username", u.User.Username(),
		"--dbname", strings.TrimPrefix(u.Path, "/"),
		"--file", out.Name(),
	)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.TempDir(),
		"PGPASSWORD=" + password,
		"PGSSLMODE=" + sslmode,
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("pg_dump: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func portOrDefault(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return "5432"
}

// prune deletes backups older than the retention window. No-op when retention is unset.
func (s *Service) prune(ctx context.Context) {
	if s.retention <= 0 {
		return
	}
	cutoff := time.Now().Add(-s.retention)
	prefix := ""
	if s.prefix != "" {
		prefix = strings.TrimSuffix(s.prefix, "/") + "/"
	}
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix}) {
		if obj.Err != nil {
			s.logger.Warn("backup prune: list failed", slog.Any("error", obj.Err))
			return
		}
		base := path.Base(obj.Key)
		if !strings.HasPrefix(base, "cadence-") || !strings.HasSuffix(base, ".dump") || !obj.LastModified.Before(cutoff) {
			continue
		}
		if err := s.client.RemoveObject(ctx, s.bucket, obj.Key, minio.RemoveObjectOptions{}); err != nil {
			s.logger.Warn("backup prune: delete failed", slog.String("key", obj.Key), slog.Any("error", err))
		}
	}
}
