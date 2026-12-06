package channelhost

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// LocalModule is the built-in "local" channel: a dependency-free module that
// records outbound deliveries in memory and exposes a feedable inbound channel.
// It exists so the public channel data plane (POST /v1/channel-bindings/{id}/
// inbound|outbound) can be exercised end to end without a platform SDK. It is
// an operator/test channel, not a production transport.
type LocalModule struct {
	mu       sync.Mutex
	sent     []ports.Outbound
	subs     map[string]chan ports.Inbound
	delay    time.Duration
	inflight int
}

var _ ports.ChannelModule = (*LocalModule)(nil)

// localMaxSendDelay bounds send_delay_ms so a module Start cannot pin a worker
// beyond the host's 10s Send deadline.
const localMaxSendDelay = 5 * time.Second

// NewLocalModule builds an empty local channel module.
func NewLocalModule() *LocalModule {
	return &LocalModule{subs: make(map[string]chan ports.Inbound)}
}

// Manifest identifies the builtin local channel (C1/C8: same interface as the
// source/process forms).
func (m *LocalModule) Manifest() ports.ModuleManifest {
	return ports.ModuleManifest{
		Key:         "local",
		Kind:        "channel",
		Integration: "builtin",
		Version:     "1.0.0",
		Protocol:    "acp-channel/1",
	}
}

// Hello declares the local channel bidirectional.
func (m *LocalModule) Hello(context.Context) (ports.ModuleCapabilities, error) {
	return ports.ModuleCapabilities{Inbound: true, Outbound: true, Platforms: []string{"local"}}, nil
}

// Start is a bounded no-op: it only records the optional send_delay_ms test
// knob from the channel config. Invalid/negative values fall back to no delay.
func (m *LocalModule) Start(_ context.Context, cfg ports.BindingConfig) error {
	var delay time.Duration
	if cfg.Config != nil {
		delay = localSendDelay(cfg.Config["send_delay_ms"])
	}
	m.mu.Lock()
	m.delay = delay
	m.mu.Unlock()
	return nil
}

// Stop is a no-op: the module owns no external resources.
func (m *LocalModule) Stop(context.Context, string) error { return nil }

// Health always reports healthy; the local module cannot fail.
func (m *LocalModule) Health(context.Context) (ports.ModuleHealth, error) {
	return ports.ModuleHealth{Status: "healthy"}, nil
}

// Send records the outbound after an optional bounded delay. The delay makes a
// worker deliberately slow in C3 backpressure tests without any external I/O.
func (m *LocalModule) Send(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	m.mu.Lock()
	delay := m.delay
	m.inflight++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.inflight--
		m.mu.Unlock()
	}()

	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ports.DeliveryReceipt{}, ctx.Err()
		case <-timer.C:
		}
	}

	m.mu.Lock()
	m.sent = append(m.sent, out)
	m.mu.Unlock()
	return ports.DeliveryReceipt{Status: "sent", At: time.Now().UTC()}, nil
}

// Subscribe returns the binding's feedable inbound channel. It is never closed
// by the module itself; Unsubscribe closes it.
func (m *LocalModule) Subscribe(_ context.Context, b ports.BindingRef) (<-chan ports.Inbound, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch, ok := m.subs[b.BindingID]; ok {
		return ch, nil
	}
	ch := make(chan ports.Inbound, 64)
	m.subs[b.BindingID] = ch
	return ch, nil
}

// Unsubscribe closes and forgets the binding's inbound channel.
func (m *LocalModule) Unsubscribe(_ context.Context, b ports.BindingRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch, ok := m.subs[b.BindingID]; ok {
		close(ch)
		delete(m.subs, b.BindingID)
	}
	return nil
}

// Push feeds one inbound message to a binding subscription, as a platform
// connector would. It reports false when the binding has no live subscription
// or its buffer is full; tests use it to drive the inbound data plane.
func (m *LocalModule) Push(bindingID string, in ports.Inbound) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ch, ok := m.subs[bindingID]
	if !ok {
		return false
	}
	select {
	case ch <- in:
		return true
	default:
		return false
	}
}

// Sent returns a copy of the recorded outbounds in delivery order.
func (m *LocalModule) Sent() []ports.Outbound {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ports.Outbound, len(m.sent))
	copy(out, m.sent)
	return out
}

// SentCount is the number of outbounds the local module accepted.
func (m *LocalModule) SentCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

// InFlight reports Send calls currently sleeping on send_delay_ms. Tests use it
// to hold the outbound worker busy deterministically.
func (m *LocalModule) InFlight() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inflight
}

// localSendDelay parses send_delay_ms from JSON-decoded channel config. Values
// are clamped to [0, localMaxSendDelay]; non-numeric/unusable values mean 0.
func localSendDelay(v any) time.Duration {
	var ms float64
	switch n := v.(type) {
	case float64:
		ms = n
	case float32:
		ms = float64(n)
	case int:
		ms = float64(n)
	case int64:
		ms = float64(n)
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return 0
		}
		ms = f
	case string:
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return 0
		}
		ms = f
	default:
		return 0
	}
	if ms <= 0 {
		return 0
	}
	d := time.Duration(ms * float64(time.Millisecond))
	if d > localMaxSendDelay {
		d = localMaxSendDelay
	}
	return d
}
