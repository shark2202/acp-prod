package event

import (
	"context"
	"sync"

	"acpprod/internal/ports"
)

// Bus is an in-process EventBus: it fans published events out to subscribers
// over bounded channels. Publishing never blocks; a full subscriber buffer
// drops the event rather than stalling the caller.
type Bus struct {
	mu       sync.Mutex
	subs     map[*busSub]struct{}
	capacity int
	closed   bool
}

var _ ports.EventBus = (*Bus)(nil)

// NewBus builds a Bus with the given per-subscription buffer capacity; <=0
// falls back to the package default.
func NewBus(capacity int) *Bus {
	if capacity <= 0 {
		capacity = DefaultSubBuffer
	}
	return &Bus{subs: make(map[*busSub]struct{}), capacity: capacity}
}

// Publish delivers events to every matching live subscription.
func (b *Bus) Publish(_ context.Context, events ...ports.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	for sub := range b.subs {
		for _, e := range events {
			if !matchFilter(sub.filter, e) {
				continue
			}
			sub.trySend(e)
		}
	}
	return nil
}

// Subscribe registers a bounded subscription until the context is cancelled.
func (b *Bus) Subscribe(ctx context.Context, f ports.Filter) (ports.Subscription, error) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ports.New("service_unavailable", "event bus closed")
	}
	sub := &busSub{
		bus:    b,
		ch:     make(chan ports.Event, b.capacity),
		filter: f,
	}
	b.subs[sub] = struct{}{}
	b.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = sub.Close()
	}()
	return sub, nil
}

type busSub struct {
	bus    *Bus
	ch     chan ports.Event
	filter ports.Filter
	once   sync.Once
}

var _ ports.Subscription = (*busSub)(nil)

// Events is the read side of the subscription.
func (s *busSub) Events() <-chan ports.Event { return s.ch }

// Ack is a no-op for the in-process bus; the cursor is the channel itself.
func (s *busSub) Ack(_ context.Context, _ uint64) error { return nil }

// Close unregisters the subscription and closes its channel exactly once.
func (s *busSub) Close() error {
	s.once.Do(func() {
		s.bus.mu.Lock()
		delete(s.bus.subs, s)
		s.bus.mu.Unlock()
		close(s.ch)
	})
	return nil
}

func (s *busSub) trySend(e ports.Event) {
	select {
	case s.ch <- e:
	default:
	}
}
