package judging

import (
	"context"
	"fmt"

	pkgAudit "devclubxnst.com/cadence/pkg/audit"
)

func (s *Service) AutoDistributeEntries(ctx context.Context, festSlug, eventSlug, roundID, actorID string, req AutoDistributeRequest) (*AutoDistributeResult, error) {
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
	panels, err := s.repo.ListPanels(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	if len(panels) == 0 {
		return nil, ErrNoPanelsToDistribute
	}

	eligible, err := s.repo.ListEligibleEntries(ctx, ev)
	if err != nil {
		return nil, err
	}

	// Filter by track if the round is track-scoped.
	if round.TrackID != nil && *round.TrackID != "" {
		trackMap, err := s.repo.GetEventTrackEntryMap(ctx, ev.ID)
		if err != nil {
			return nil, err
		}
		filtered := make([]EligibleEntry, 0, len(eligible))
		for _, e := range eligible {
			if trackMap[e.Key()] == *round.TrackID {
				filtered = append(filtered, e)
			}
		}
		eligible = filtered
	}

	// Optionally filter to only entries that submitted the round's linked CanvasFlow form.
	if req.OnlySubmitted && round.FormID != nil && *round.FormID != "" {
		submittedKeys, err := s.repo.ListSubmittedSubjectKeys(ctx, fest.ID, *round.FormID)
		if err != nil {
			return nil, err
		}
		filtered := make([]EligibleEntry, 0, len(eligible))
		for _, e := range eligible {
			if submittedKeys[e.Key()] {
				filtered = append(filtered, e)
			}
		}
		eligible = filtered
	}

	existingAssignments := make(map[string]string)
	existingCounts := make(map[string]int, len(panels))
	if !req.Reset {
		existingAssignments, err = s.repo.GetRoundPanelAssignments(ctx, round.ID)
		if err != nil {
			return nil, err
		}
		for _, pid := range existingAssignments {
			existingCounts[pid]++
		}
	}

	pending := make([]EntrySubject, 0, len(eligible))
	skippedExisting := 0
	for _, e := range eligible {
		if !req.Reset {
			if _, already := existingAssignments[e.Key()]; already {
				skippedExisting++
				continue
			}
		}
		pending = append(pending, e.Subject())
	}

	plan := ComputeBalancedDistribution(panels, pending, existingCounts, req.Shuffle, cryptoRandIntn)
	if err := s.repo.ApplyDistributionPlan(ctx, fest.ID, ev.ID, round.ID, req.Reset, plan, actorID); err != nil {
		return nil, err
	}

	updatedPanels, err := s.repo.ListPanels(ctx, round.ID)
	if err != nil {
		return nil, err
	}
	summaries := make([]PanelDistributionSummary, 0, len(updatedPanels))
	totalAssigned := 0
	for _, p := range updatedPanels {
		summaries = append(summaries, PanelDistributionSummary{
			PanelID:    p.ID,
			PanelName:  p.Name,
			Venue:      p.Venue,
			EntryCount: p.EntryCount,
		})
		totalAssigned += p.EntryCount
	}
	res := &AutoDistributeResult{
		RoundID:            round.ID,
		NewlyAssignedCount: len(pending),
		TotalAssignedCount: totalAssigned,
		SkippedExisting:    skippedExisting,
		Panels:             summaries,
	}
	s.recordAudit(ctx, fest.ID, actorID, pkgAudit.ActionJudgingAutoDistributed, pkgAudit.TargetJudgingRound, round.ID,
		fmt.Sprintf("Auto-distributed %d entries across %d panels in round %s", res.NewlyAssignedCount, len(summaries), round.Name),
		pkgAudit.JudgingMetadata{EventID: ev.ID, EventSlug: ev.Slug, RoundID: round.ID, Details: map[string]any{"newly_assigned": res.NewlyAssignedCount, "total_assigned": res.TotalAssignedCount, "reset": req.Reset, "shuffle": req.Shuffle}},
	)
	return res, nil
}

// ComputeBalancedDistribution assigns pending entries to panels using least-loaded selection
// (ties broken by panel order), preserving existing panel loads so all panels stay balanced
// within +/- 1 entry.
func ComputeBalancedDistribution(
	panels []Panel,
	pending []EntrySubject,
	existingCounts map[string]int,
	shuffle bool,
	randIntn func(int) int,
) map[string][]EntrySubject {
	plan := make(map[string][]EntrySubject, len(panels))
	if len(panels) == 0 || len(pending) == 0 {
		return plan
	}

	items := make([]EntrySubject, len(pending))
	copy(items, pending)
	if shuffle && randIntn != nil && len(items) > 1 {
		for i := len(items) - 1; i > 0; i-- {
			j := randIntn(i + 1)
			items[i], items[j] = items[j], items[i]
		}
	}

	loads := make([]int, len(panels))
	for i, p := range panels {
		loads[i] = existingCounts[p.ID]
	}

	for _, subj := range items {
		bestIdx := 0
		for i := 1; i < len(panels); i++ {
			if loads[i] < loads[bestIdx] {
				bestIdx = i
			}
		}
		pid := panels[bestIdx].ID
		plan[pid] = append(plan[pid], subj)
		loads[bestIdx]++
	}
	return plan
}

