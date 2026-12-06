package pluginhost

import (
	"context"
	"sync"

	"acpprod/internal/ports"
)

// hosted is the stable ChannelModule identity for one installed plugin. Its
// backing implementation can be swapped at upgrade time while subscribers keep
// the same inbound channels, so in-flight subscriptions survive a safe-point
// upgrade (PL4).
type hosted struct {
	id       ports.PluginID
	manifest ports.ModuleManifest
	spec     ports.PluginSpec

	mu    sync.RWMutex
	inner ports.ChannelModule

	subMu sync.Mutex
	subs  map[string]chan ports.Inbound
	refs  map[string]ports.BindingRef
	stops map[string]chan struct{}
	ctx   context.Context
}

var _ ports.ChannelModule = (*hosted)(nil)

// Managed reports that the spawn/hello/start/stop lifecycle belongs to the
// plugin host. The channel host uses it to attach routing without starting the
// plugin a second time (FR-C8).
func (m *hosted) Managed() bool { return true }

func newHosted(id ports.PluginID, spec ports.PluginSpec, inner ports.ChannelModule) *hosted {
	return &hosted{
		id: id,
		manifest: ports.ModuleManifest{
			Key: spec.Key, Kind: spec.Kind, Integration: spec.Integration,
			Version: spec.Version, Protocol: channelProtocol,
		},
		spec:  spec,
		inner: inner,
		subs:  make(map[string]chan ports.Inbound),
		refs:  make(map[string]ports.BindingRef),
		stops: make(map[string]chan struct{}),
	}
}

func (m *hosted) Manifest() ports.ModuleManifest {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.manifest
}

func (m *hosted) withInner() ports.ChannelModule {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.inner
}

func (m *hosted) setInner(inner ports.ChannelModule) {
	m.mu.Lock()
	m.inner = inner
	m.mu.Unlock()
}

func (m *hosted) currentInner() ports.ChannelModule { return m.withInner() }

func (m *hosted) setSpec(spec ports.PluginSpec) {
	m.mu.Lock()
	m.spec = spec
	m.manifest = ports.ModuleManifest{
		Key: spec.Key, Kind: spec.Kind, Integration: spec.Integration,
		Version: spec.Version, Protocol: channelProtocol,
	}
	m.mu.Unlock()
}

func (m *hosted) Hello(ctx context.Context) (ports.ModuleCapabilities, error) {
	return m.withInner().Hello(ctx)
}

func (m *hosted) Start(ctx context.Context, cfg ports.BindingConfig) error {
	return m.withInner().Start(ctx, cfg)
}

func (m *hosted) Stop(ctx context.Context, reason string) error {
	inner := m.withInner()
	if inner == nil {
		return nil
	}
	return inner.Stop(ctx, reason)
}

func (m *hosted) Send(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	inner := m.withInner()
	if inner == nil {
		return ports.DeliveryReceipt{}, &ports.Error{Code: "plugin_crashed", Message: "no backing module", HTTPStatus: 502}
	}
	return inner.Send(ctx, out)
}

func (m *hosted) Health(ctx context.Context) (ports.ModuleHealth, error) {
	inner := m.withInner()
	if inner == nil {
		return ports.ModuleHealth{Status: "failed"}, nil
	}
	return inner.Health(ctx)
}

func (m *hosted) Subscribe(ctx context.Context, ref ports.BindingRef) (<-chan ports.Inbound, error) {
	m.subMu.Lock()
	if ch, ok := m.subs[ref.BindingID]; ok {
		m.subMu.Unlock()
		return ch, nil
	}
	m.ctx = ctx
	ch := make(chan ports.Inbound, 64)
	stop := make(chan struct{})
	m.subs[ref.BindingID] = ch
	m.refs[ref.BindingID] = ref
	m.stops[ref.BindingID] = stop
	m.subMu.Unlock()

	if err := m.startBridge(ctx, ref, ch, stop); err != nil {
		m.subMu.Lock()
		delete(m.subs, ref.BindingID)
		delete(m.refs, ref.BindingID)
		delete(m.stops, ref.BindingID)
		m.subMu.Unlock()
		close(stop)
		return nil, err
	}
	return ch, nil
}

func (m *hosted) Unsubscribe(ctx context.Context, ref ports.BindingRef) error {
	m.subMu.Lock()
	if stop, ok := m.stops[ref.BindingID]; ok {
		close(stop)
		delete(m.stops, ref.BindingID)
	}
	delete(m.subs, ref.BindingID)
	delete(m.refs, ref.BindingID)
	m.subMu.Unlock()
	if inner := m.withInner(); inner != nil {
		_ = inner.Unsubscribe(ctx, ref)
	}
	return nil
}

// startBridge copies the backing module's inbound channel into the stable
// subscriber channel until stop fires.
func (m *hosted) startBridge(ctx context.Context, ref ports.BindingRef, dst chan ports.Inbound, stop <-chan struct{}) error {
	inner := m.withInner()
	if inner == nil {
		return &ports.Error{Code: "plugin_crashed", Message: "no backing module", HTTPStatus: 502}
	}
	src, err := inner.Subscribe(ctx, ref)
	if err != nil {
		return err
	}
	go func() {
		for {
			select {
			case <-stop:
				return
			case in, ok := <-src:
				if !ok {
					return
				}
				if in.BindingRef.BindingID == "" {
					in.BindingRef.BindingID = ref.BindingID
				}
				select {
				case dst <- in:
				case <-stop:
					return
				}
			}
		}
	}()
	return nil
}

// rebind re-attaches every live subscription to the (new) backing module while
// keeping the subscriber channels intact.
func (m *hosted) rebind() {
	m.subMu.Lock()
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	oldStops := m.stops
	m.stops = make(map[string]chan struct{}, len(m.refs))
	refs := make(map[string]ports.BindingRef, len(m.refs))
	chans := make(map[string]chan ports.Inbound, len(m.subs))
	for k, v := range m.refs {
		refs[k] = v
	}
	for k, v := range m.subs {
		chans[k] = v
	}
	m.subMu.Unlock()

	for _, s := range oldStops {
		close(s)
	}
	for id, ref := range refs {
		stop := make(chan struct{})
		m.subMu.Lock()
		m.stops[id] = stop
		m.subMu.Unlock()
		_ = m.startBridge(ctx, ref, chans[id], stop)
	}
}
