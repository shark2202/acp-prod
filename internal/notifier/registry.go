package notifier

import (
	"context"
	"net/http"
	"reflect"
	"sync"

	"acpprod/internal/ports"
)

// Registry is the builtin/source swap surface (docs/05-mechanisms.md §5.12.2):
// it binds a channel name to a ports.Notifier and dispatches Send on
// env.Channel. Swapping an implementation therefore changes only "which
// transport carries the message and which transport brings the reply back" —
// never the Kernel's decision order, verdict or action verb (invariant K5).
//
// It holds the routing table and nothing else: no escalation, session or
// delivery state, no database, no EventLog (invariant K2).
type Registry struct {
	mu        sync.RWMutex
	notifiers map[string]ports.Notifier
}

var _ ports.Notifier = (*Registry)(nil)

// NewRegistry builds an empty registry. The zero value is also usable.
func NewRegistry() *Registry { return &Registry{} }

// Register binds channel to n. Empty channel names, nil notifiers and
// duplicates are rejected: a silent overwrite could swap a working notifier for
// a broken one while an escalation is open.
func (r *Registry) Register(channel string, n ports.Notifier) error {
	if channel == "" {
		return &ports.Error{Code: "invalid_channel", Message: "notifier channel is empty", HTTPStatus: http.StatusUnprocessableEntity}
	}
	if isNilNotifier(n) {
		return &ports.Error{Code: "invalid_notifier", Message: "notifier is nil for channel " + channel, HTTPStatus: http.StatusUnprocessableEntity}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.notifiers[channel]; ok {
		return &ports.Error{Code: "conflict", Message: "notifier channel already registered: " + channel, HTTPStatus: http.StatusConflict}
	}
	if r.notifiers == nil {
		r.notifiers = make(map[string]ports.Notifier)
	}
	r.notifiers[channel] = n
	return nil
}

// Unregister removes a channel binding. It is used when a process notifier is
// stopped or replaced; an unknown channel is a no-op. Removing a binding turns
// subsequent Sends into the typed 503 notifier_unavailable (fail-safe) rather
// than silently keeping a dead transport.
func (r *Registry) Unregister(channel string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.notifiers[channel]; !ok {
		return false
	}
	delete(r.notifiers, channel)
	return true
}

// Send dispatches one envelope to the notifier registered for its channel. An
// unknown channel is a typed 503 and changes nothing: fail-safe means "not
// delivered / stay open", never a silent success that would look like
// someone was notified (invariant K5).
func (r *Registry) Send(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	r.mu.RLock()
	n := r.notifiers[env.Channel]
	r.mu.RUnlock()
	if n == nil {
		return ports.DeliveryReceipt{}, &ports.Error{
			Code:       "notifier_unavailable",
			Message:    "no notifier registered for channel " + env.Channel,
			HTTPStatus: http.StatusServiceUnavailable,
		}
	}
	return n.Send(ctx, env)
}

// FuncNotifier adapts a function to ports.Notifier. It is the source
// (in-process Go package) form: a notifier without a struct, state or
// lifecycle.
type FuncNotifier func(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error)

var _ ports.Notifier = FuncNotifier(nil)

// Send implements ports.Notifier.
func (f FuncNotifier) Send(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	return f(ctx, env)
}

// NewBuiltinRegistry builds a registry with the builtin inbox and callback
// outlets registered against one stateless Notifier.
func NewBuiltinRegistry(opt Options) *Registry {
	return NewRegistryWithBuiltin(New(opt))
}

// NewRegistryWithBuiltin binds an already constructed Notifier to the builtin
// inbox and callback channels. It lets the composition root keep the concrete
// Notifier for inbound IngestReply while the evaluator holds the Registry.
func NewRegistryWithBuiltin(n *Notifier) *Registry {
	r := NewRegistry()
	// Both registrations are static, non-empty and distinct: neither can fail.
	_ = r.Register("inbox", n)
	_ = r.Register("callback", n)
	return r
}

// isNilNotifier reports whether n is nil, including a typed nil pointer/func
// stored in the interface (which would otherwise panic on Send).
func isNilNotifier(n ports.Notifier) bool {
	if n == nil {
		return true
	}
	v := reflect.ValueOf(n)
	switch v.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}
