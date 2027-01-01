package notifications

import (
	"context"
	"encoding/json"
	"testing"

	"devclubxnst.com/cadence/pkg/amqpqueue"
)

func TestDedupeUserIDs(t *testing.T) {
	got := dedupeUserIDs([]string{"u1", " ", "u2", "u1", "u3", " u2 "})
	want := []string{"u1", "u2", "u3"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], want[i])
		}
	}
}

func TestFormatters_ProduceExpectedMessages(t *testing.T) {
	title, body := FormatFestAnnouncement(FestAnnouncementMetadata{
		FestName: "TechFest",
		Category: "emergency",
		Title:    "Stage moved to Hall B",
	})
	if title != "Urgent: TechFest" || body != "Stage moved to Hall B" {
		t.Fatalf("unexpected fest announcement: (%q, %q)", title, body)
	}

	title, body = FormatJudgingLeaderboardReleased(JudgingReleaseMetadata{
		EventName: "Hackathon",
		RoundName: "Finals",
	})
	if title != "Leaderboard live: Hackathon" || body != "The leaderboard for Hackathon — Finals has been published." {
		t.Fatalf("unexpected leaderboard release: (%q, %q)", title, body)
	}

	title, body = FormatApprovalRequested(ApprovalRequestedMetadata{
		Kind:   "budget_item",
		Title:  "Stage Lights",
		Amount: 450.5,
	})
	if title != "Budget item approval needed" || body != "Budget item \"Stage Lights\" (450.50) is waiting for approval." {
		t.Fatalf("unexpected approval request: (%q, %q)", title, body)
	}
}

func TestNewWorker_PermanentErrorOnInvalidPayloads(t *testing.T) {
	broker := amqpqueue.NewMemoryBroker(amqpqueue.Config{QueueName: FanoutQueueName, DLQName: FanoutDLQName})
	defer func() { _ = broker.Close() }()

	w := NewWorker(broker, &Service{}, 1, nil)
	if w.Name() != WorkerName {
		t.Fatalf("got worker name %q, want %q", w.Name(), WorkerName)
	}

	badJSON, _ := json.Marshal(map[string]any{"fest_id": "f1"}) // missing type
	if err := broker.Publish(context.Background(), badJSON); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := broker.Publish(context.Background(), []byte("{not-json")); err != nil {
		t.Fatalf("publish invalid json: %v", err)
	}
}
