package judging

import (
	"context"
	"crypto/rand"
	"math/big"
	"strings"
	"time"

	"devclubxnst.com/cadence/internal/modules/fests"
	"devclubxnst.com/cadence/internal/realtime"
	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// EventOrganiserChecker reports whether userID is an Event Organiser for the given event.
type EventOrganiserChecker func(ctx context.Context, festID, eventID, userID string) (bool, error)

// AuditLogReader is the narrow read port owned by internal/modules/audit for listing judging audit logs.
type AuditLogReader func(ctx context.Context, festID string, limit, offset int) ([]JudgingAuditLogEntry, error)

// RealtimePublisher is the narrow seam used to stream live leaderboard/lineup updates over WebSockets.
type RealtimePublisher interface {
	Publish(ctx context.Context, topic string, env realtime.Envelope) error
}

// PanelsReleasedRecipient describes one participant or judge notified when panels/lineup are released.
type PanelsReleasedRecipient struct {
	UserID    string
	Role      string // "participant" | "judge"
	PanelName string
	Venue     string
	ETA       *time.Time
}

type PanelsReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, recipients []PanelsReleasedRecipient)
type LeaderboardReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, userIDs []string)
type SubmissionFormReleasedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, userIDs []string)
type PanelJudgesAssignedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, panel *Panel, judgeUserIDs []string)
type ScoresUnlockedNotifier func(ctx context.Context, fest *fests.Fest, ev *EventInfo, round *Round, scope, targetID, panelName string, judgeUserIDs []string)

type Service struct {
	repo                    *Repository
	festsSvc                *fests.Service
	isEventOrganiser        EventOrganiserChecker
	publisher               RealtimePublisher
	auditor                 pkgAudit.Recorder
	auditReader             AuditLogReader
	panelsReleasedNotifier  PanelsReleasedNotifier
	leaderboardRelNotifier  LeaderboardReleasedNotifier
	submissionFormNotifier  SubmissionFormReleasedNotifier
	panelJudgesNotifier     PanelJudgesAssignedNotifier
	scoresUnlockedNotifier  ScoresUnlockedNotifier
}

func NewService(repo *Repository, festsSvc *fests.Service) *Service {
	return &Service{
		repo:     repo,
		festsSvc: festsSvc,
	}
}

func (s *Service) WithEventOrganiserChecker(fn EventOrganiserChecker) *Service {
	s.isEventOrganiser = fn
	return s
}

func (s *Service) WithRealtimePublisher(pub RealtimePublisher) *Service {
	s.publisher = pub
	return s
}

func (s *Service) WithAuditor(rec pkgAudit.Recorder) *Service {
	s.auditor = rec
	if s.repo != nil {
		s.repo.WithAuditor(rec)
	}
	return s
}

func (s *Service) WithPanelsReleasedNotifier(fn PanelsReleasedNotifier) *Service {
	s.panelsReleasedNotifier = fn
	return s
}

func (s *Service) WithLeaderboardReleasedNotifier(fn LeaderboardReleasedNotifier) *Service {
	s.leaderboardRelNotifier = fn
	return s
}

func (s *Service) WithSubmissionFormReleasedNotifier(fn SubmissionFormReleasedNotifier) *Service {
	s.submissionFormNotifier = fn
	return s
}

func (s *Service) WithPanelJudgesAssignedNotifier(fn PanelJudgesAssignedNotifier) *Service {
	s.panelJudgesNotifier = fn
	return s
}

func (s *Service) WithScoresUnlockedNotifier(fn ScoresUnlockedNotifier) *Service {
	s.scoresUnlockedNotifier = fn
	return s
}

func (s *Service) authorizeFestJudgingManage(ctx context.Context, festSlug, userID string) (*fests.Fest, error) {
	fest, _, err := s.festsSvc.Authorize(ctx, festSlug, userID, fests.PermFestJudgingManage)
	if err != nil {
		return nil, mapFestErr(err)
	}
	return fest, nil
}

func (s *Service) authorizeEventJudgingManage(ctx context.Context, festSlug, eventSlug, userID string) (*fests.Fest, *EventInfo, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, nil, err
	}
	if access.HasPermission(fests.PermFestJudgingManage) || access.HasPermission(fests.PermFestEventsUpdate) {
		return fest, ev, nil
	}
	if s.isEventOrganiser != nil {
		ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID)
		if oErr == nil && ok {
			return fest, ev, nil
		}
	}
	return nil, nil, ErrForbidden
}

func (s *Service) authorizePanelRead(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) (*fests.Fest, *EventInfo, *Panel, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, nil, nil, mapFestErr(err)
	}
	if access == nil {
		return nil, nil, nil, ErrForbidden
	}
	ev, err := s.repo.GetEventBySlug(ctx, fest.ID, eventSlug)
	if err != nil {
		return nil, nil, nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, nil, nil, err
	}
	panel, err := s.repo.GetPanelByID(ctx, roundID, panelID)
	if err != nil {
		return nil, nil, nil, err
	}
	if access.HasPermission(fests.PermFestJudgingManage) || access.HasPermission(fests.PermFestEventsUpdate) {
		return fest, ev, panel, nil
	}
	if s.isEventOrganiser != nil {
		if ok, oErr := s.isEventOrganiser(ctx, fest.ID, ev.ID, userID); oErr == nil && ok {
			return fest, ev, panel, nil
		}
	}
	// Judges must still hold fest.judging.score (closes stale judging_panel_judges rows)
	// and may not view draft rounds.
	if round.Status == RoundStatusDraft || !access.HasPermission(fests.PermFestJudgingScore) {
		return nil, nil, nil, ErrForbidden
	}
	if ok, jErr := s.repo.IsJudgeOnPanel(ctx, panel.ID, userID); jErr == nil && ok {
		return fest, ev, panel, nil
	}
	return nil, nil, nil, ErrForbidden
}

// --- Fest-Level Judge Endpoints ---

func (s *Service) ListFestJudges(ctx context.Context, festSlug, userID string) ([]FestJudgeMember, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil {
		return nil, ErrForbidden
	}
	// Any organiser / judging manager / event organiser may need the judge picker;
	// non-organiser participants & judges cannot list all fest judges unless they hold judging.manage.
	if !access.IsOrganiser && !access.HasPermission(fests.PermFestJudgingManage) {
		return nil, ErrForbidden
	}
	return s.repo.ListFestJudges(ctx, fest.ID)
}

func (s *Service) ListMyPanels(ctx context.Context, festSlug, userID string) ([]JudgeAssignedPanel, error) {
	fest, access, err := s.festsSvc.GetFestWithAccess(ctx, festSlug, userID)
	if err != nil {
		return nil, mapFestErr(err)
	}
	if access == nil || !access.HasPermission(fests.PermFestJudgingScore) {
		return nil, ErrForbidden
	}
	return s.repo.ListJudgePanels(ctx, fest.ID, userID)
}


// --- Helpers ---

type entryLookup struct {
	byKey   map[string]EligibleEntry
	byName  map[string]EligibleEntry
	byEmail map[string]EligibleEntry
}

func buildEntryLookup(entries []EligibleEntry) entryLookup {
	l := entryLookup{
		byKey:   make(map[string]EligibleEntry, len(entries)),
		byName:  make(map[string]EligibleEntry, len(entries)),
		byEmail: make(map[string]EligibleEntry, len(entries)*2),
	}
	for _, e := range entries {
		l.byKey[e.Key()] = e
		if e.TeamName != "" {
			l.byName[strings.ToLower(strings.TrimSpace(e.TeamName))] = e
		}
		if e.UserName != "" {
			l.byName[strings.ToLower(strings.TrimSpace(e.UserName))] = e
		}
		if e.UserEmail != "" {
			l.byEmail[strings.ToLower(strings.TrimSpace(e.UserEmail))] = e
		}
		if e.LeaderEmail != "" {
			l.byEmail[strings.ToLower(strings.TrimSpace(e.LeaderEmail))] = e
		}
		for _, em := range e.MemberEmails {
			if em != "" {
				l.byEmail[strings.ToLower(strings.TrimSpace(em))] = e
			}
		}
	}
	return l
}

func (l entryLookup) match(raw string) (EligibleEntry, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return EligibleEntry{}, false
	}
	if e, ok := l.byName[norm]; ok {
		return e, true
	}
	if e, ok := l.byEmail[norm]; ok {
		return e, true
	}
	if e, ok := l.byKey["team:"+raw]; ok {
		return e, true
	}
	if e, ok := l.byKey["user:"+raw]; ok {
		return e, true
	}
	return EligibleEntry{}, false
}

func normalizeSubjectsForEvent(ev *EventInfo, req AssignEntriesRequest) ([]EntrySubject, error) {
	var subjects []EntrySubject
	seen := make(map[string]bool)
	if ev.ParticipationMode == "team" {
		if len(req.TeamIDs) == 0 || len(req.UserIDs) > 0 {
			return nil, ErrInvalidSubject
		}
		for _, raw := range req.TeamIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			idCopy := id
			subjects = append(subjects, EntrySubject{TeamID: &idCopy})
		}
	} else {
		if len(req.UserIDs) == 0 || len(req.TeamIDs) > 0 {
			return nil, ErrInvalidSubject
		}
		for _, raw := range req.UserIDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			idCopy := id
			subjects = append(subjects, EntrySubject{UserID: &idCopy})
		}
	}
	if len(subjects) == 0 {
		return nil, ErrInvalidSubject
	}
	return subjects, nil
}

func isValidRoundType(rt string) bool {
	return rt == RoundTypeSubmission || rt == RoundTypeJudging || rt == RoundTypeHybrid
}

func isValidRoundStatus(st string) bool {
	return st == RoundStatusDraft || st == RoundStatusActive || st == RoundStatusClosed
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	return &t
}

func cryptoRandIntn(n int) int {
	if n <= 1 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		return 0
	}
	return int(v.Int64())
}

func mapFestErr(err error) error {
	if err == fests.ErrForbidden {
		return ErrForbidden
	}
	return err
}
