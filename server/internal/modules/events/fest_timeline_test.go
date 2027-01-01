package events

import (
	"testing"
	"time"
)

func TestDetectTimelineConflicts(t *testing.T) {
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	at := func(h, m int) *time.Time {
		ts := base.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
		return &ts
	}

	entries := []FestTimelineEntry{
		{
			Kind: TimelineKindEvent, ID: "ev1", Title: "Hackathon", Venue: "Main Audi",
			EventID: "ev1", StartTime: at(0, 0), EndTime: at(3, 0),
		},
		// Same venue, overlapping -> VENUE CONFLICT
		{
			Kind: TimelineKindEvent, ID: "ev2", Title: "Keynote", Venue: " main audi ",
			EventID: "ev2", StartTime: at(2, 0), EndTime: at(4, 0),
		},
		// Different venue, overlapping with both ev1 (10-13) and ev2 (12-14) -> TIME OVERLAPS
		{
			Kind: TimelineKindEvent, ID: "ev3", Title: "Robotics", Venue: "Lab 1",
			EventID: "ev3", StartTime: at(1, 0), EndTime: at(2, 30),
		},
		// Step inside ev1 at the same venue -> NOT a conflict with ev1
		{
			Kind: TimelineKindTimelineItem, ID: "st1", Title: "Opening", Venue: "Main Audi",
			EventID: "ev1", StartTime: at(0, 30), EndTime: at(1, 0),
		},
		// Same venue back-to-back (14:00-15:00 vs 12:00-14:00) -> NOT a conflict
		{
			Kind: TimelineKindEvent, ID: "ev4", Title: "Closing", Venue: "Main Audi",
			EventID: "ev4", StartTime: at(4, 0), EndTime: at(5, 0),
		},
		// Task entry -> counted in summary, never flagged as venue conflict
		{
			Kind: TimelineKindTask, ID: "t1", Title: "Setup mics",
			StartTime: at(0, 0),
		},
	}

	conflicts, summary := detectTimelineConflicts(entries)

	if summary.TotalEvents != 4 {
		t.Fatalf("TotalEvents = %d, want 4", summary.TotalEvents)
	}
	if summary.TotalTimelineItems != 1 {
		t.Fatalf("TotalTimelineItems = %d, want 1", summary.TotalTimelineItems)
	}
	if summary.TotalTasks != 1 {
		t.Fatalf("TotalTasks = %d, want 1", summary.TotalTasks)
	}
	if summary.VenueConflictCount != 1 {
		t.Fatalf("VenueConflictCount = %d, want 1 (conflicts: %+v)", summary.VenueConflictCount, conflicts)
	}
	if summary.TimeOverlapCount != 2 {
		t.Fatalf("TimeOverlapCount = %d, want 2 (conflicts: %+v)", summary.TimeOverlapCount, conflicts)
	}
	if len(summary.Venues) != 2 {
		t.Fatalf("Venues = %v, want 2 unique venues", summary.Venues)
	}
	if !entries[0].HasVenueConflict || !entries[1].HasVenueConflict {
		t.Fatalf("expected ev1 and ev2 to have HasVenueConflict=true")
	}
	if entries[3].HasVenueConflict {
		t.Fatalf("expected child timeline item st1 not to conflict with its parent event ev1")
	}
	if entries[4].HasVenueConflict {
		t.Fatalf("expected back-to-back event ev4 not to have a venue conflict")
	}
	if !entries[2].HasTimeOverlap {
		t.Fatalf("expected ev3 to have HasTimeOverlap=true")
	}
}

func TestDetectTimelineConflicts_CrossModuleKinds(t *testing.T) {
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	at := func(h, m int) *time.Time {
		ts := base.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
		return &ts
	}

	entries := []FestTimelineEntry{
		{
			Kind: TimelineKindEvent, ID: "ev1", Title: "Hackathon", Venue: "Room 101",
			EventID: "ev1", StartTime: at(0, 0), EndTime: at(4, 0),
		},
		// Judging round belonging to ev1 in Room 101 -> NOT a conflict with parent ev1.
		{
			Kind: TimelineKindJudgingRound, ID: "rd1", Title: "Finals", Venue: "Room 101",
			EventID: "ev1", StartTime: at(1, 0), EndTime: at(2, 0),
		},
		// Judging round belonging to ev2 using panel room "Room 101" (via extraVenues) -> VENUE CONFLICT with ev1!
		{
			Kind: TimelineKindJudgingRound, ID: "rd2", Title: "Design Pitch", Venue: "Lobby",
			extraVenues: []string{"room 101", "Room 102"},
			EventID:     "ev2", StartTime: at(2, 0), EndTime: at(3, 0),
		},
		// Hospitality item and check-in gate overlap ev1 in time & venue, but must NOT trigger venue/time conflicts.
		{
			Kind: TimelineKindHospitalityItem, ID: "h1", Title: "VIP Arrival", Venue: "Room 101",
			StartTime: at(0, 30), EndTime: at(1, 30),
		},
		{
			Kind: TimelineKindCheckinGate, ID: "g1", Title: "Main Gate", Venue: "Room 101",
			StartTime: at(0, 0), EndTime: at(2, 0),
		},
	}

	conflicts, summary := detectTimelineConflicts(entries)

	if summary.TotalJudgingRounds != 2 || summary.TotalHospitalityItems != 1 || summary.TotalCheckinGates != 1 {
		t.Fatalf("unexpected summary counts: %+v", summary)
	}
	if summary.VenueConflictCount != 1 {
		t.Fatalf("VenueConflictCount = %d, want 1 (conflicts: %+v)", summary.VenueConflictCount, conflicts)
	}
	if summary.TimeOverlapCount != 0 {
		t.Fatalf("TimeOverlapCount = %d, want 0", summary.TimeOverlapCount)
	}
	if entries[1].HasVenueConflict {
		t.Fatalf("expected rd1 not to conflict with its own parent event ev1")
	}
	if !entries[2].HasVenueConflict || !entries[0].HasVenueConflict {
		t.Fatalf("expected rd2 (extraVenues) and ev1 to flag a venue conflict")
	}
	if entries[3].HasVenueConflict || entries[4].HasVenueConflict {
		t.Fatalf("expected hospitality/check-in entries never to flag venue conflicts")
	}
}
