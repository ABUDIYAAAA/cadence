package notifications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"devclubxnst.com/cadence/internal/outbox"
	"devclubxnst.com/cadence/internal/worker"
	"devclubxnst.com/cadence/pkg/amqpqueue"
	"github.com/jackc/pgx/v5"
)

const (
	// FanoutQueueName is the RabbitMQ queue used for async multi-recipient notification fan-out.
	FanoutQueueName = "notifications.fanout"
	// FanoutDLQName is the dead-letter queue for malformed or permanently failed fan-out jobs.
	FanoutDLQName = "notifications.fanout.dlq"
	// FanoutEventType is the outbox_events.event_type for notification fan-out jobs.
	FanoutEventType = "notification.fanout"
	// WorkerName is the registry name for the notification fan-out worker in cmd/worker.
	WorkerName = "notifications_fanout"
)

// FanoutItem represents a single personalized notification inside a batch fan-out job
// (for example, judging panel releases where each recipient has a distinct panel/venue/ETA).
type FanoutItem struct {
	UserID string          `json:"user_id"`
	Title  string          `json:"title"`
	Body   string          `json:"body"`
	Meta   json.RawMessage `json:"meta,omitempty"`
}

// FanoutJob is the self-contained payload persisted in outbox_events and relayed to RabbitMQ.
// Either (UserIDs + Title/Body/Meta) for shared broadcasts or Items for personalized batches is populated.
type FanoutJob struct {
	Type    NotificationType `json:"type"`
	FestID  string           `json:"fest_id"`
	UserIDs []string         `json:"user_ids,omitempty"`
	Title   string           `json:"title,omitempty"`
	Body    string           `json:"body,omitempty"`
	Meta    json.RawMessage  `json:"meta,omitempty"`
	Items   []FanoutItem     `json:"items,omitempty"`
}

// WithOutbox enables async multi-recipient fan-out through the transactional outbox.
func (s *Service) WithOutbox(w *outbox.Writer) *Service {
	s.outbox = w
	return s
}

func dedupeUserIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func marshalMeta(meta any) (json.RawMessage, error) {
	if meta == nil {
		return nil, nil
	}
	if raw, ok := meta.(json.RawMessage); ok {
		return raw, nil
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return nil, fmt.Errorf("marshal notification metadata: %w", err)
	}
	return b, nil
}

// EnqueueFanout enqueues a shared-payload broadcast notification for many recipients as a single
// outbox_events row. When no outbox writer is configured, it falls back to inline delivery.
func (s *Service) EnqueueFanout(
	ctx context.Context,
	festID string,
	notifType NotificationType,
	userIDs []string,
	title, body string,
	meta any,
) error {
	cleanIDs := dedupeUserIDs(userIDs)
	if len(cleanIDs) == 0 {
		return nil
	}
	rawMeta, err := marshalMeta(meta)
	if err != nil {
		return err
	}
	if s.outbox != nil {
		job := FanoutJob{
			Type:    notifType,
			FestID:  festID,
			UserIDs: cleanIDs,
			Title:   title,
			Body:    body,
			Meta:    rawMeta,
		}
		return s.outbox.Enqueue(ctx, "", FanoutQueueName, FanoutEventType, job)
	}

	var firstErr error
	for _, uid := range cleanIDs {
		if err := s.deliverSingle(ctx, uid, festID, notifType, title, body, rawMeta); err != nil {
			s.logger.Warn("inline notification delivery failed",
				slog.String("type", string(notifType)),
				slog.String("user_id", uid),
				slog.Any("error", err),
			)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// EnqueueFanoutTx inserts a notification fan-out job inside the caller's Postgres transaction
// so the notification commits atomically with the business mutation (never lost on crash).
func (s *Service) EnqueueFanoutTx(
	ctx context.Context,
	tx pgx.Tx,
	festID string,
	notifType NotificationType,
	userIDs []string,
	title, body string,
	meta any,
) error {
	cleanIDs := dedupeUserIDs(userIDs)
	if len(cleanIDs) == 0 {
		return nil
	}
	rawMeta, err := marshalMeta(meta)
	if err != nil {
		return err
	}
	if s.outbox == nil || tx == nil {
		return s.EnqueueFanout(ctx, festID, notifType, cleanIDs, title, body, meta)
	}
	job := FanoutJob{
		Type:    notifType,
		FestID:  festID,
		UserIDs: cleanIDs,
		Title:   title,
		Body:    body,
		Meta:    rawMeta,
	}
	return s.outbox.EnqueueTx(ctx, tx, "", FanoutQueueName, FanoutEventType, job)
}

// EnqueueFanoutItemsTx inserts personalized per-recipient notifications inside tx.
func (s *Service) EnqueueFanoutItemsTx(
	ctx context.Context,
	tx pgx.Tx,
	festID string,
	notifType NotificationType,
	items []FanoutItem,
) error {
	clean := make([]FanoutItem, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.UserID) == "" {
			continue
		}
		clean = append(clean, it)
	}
	if len(clean) == 0 {
		return nil
	}
	if s.outbox == nil || tx == nil {
		return s.EnqueueFanoutItems(ctx, festID, notifType, clean)
	}
	job := FanoutJob{
		Type:   notifType,
		FestID: festID,
		Items:  clean,
	}
	return s.outbox.EnqueueTx(ctx, tx, "", FanoutQueueName, FanoutEventType, job)
}

// EnqueueFanoutItems enqueues personalized per-recipient notifications as a single outbox_events row.
// When no outbox writer is configured, it falls back to inline delivery.
func (s *Service) EnqueueFanoutItems(
	ctx context.Context,
	festID string,
	notifType NotificationType,
	items []FanoutItem,
) error {
	clean := make([]FanoutItem, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.UserID) == "" {
			continue
		}
		clean = append(clean, it)
	}
	if len(clean) == 0 {
		return nil
	}
	if s.outbox != nil {
		job := FanoutJob{
			Type:   notifType,
			FestID: festID,
			Items:  clean,
		}
		return s.outbox.Enqueue(ctx, "", FanoutQueueName, FanoutEventType, job)
	}

	var firstErr error
	for _, it := range clean {
		if err := s.deliverSingle(ctx, it.UserID, festID, notifType, it.Title, it.Body, it.Meta); err != nil {
			s.logger.Warn("inline personalized notification delivery failed",
				slog.String("type", string(notifType)),
				slog.String("user_id", it.UserID),
				slog.Any("error", err),
			)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// isFestInternalNotification reports whether notifType is strictly scoped to fest_members
// (as opposed to event participants, external judges, or CanvasFlow respondents).
func isFestInternalNotification(t NotificationType) bool {
	switch t {
	case TypeFestAnnouncement,
		TypeTaskAssigned,
		TypeTaskDeadlineReminder,
		TypeTaskCommentMention,
		TypeChatMention,
		TypeApprovalRequested,
		TypeBudgetItemReviewed:
		return true
	default:
		return false
	}
}

func (s *Service) deliverSingle(
	ctx context.Context,
	userID, festID string,
	notifType NotificationType,
	title, body string,
	rawMeta json.RawMessage,
) error {
	if userID == "" {
		return nil
	}
	// Delivery-time authz floor: skip removed fest members for fest-internal notifications so queued
	// messages never leak after revocation. Cancellation/unassignment notices and event/judging/CanvasFlow
	// types (which legitimately reach external participants & non-member judges) are exempt (V2-CRIT-08).
	if s.memberChecker != nil && festID != "" && isFestInternalNotification(notifType) {
		isMember, err := s.memberChecker(ctx, festID, userID)
		if err != nil {
			return fmt.Errorf("verify recipient fest membership: %w", err)
		}
		if !isMember {
			return nil
		}
	}
	if prefs, err := s.repo.GetPreferences(ctx, userID); err == nil && !prefs.IsEnabled(notifType) {
		return nil
	}
	var fID *string
	if festID != "" {
		fID = &festID
	}
	_, err := s.Send(ctx, userID, fID, notifType, title, body, rawMeta)
	return err
}

// stampIdempotencyKey injects metadata.idempotency_key if not already set so RabbitMQ retries
// are deduplicated by PostgreSQL's partial unique index on (user_id, idempotency_key) (V2-CRIT-09).
func stampIdempotencyKey(raw json.RawMessage, key string) json.RawMessage {
	if key == "" {
		return raw
	}
	obj := make(map[string]any)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &obj); err != nil {
			return raw
		}
	}
	if existing, ok := obj["idempotency_key"].(string); ok && strings.TrimSpace(existing) != "" {
		return raw
	}
	obj["idempotency_key"] = key
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// DeliverFanoutJob processes a single decoded FanoutJob inside the worker process.
func (s *Service) DeliverFanoutJob(ctx context.Context, job FanoutJob) error {
	return s.DeliverFanoutJobWithKey(ctx, job, "")
}

// DeliverFanoutJobWithKey processes a FanoutJob with a deterministic jobKey so partial-batch
// retries never create duplicate notifications for already-delivered recipients (V2-CRIT-09).
func (s *Service) DeliverFanoutJobWithKey(ctx context.Context, job FanoutJob, jobKey string) error {
	var (
		attempted int
		failed    int
		firstErr  error
	)

	handleErr := func(uid string, err error) {
		failed++
		if firstErr == nil {
			firstErr = err
		}
		s.logger.Warn("failed to deliver fanned-out notification",
			slog.String("type", string(job.Type)),
			slog.String("fest_id", job.FestID),
			slog.String("user_id", uid),
			slog.Any("error", err),
		)
	}

	if len(job.Items) > 0 {
		for _, it := range job.Items {
			if strings.TrimSpace(it.UserID) == "" {
				continue
			}
			attempted++
			meta := it.Meta
			if jobKey != "" {
				meta = stampIdempotencyKey(meta, fmt.Sprintf("fanout:%s:%s", jobKey, it.UserID))
			}
			if err := s.deliverSingle(ctx, it.UserID, job.FestID, job.Type, it.Title, it.Body, meta); err != nil {
				handleErr(it.UserID, err)
			}
		}
	} else {
		for _, uid := range dedupeUserIDs(job.UserIDs) {
			attempted++
			meta := job.Meta
			if jobKey != "" {
				meta = stampIdempotencyKey(meta, fmt.Sprintf("fanout:%s:%s", jobKey, uid))
			}
			if err := s.deliverSingle(ctx, uid, job.FestID, job.Type, job.Title, job.Body, meta); err != nil {
				handleErr(uid, err)
			}
		}
	}

	if failed > 0 {
		return fmt.Errorf("%d/%d notification deliveries failed for type=%s: %w", failed, attempted, job.Type, firstErr)
	}
	return nil
}

// NewWorker returns a QueueWorker consuming notifications.fanout jobs from RabbitMQ.
// Malformed payloads are marked Permanent so they route directly to the DLQ.
func NewWorker(broker amqpqueue.Broker, svc *Service, concurrency int, logger *slog.Logger) worker.Worker {
	if logger == nil {
		logger = slog.Default()
	}
	handler := func(ctx context.Context, msg amqpqueue.Delivery) error {
		var job FanoutJob
		if err := json.Unmarshal(msg.Body, &job); err != nil {
			return amqpqueue.Permanent(fmt.Errorf("decode notification fanout job: %w", err))
		}
		if job.Type == "" {
			return amqpqueue.Permanent(fmt.Errorf("notification fanout job missing type"))
		}
		if len(job.UserIDs) == 0 && len(job.Items) == 0 {
			return nil
		}
		jobKey := ""
		if rawID, ok := msg.Headers["x-event-id"]; ok {
			if sID, ok := rawID.(string); ok {
				jobKey = strings.TrimSpace(sID)
			}
		}
		if jobKey == "" {
			sum := sha256.Sum256(msg.Body)
			jobKey = hex.EncodeToString(sum[:16])
		}
		return svc.DeliverFanoutJobWithKey(ctx, job, jobKey)
	}
	return worker.NewQueueWorker(WorkerName, broker, handler, concurrency, logger)
}

// Formatters shared by inline Send* and async Enqueue* paths so titles & bodies never diverge.

func FormatTaskAssigned(meta TaskAssignedMetadata) (title, body string) {
	title = "New task assigned"
	body = fmt.Sprintf("You have been assigned \"%s\"", meta.TaskTitle)
	if meta.FestName != "" {
		body = fmt.Sprintf("You have been assigned \"%s\" in %s", meta.TaskTitle, meta.FestName)
	}
	return title, body
}

func FormatTaskCommentMention(meta TaskCommentMentionMetadata) (title, body string) {
	title = "You were mentioned in a comment"
	author := meta.AuthorName
	if author == "" {
		author = "A teammate"
	}
	return title, fmt.Sprintf("%s mentioned you on \"%s\"", author, meta.TaskTitle)
}

func FormatEventAnnouncement(meta EventAnnouncementMetadata) (title, body string) {
	title = fmt.Sprintf("New update for %s", meta.EventName)
	if meta.Category == "problem_statement" {
		title = fmt.Sprintf("Problem statement released: %s", meta.EventName)
	}
	return title, meta.Title
}

func FormatFestAnnouncement(meta FestAnnouncementMetadata) (title, body string) {
	title = fmt.Sprintf("Announcement from %s", meta.FestName)
	if meta.Category == "emergency" {
		title = fmt.Sprintf("Urgent: %s", meta.FestName)
	}
	return title, meta.Title
}

func FormatEventRegistrationStatus(meta EventRegistrationStatusMetadata) (title, body string) {
	subject := "Your registration"
	if meta.TeamName != "" {
		subject = fmt.Sprintf("Team %q", meta.TeamName)
	}
	switch meta.Status {
	case "approved", "confirmed":
		title = fmt.Sprintf("%s approved", meta.EventName)
		body = fmt.Sprintf("%s has been approved for %s.", subject, meta.EventName)
	case "promoted":
		title = fmt.Sprintf("Promoted from waitlist: %s", meta.EventName)
		body = fmt.Sprintf("%s has been moved off the waitlist and confirmed for %s.", subject, meta.EventName)
	case "waitlisted":
		title = fmt.Sprintf("Waitlisted: %s", meta.EventName)
		body = fmt.Sprintf("%s has been placed on the waitlist for %s.", subject, meta.EventName)
	case "rejected":
		title = fmt.Sprintf("Registration update: %s", meta.EventName)
		body = fmt.Sprintf("%s was not approved for %s.", subject, meta.EventName)
	default:
		title = fmt.Sprintf("Registration update: %s", meta.EventName)
		body = fmt.Sprintf("%s status for %s is now %s.", subject, meta.EventName, meta.Status)
	}
	if meta.Reason != "" {
		body = fmt.Sprintf("%s Reason: %s", body, meta.Reason)
	}
	return title, body
}

func FormatEventAccessGranted(meta EventAccessGrantedMetadata) (title, body string) {
	title = fmt.Sprintf("Added to %s", meta.EventName)
	body = fmt.Sprintf("You have been added to %s.", meta.EventName)
	if meta.FestName != "" {
		body = fmt.Sprintf("You have been added to %s in %s.", meta.EventName, meta.FestName)
	}
	return title, body
}

func FormatApprovalRequested(meta ApprovalRequestedMetadata) (title, body string) {
	switch meta.Kind {
	case "event_publish":
		return "Event publish approval needed", fmt.Sprintf("%q is waiting for approval to be published.", meta.Title)
	case "event_announcement":
		return "Event announcement approval needed", fmt.Sprintf("Announcement %q for %s is waiting for approval.", meta.Title, meta.EventName)
	case "fest_announcement":
		return "Fest announcement approval needed", fmt.Sprintf("Fest announcement %q is waiting for approval.", meta.Title)
	case "budget_item":
		return "Budget item approval needed", fmt.Sprintf("Budget item %q (%.2f) is waiting for approval.", meta.Title, meta.Amount)
	case "hospitality_budget_item":
		return "Hospitality budget approval needed", fmt.Sprintf("Guest budget item %q (%.2f) is waiting for approval.", meta.Title, meta.Amount)
	default:
		return "Approval needed", fmt.Sprintf("%q is waiting for approval.", meta.Title)
	}
}

func FormatJudgingPanelsReleased(meta JudgingReleaseMetadata) (title, body string) {
	title = fmt.Sprintf("Judging panels released: %s", meta.RoundName)
	if meta.Role == "judge" {
		return title, fmt.Sprintf("You are assigned to %s (%s) for %s — %s.", meta.PanelName, meta.Venue, meta.EventName, meta.RoundName)
	}
	if meta.PanelName != "" {
		return title, fmt.Sprintf("Your judging slot is ready for %s (%s): %s at %s.", meta.EventName, meta.RoundName, meta.PanelName, meta.Venue)
	}
	return title, fmt.Sprintf("The judging lineup for %s — %s is now live.", meta.EventName, meta.RoundName)
}

func FormatJudgingLeaderboardReleased(meta JudgingReleaseMetadata) (title, body string) {
	return fmt.Sprintf("Leaderboard live: %s", meta.EventName), fmt.Sprintf("The leaderboard for %s — %s has been published.", meta.EventName, meta.RoundName)
}

func FormatJudgingSubmissionFormReleased(meta JudgingReleaseMetadata) (title, body string) {
	return fmt.Sprintf("Submission form open: %s", meta.RoundName), fmt.Sprintf("The submission form for %s — %s is now open.", meta.EventName, meta.RoundName)
}

func FormatJudgingPanelAssigned(meta JudgingReleaseMetadata) (title, body string) {
	title = fmt.Sprintf("Assigned to judging panel: %s", meta.PanelName)
	if meta.Venue != "" {
		return title, fmt.Sprintf("You have been assigned to %s (%s) for %s — %s.", meta.PanelName, meta.Venue, meta.EventName, meta.RoundName)
	}
	return title, fmt.Sprintf("You have been assigned to %s for %s — %s.", meta.PanelName, meta.EventName, meta.RoundName)
}

func FormatJudgingScoresUnlocked(meta JudgingReleaseMetadata) (title, body string) {
	title = fmt.Sprintf("Scores reopened: %s", meta.RoundName)
	if meta.PanelName != "" {
		return title, fmt.Sprintf("Scoring has been reopened for %s in %s — %s.", meta.PanelName, meta.EventName, meta.RoundName)
	}
	return title, fmt.Sprintf("Scoring has been reopened for %s — %s.", meta.EventName, meta.RoundName)
}

func FormatCanvasFlowAlert(meta CanvasFlowAlertMetadata) (title, body string) {
	switch meta.Kind {
	case "needs_reconnect":
		return "CanvasFlow connection needs reconnect", fmt.Sprintf("Your CanvasFlow connection in %s expired or was revoked. Reconnect it to resume form syncing.", meta.FestName)
	case "sync_failed":
		msg := fmt.Sprintf("A CanvasFlow response failed to auto-sync for form %q.", meta.FormTitle)
		if strings.TrimSpace(meta.Message) != "" {
			msg = fmt.Sprintf("%s Reason: %s", msg, strings.TrimSpace(meta.Message))
		}
		return "CanvasFlow sync failed", msg
	case "auto_registered":
		return "Registration confirmed via form", fmt.Sprintf("Your submission to %q has been synced and registered.", meta.FormTitle)
	default:
		return "CanvasFlow update", strings.TrimSpace(meta.Message)
	}
}

func FormatTaskUnassigned(meta TaskUnassignedMetadata) (title, body string) {
	title = fmt.Sprintf("Removed from task: %s", meta.TaskTitle)
	if meta.FestName != "" {
		return title, fmt.Sprintf("You are no longer assigned to %q in %s.", meta.TaskTitle, meta.FestName)
	}
	return title, fmt.Sprintf("You are no longer assigned to %q.", meta.TaskTitle)
}

func FormatBudgetItemReviewed(meta BudgetItemReviewedMetadata) (title, body string) {
	label := "Budget item"
	if meta.Kind == "hospitality_budget_item" {
		label = "Hospitality budget item"
	}
	switch meta.Status {
	case "approved":
		title = fmt.Sprintf("%s approved", label)
		body = fmt.Sprintf("Your %s %q (%.2f) was approved.", strings.ToLower(label), meta.Title, meta.Amount)
	case "rejected":
		title = fmt.Sprintf("%s rejected", label)
		body = fmt.Sprintf("Your %s %q (%.2f) was rejected.", strings.ToLower(label), meta.Title, meta.Amount)
	case "needs_revision":
		title = fmt.Sprintf("%s needs revision", label)
		body = fmt.Sprintf("Your %s %q (%.2f) requires revision.", strings.ToLower(label), meta.Title, meta.Amount)
	default:
		title = fmt.Sprintf("%s updated", label)
		body = fmt.Sprintf("Your %s %q (%.2f) status is now %s.", strings.ToLower(label), meta.Title, meta.Amount, meta.Status)
	}
	if strings.TrimSpace(meta.Comment) != "" {
		body = fmt.Sprintf("%s Note: %s", body, strings.TrimSpace(meta.Comment))
	}
	return title, body
}
