package judging

import (
	"context"
	"fmt"
	"strings"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

// --- Panels & Judge Assignment ---

func (s *Service) ListPanels(ctx context.Context, festSlug, eventSlug, roundID, userID string) ([]Panel, error) {
	_, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	return s.repo.ListPanels(ctx, roundID)
}

func (s *Service) CreatePanel(ctx context.Context, festSlug, eventSlug, roundID, userID string, req CreatePanelRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if len(name) < 2 || len(name) > 120 {
		return nil, ErrInvalidPanelName
	}
	createdBy := userID
	p, err := s.repo.CreatePanel(ctx, Panel{
		FestID:      fest.ID,
		EventID:     ev.ID,
		RoundID:     roundID,
		Name:        name,
		Venue:       strings.TrimSpace(req.Venue),
		Description: strings.TrimSpace(req.Description),
		SortOrder:   req.SortOrder,
		CreatedBy:   &createdBy,
	})
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelCreated, pkgAudit.TargetJudgingPanel, p.ID,
		fmt.Sprintf("Created panel %q (%s) in round %s", p.Name, p.Venue, roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: p.ID, Details: map[string]any{"name": p.Name, "venue": p.Venue}},
	)
	return p, nil
}

func (s *Service) UpdatePanel(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string, req UpdatePanelRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return nil, err
	}
	existing, err := s.repo.GetPanelByID(ctx, roundID, panelID)
	if err != nil {
		return nil, err
	}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if len(n) < 2 || len(n) > 120 {
			return nil, ErrInvalidPanelName
		}
		existing.Name = n
	}
	if req.Venue != nil {
		existing.Venue = strings.TrimSpace(*req.Venue)
	}
	if req.Description != nil {
		existing.Description = strings.TrimSpace(*req.Description)
	}
	if req.SortOrder != nil {
		existing.SortOrder = *req.SortOrder
	}
	updated, err := s.repo.UpdatePanel(ctx, *existing)
	if err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelUpdated, pkgAudit.TargetJudgingPanel, updated.ID,
		fmt.Sprintf("Updated panel %q (%s)", updated.Name, updated.Venue),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: updated.ID, Details: map[string]any{"name": updated.Name, "venue": updated.Venue}},
	)
	return updated, nil
}

func (s *Service) DeletePanel(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return err
	}
	if round.ScoresLocked {
		return ErrScoresLocked
	}
	lockedOrScored, err := s.repo.PanelHasLockedEntriesOrScorecards(ctx, panelID)
	if err != nil {
		return err
	}
	if lockedOrScored {
		return ErrScoresLocked
	}
	if err := s.repo.DeletePanel(ctx, roundID, panelID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelDeleted, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Deleted panel %s from round %s", panelID, roundID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID},
	)
	return nil
}

func (s *Service) CopyPanelsFromRound(ctx context.Context, festSlug, eventSlug, targetRoundID, sourceRoundID, userID string) ([]Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, userID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(sourceRoundID) == "" || sourceRoundID == targetRoundID {
		return nil, ErrSameRoundCopy
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, targetRoundID); err != nil {
		return nil, err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, sourceRoundID); err != nil {
		return nil, ErrCrossEventReference
	}
	panels, err := s.repo.CopyPanelsFromRound(ctx, fest.ID, ev.ID, sourceRoundID, targetRoundID, userID)
	if err == nil {
		s.recordAudit(ctx, fest.ID, userID, pkgAudit.ActionJudgingPanelsCopied, pkgAudit.TargetJudgingRound, targetRoundID,
			fmt.Sprintf("Copied %d panels from round %s to round %s", len(panels), sourceRoundID, targetRoundID),
			pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: targetRoundID, Details: map[string]any{"source_round_id": sourceRoundID, "panel_count": len(panels)}},
		)
	}
	return panels, err
}

func (s *Service) AssignPanelJudges(ctx context.Context, festSlug, eventSlug, roundID, panelID, actorID string, req AssignJudgesRequest) (*Panel, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.ScoresLocked {
		return nil, ErrScoresLocked
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return nil, err
	}
	if len(req.UserIDs) == 0 {
		return nil, ErrInvalidImportData
	}

	cleaned := make([]string, 0, len(req.UserIDs))
	seen := make(map[string]bool, len(req.UserIDs))
	for _, raw := range req.UserIDs {
		uid := strings.TrimSpace(raw)
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		ok, err := s.repo.IsFestJudge(ctx, fest.ID, uid)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrNotJudgeRole
		}
		cleaned = append(cleaned, uid)
	}
	if len(cleaned) == 0 {
		return nil, ErrInvalidImportData
	}
	if err := s.repo.AddPanelJudges(ctx, panelID, cleaned, actorID); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelJudgesAssigned, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Assigned %d judge(s) to panel %s", len(cleaned), panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, Details: map[string]any{"judge_user_ids": cleaned}},
	)
	panel, err := s.repo.GetPanelByID(ctx, roundID, panelID)
	if err != nil {
		return nil, err
	}
	if s.panelJudgesNotifier != nil && len(cleaned) > 0 {
		s.panelJudgesNotifier(ctx, fest, ev, round, panel, cleaned)
	}
	return panel, nil
}

func (s *Service) RemovePanelJudge(ctx context.Context, festSlug, eventSlug, roundID, panelID, judgeUserID, actorID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return err
	}
	if round.ScoresLocked {
		return ErrScoresLocked
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return err
	}
	hasLocked, err := s.repo.JudgeHasLockedScoresOnPanel(ctx, panelID, judgeUserID)
	if err != nil {
		return err
	}
	if hasLocked {
		return ErrScoresLocked
	}
	if err := s.repo.RemovePanelJudge(ctx, panelID, judgeUserID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelJudgeRemoved, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Removed judge %s from panel %s", judgeUserID, panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: judgeUserID},
	)
	return nil
}

// --- Panel Entries & Distribution ---

func (s *Service) ListPanelEntries(ctx context.Context, festSlug, eventSlug, roundID, panelID, userID string) ([]PanelEntry, error) {
	_, _, _, err := s.authorizePanelRead(ctx, festSlug, eventSlug, roundID, panelID, userID)
	if err != nil {
		return nil, err
	}
	return s.repo.ListPanelEntries(ctx, roundID, panelID)
}

func (s *Service) AssignPanelEntries(ctx context.Context, festSlug, eventSlug, roundID, panelID, actorID string, req AssignEntriesRequest) ([]PanelEntry, error) {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return nil, err
	}
	round, err := s.repo.GetRoundByID(ctx, ev.ID, roundID)
	if err != nil {
		return nil, err
	}
	if round.ScoresLocked {
		return nil, ErrScoresLocked
	}
	if _, err := s.repo.GetPanelByID(ctx, roundID, panelID); err != nil {
		return nil, err
	}
	subjects, err := normalizeSubjectsForEvent(ev, req)
	if err != nil {
		return nil, err
	}

	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}
	eligibleByKey := make(map[string]bool, len(eligible))
	for _, e := range eligible {
		eligibleByKey[e.Key()] = true
	}
	for _, subj := range subjects {
		if !eligibleByKey[subj.Key()] {
			return nil, ErrEntryNotConfirmed
		}
	}

	if err := s.repo.UpsertPanelEntries(ctx, fest.ID, ev.ID, roundID, panelID, subjects, AssignedViaManual, actorID); err != nil {
		return nil, err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelEntriesAssigned, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Manually assigned %d entry/entries to panel %s", len(subjects), panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, Details: map[string]any{"count": len(subjects)}},
	)
	return s.repo.ListPanelEntries(ctx, roundID, panelID)
}

func (s *Service) RemovePanelEntry(ctx context.Context, festSlug, eventSlug, roundID, panelID, entryID, actorID string) error {
	fest, ev, err := s.authorizeEventJudgingManage(ctx, festSlug, eventSlug, actorID)
	if err != nil {
		return err
	}
	if _, err := s.repo.GetRoundByID(ctx, ev.ID, roundID); err != nil {
		return err
	}
	if err := s.repo.DeletePanelEntry(ctx, roundID, panelID, entryID); err != nil {
		return err
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingPanelEntryRemoved, pkgAudit.TargetJudgingPanel, panelID,
		fmt.Sprintf("Removed entry %s from panel %s", entryID, panelID),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: roundID, PanelID: panelID, EntityID: entryID},
	)
	return nil
}

