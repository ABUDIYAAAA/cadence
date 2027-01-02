package worker

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"devclubxnst.com/cadence/pkg/amqpqueue"
)

// Worker is a runnable background process unit that respects context cancellation.
type Worker interface {
	Name() string
	Run(ctx context.Context) error
}

// QueueWorker adapts any amqpqueue.Broker + Handler into a Worker with graceful shutdown.
type QueueWorker struct {
	name        string
	broker      amqpqueue.Broker
	handler     amqpqueue.Handler
	concurrency int
	logger      *slog.Logger
}

func NewQueueWorker(name string, broker amqpqueue.Broker, handler amqpqueue.Handler, concurrency int, logger *slog.Logger) *QueueWorker {
	if concurrency <= 0 {
		concurrency = 1
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &QueueWorker{
		name:        name,
		broker:      broker,
		handler:     handler,
		concurrency: concurrency,
		logger:      logger.With(slog.String("worker", name)),
	}
}

func (w *QueueWorker) Name() string {
	return w.name
}

func (w *QueueWorker) Run(ctx context.Context) error {
	if w.broker == nil {
		return fmt.Errorf("worker %q: broker is nil", w.name)
	}
	if w.handler == nil {
		return fmt.Errorf("worker %q: handler is nil", w.name)
	}

	w.logger.Info("starting queue worker", slog.Int("concurrency", w.concurrency))
	w.broker.StartConsumers(ctx, w.concurrency, w.handler)
	<-ctx.Done()
	w.logger.Info("stopping queue worker")
	if waiter, ok := w.broker.(interface{ Wait() }); ok {
		waiter.Wait()
	}
	return nil
}

// Registry holds named workers so a single cmd/worker binary can run any subset.
type Registry struct {
	mu      sync.RWMutex
	workers map[string]Worker
}

func NewRegistry() *Registry {
	return &Registry{
		workers: make(map[string]Worker),
	}
}

// Register adds a worker by Name(), panicking on duplicate names or nil workers.
func (r *Registry) Register(w Worker) {
	if w == nil || strings.TrimSpace(w.Name()) == "" {
		panic("worker: cannot register nil or unnamed worker")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.workers[w.Name()]; exists {
		panic(fmt.Sprintf("worker: duplicate worker registration %q", w.Name()))
	}
	r.workers[w.Name()] = w
}

// Names returns all registered worker names in sorted order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.workers))
	for name := range r.workers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Resolve selects workers from a comma-separated spec (or "all").
func (r *Registry) Resolve(spec string) ([]Worker, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.EqualFold(spec, "all") {
		names := r.Names()
		r.mu.RLock()
		defer r.mu.RUnlock()
		out := make([]Worker, 0, len(names))
		for _, name := range names {
			out = append(out, r.workers[name])
		}
		return out, nil
	}

	seen := make(map[string]struct{})
	var out []Worker
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, part := range strings.Split(spec, ",") {
		name := strings.TrimSpace(strings.ToLower(part))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		w, ok := r.workers[name]
		if !ok {
			return nil, fmt.Errorf("unknown worker %q (available: %s)", name, strings.Join(r.Names(), ", "))
		}
		seen[name] = struct{}{}
		out = append(out, w)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no workers selected from %q", spec)
	}
	return out, nil
}

// Run executes all selected workers concurrently. If any worker returns a non-nil error,
// sibling workers are cancelled and the first error is returned after all exit.
func Run(ctx context.Context, workers []Worker) error {
	if len(workers) == 0 {
		return nil
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)

	for _, w := range workers {
		wg.Add(1)
		go func(wk Worker) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("worker %q panicked: %v", wk.Name(), r)
					})
					cancel()
				}
			}()
			if err := wk.Run(runCtx); err != nil {
				errOnce.Do(func() {
					firstErr = fmt.Errorf("worker %q: %w", wk.Name(), err)
				})
				cancel()
			}
		}(w)
	}

	wg.Wait()
	return firstErr
}
