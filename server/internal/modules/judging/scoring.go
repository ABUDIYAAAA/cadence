package judging

import (
	"math"
	"sort"
	"time"
)

// ComputedCriterionScore is the validated, normalized result for one criterion on a scorecard.
type ComputedCriterionScore struct {
	CriterionID    string
	RawValue       *float64
	EffectiveValue float64
	WasEmpty       bool
}

// ComputeScorecardTotal validates every criterion input against rubric rules (min/max bounds,
// negative_marking, allow_empty + default_value) and returns the computed total score
// (simple sum or weighted scaled to target_max_score) along with normalized criterion rows.
func ComputeScorecardTotal(
	rubric *Rubric,
	inputs []CriterionScoreInput,
) (float64, []ComputedCriterionScore, error) {
	if rubric == nil || len(rubric.Criteria) == 0 {
		return 0, nil, ErrRubricNotFound
	}

	inputByCrit := make(map[string]*float64, len(inputs))
	for _, in := range inputs {
		inputByCrit[in.CriterionID] = in.Value
	}

	computed := make([]ComputedCriterionScore, 0, len(rubric.Criteria))
	var totalWeight float64
	for _, c := range rubric.Criteria {
		totalWeight += c.Weight
	}

	var sumRaw float64
	var weightedNum float64

	for _, c := range rubric.Criteria {
		rawVal, provided := inputByCrit[c.ID]
		isEmpty := !provided || rawVal == nil

		var eff float64
		if isEmpty {
			if !c.AllowEmpty && !rubric.AllowEmptyDefault {
				return 0, nil, ErrMissingRequiredScore
			}
			eff = c.DefaultValue
		} else {
			eff = *rawVal
		}

		if math.IsNaN(eff) || math.IsInf(eff, 0) {
			return 0, nil, ErrInvalidScoreValue
		}
		minAllowed := c.MinScore
		if !rubric.NegativeMarking && minAllowed < 0 {
			minAllowed = 0
		}
		if !rubric.NegativeMarking && eff < 0 {
			return 0, nil, ErrInvalidScoreValue
		}
		if eff < minAllowed || eff > c.MaxScore {
			return 0, nil, ErrInvalidScoreValue
		}

		computed = append(computed, ComputedCriterionScore{
			CriterionID:    c.ID,
			RawValue:       rawVal,
			EffectiveValue: eff,
			WasEmpty:       isEmpty,
		})

		sumRaw += eff
		if c.MaxScore > 0 {
			weightedNum += (eff / c.MaxScore) * c.Weight
		}
	}

	if rubric.ScoringMode == ScoringModeWeighted {
		if totalWeight <= 0 {
			return 0, computed, nil
		}
		target := rubric.TargetMaxScore
		if target <= 0 {
			target = 100
		}
		return round4(target * (weightedNum / totalWeight)), computed, nil
	}
	return round4(sumRaw), computed, nil
}

// ComputeDynamicETAs computes live ETAs and on-call flags for a panel's ordered queue entries.
// Anchor is max(now, roundStart). Completed/skipped entries have nil ETA; in_progress has ETA = anchor
// (or started_at); subsequent waiting/on_call entries step forward by expectedMinutes each.
// The first `onCallCount` waiting/on_call entries are flagged IsOnCall = true.
func ComputeDynamicETAs(
	now time.Time,
	roundStart *time.Time,
	expectedMinutes int,
	onCallCount int,
	entries []LineupEntry,
) (*time.Time, int) {
	if expectedMinutes <= 0 {
		expectedMinutes = 10
	}
	anchor := now.UTC()
	if roundStart != nil && roundStart.UTC().After(anchor) {
		anchor = roundStart.UTC()
	}

	step := time.Duration(expectedMinutes) * time.Minute
	cursor := anchor
	remaining := 0
	onCallAssigned := 0

	for i := range entries {
		st := entries[i].QueueStatus
		switch st {
		case QueueStatusCompleted, QueueStatusSkipped, QueueStatusDisqualified:
			entries[i].ETA = nil
			entries[i].IsOnCall = false
		case QueueStatusInProgress:
			t := cursor
			if entries[i].StartedAt != nil {
				t = entries[i].StartedAt.UTC()
			}
			entries[i].ETA = &t
			entries[i].IsOnCall = false
			cursor = cursor.Add(step)
			remaining++
		default: // waiting | on_call
			t := cursor
			entries[i].ETA = &t
			if st == QueueStatusOnCall || onCallAssigned < onCallCount {
				entries[i].IsOnCall = true
				onCallAssigned++
			} else {
				entries[i].IsOnCall = false
			}
			cursor = cursor.Add(step)
			remaining++
		}
	}

	if remaining == 0 {
		return nil, 0
	}
	finish := cursor
	return &finish, remaining
}

// ComputeLeaderboard sorts entries by metric ("avg" | "sum"), computes competition/dense/row_number
// ranks, and computes percentiles across all entries in the slice.
func ComputeLeaderboard(entries []LeaderboardEntry, rankingMetric, tieBreakerMode string) []LeaderboardEntry {
	out := make([]LeaderboardEntry, len(entries))
	copy(out, entries)

	scoreOf := func(e LeaderboardEntry) float64 {
		if rankingMetric == RankingMetricSum {
			return e.AggregatedScore
		}
		return e.AvgScore
	}

	sort.SliceStable(out, func(i, j int) bool {
		si, sj := scoreOf(out[i]), scoreOf(out[j])
		if si != sj {
			return si > sj
		}
		if out[i].AvgScore != out[j].AvgScore {
			return out[i].AvgScore > out[j].AvgScore
		}
		if out[i].TeamName != out[j].TeamName {
			return out[i].TeamName < out[j].TeamName
		}
		return out[i].UserName < out[j].UserName
	})

	n := len(out)
	for i := range out {
		// Round display values cleanly.
		out[i].AvgScore = round4(out[i].AvgScore)
		out[i].AggregatedScore = round4(out[i].AggregatedScore)

		// Percentile
		if n <= 1 {
			out[i].Percentile = 100
		} else {
			myScore := scoreOf(out[i])
			strictlyLower := 0
			for j := range out {
				if scoreOf(out[j]) < myScore {
					strictlyLower++
				}
			}
			out[i].Percentile = round2((float64(strictlyLower) / float64(n-1)) * 100)
		}

		// Rank
		switch tieBreakerMode {
		case TieBreakerRowNumber:
			out[i].Rank = i + 1
		case TieBreakerDense:
			if i == 0 {
				out[i].Rank = 1
			} else if scoreOf(out[i]) == scoreOf(out[i-1]) {
				out[i].Rank = out[i-1].Rank
			} else {
				out[i].Rank = out[i-1].Rank + 1
			}
		default: // competition (1, 1, 3)
			if i == 0 {
				out[i].Rank = 1
			} else if scoreOf(out[i]) == scoreOf(out[i-1]) {
				out[i].Rank = out[i-1].Rank
			} else {
				out[i].Rank = i + 1
			}
		}
	}
	return out
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
