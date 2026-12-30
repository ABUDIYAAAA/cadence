package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type stubWorker struct {
	name    string
	err     error
	stopped atomic.Bool
}

func (s *stubWorker) Name() string { return s.name }

func (s *stubWorker) Run(ctx context.Context) error {
	if s.err != nil {
		return s.err
	}
	<-ctx.Done()
	s.stopped.Store(true)
	return nil
}

func TestRegistry_ResolveAndRun(t *testing.T) {
	reg := NewRegistry()
	w1 := &stubWorker{name: "outbox"}
	w2 := &stubWorker{name: "audit"}
	reg.Register(w1)
	reg.Register(w2)

	all, err := reg.Resolve("all")
	if err != nil || len(all) != 2 {
		t.Fatalf("Resolve(all) = %d, err=%v", len(all), err)
	}

	one, err := reg.Resolve("audit")
	if err != nil || len(one) != 1 || one[0].Name() != "audit" {
		t.Fatalf("Resolve(audit) = %+v, err=%v", one, err)
	}

	dedup, err := reg.Resolve("outbox, audit, outbox")
	if err != nil || len(dedup) != 2 {
		t.Fatalf("Resolve(list) = %d, err=%v", len(dedup), err)
	}

	if _, err := reg.Resolve("missing"); err == nil {
		t.Fatal("expected error for unknown worker")
	}

	// Fatal error in one worker cancels its sibling cleanly.
	boom := errors.New("boom")
	sibling := &stubWorker{name: "sibling"}
	failing := &stubWorker{name: "failing", err: boom}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err = Run(ctx, []Worker{sibling, failing})
	if !errors.Is(err, boom) {
		t.Fatalf("expected boom error, got %v", err)
	}
	if !sibling.stopped.Load() {
		t.Fatal("expected sibling worker to stop after fatal error")
	}
}
