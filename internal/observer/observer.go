package observer

import (
	"context"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configures a Telemetry observer.
type Options struct {
	// LogWriter receives structured JSON log lines. Defaults to io.Discard.
	LogWriter io.Writer
	// Buffer is the bounded log queue. 0 means a synchronously-drained buffer;
	// a full queue drops and counts rather than blocking the request path.
	Buffer int
	// Now is the clock seam for tests.
	Now func() time.Time
}

type logEntry struct {
	TS    time.Time      `json:"ts"`
	Name  string         `json:"event"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type metricKey struct {
	name   string
	labels string
}

// Telemetry implements ports.Observer without ever blocking the caller:
// events go through a bounded queue that drops (and counts) on overflow.
type Telemetry struct {
	w       io.Writer
	ch      chan logEntry
	now     func() time.Time
	dropped int64 // atomic

	mu      sync.Mutex
	metrics map[metricKey]float64 // counters (monotonic; Metric adds, SetMetric sets)
	gauges  map[metricKey]float64 // gauges (current value; SetGauge sets)

	done chan struct{}
	wg   sync.WaitGroup
}

// New starts a telemetry observer with a draining goroutine. Call Close to
// flush and stop it.
func New(opts Options) *Telemetry {
	t := newTelemetry(opts)
	t.wg.Add(1)
	go t.drain()
	return t
}

// newTelemetry builds the struct without starting the consumer. Tests use it
// to observe back-pressure (overflow -> drop) deterministically.
func newTelemetry(opts Options) *Telemetry {
	if opts.LogWriter == nil {
		opts.LogWriter = io.Discard
	}
	if opts.Buffer < 0 {
		opts.Buffer = 0
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Telemetry{
		w:       opts.LogWriter,
		ch:      make(chan logEntry, opts.Buffer),
		now:     opts.Now,
		metrics: make(map[metricKey]float64),
		gauges:  make(map[metricKey]float64),
		done:    make(chan struct{}),
	}
}

func (t *Telemetry) drain() {
	defer t.wg.Done()
	for {
		select {
		case e := <-t.ch:
			t.write(e)
		case <-t.done:
			for {
				select {
				case e := <-t.ch:
					t.write(e)
				default:
					return
				}
			}
		}
	}
}

func (t *Telemetry) write(e logEntry) {
	raw, err := json.Marshal(e)
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	_, _ = t.w.Write(raw)
}

// Close flushes buffered log lines and stops the drain goroutine.
func (t *Telemetry) Close() {
	select {
	case <-t.done:
		return
	default:
	}
	close(t.done)
	t.wg.Wait()
}

// Event implements ports.Observer. Attributes are redacted before logging.
func (t *Telemetry) Event(ctx context.Context, name string, attrs map[string]any) {
	e := logEntry{TS: t.now().UTC(), Name: name, Attrs: redact(attrs)}
	select {
	case t.ch <- e:
	default:
		atomic.AddInt64(&t.dropped, 1) // never block the request path
	}
}

// Span implements ports.Observer. On end it records a structured span log line
// (duration_ms), a span counter and a cumulative duration series, so a trace
// exporter can reconstruct spans from the JSON log and Prometheus can chart them
// (OPS4). The end callback never blocks: it goes through the same bounded,
// redacted queue as Event.
func (t *Telemetry) Span(ctx context.Context, name string) (context.Context, func()) {
	start := t.now()
	return ctx, func() {
		ms := float64(t.now().Sub(start)) / float64(time.Millisecond)
		t.Metric(ctx, "acp_observer_span_total", 1, map[string]string{"name": name})
		t.Metric(ctx, "acp_observer_span_duration_ms_total", ms, map[string]string{"name": name})
		t.Event(ctx, "span.end", map[string]any{"span": name, "duration_ms": ms})
	}
}

// Metric accumulates a counter series. Adding 0 registers the series at its
// current (or zero) value, so a metric name appears even before its first event.
func (t *Telemetry) Metric(ctx context.Context, name string, value float64, labels map[string]string) {
	k := metricKey{name: name, labels: labelString(labels)}
	t.mu.Lock()
	t.metrics[k] += value
	t.mu.Unlock()
}

// SetMetric sets a counter series to an absolute value. It is how durable,
// DB-derived totals (turns, deliveries, messages) are published at scrape time
// without double counting across scrapes.
func (t *Telemetry) SetMetric(name string, value float64, labels map[string]string) {
	k := metricKey{name: name, labels: labelString(labels)}
	t.mu.Lock()
	t.metrics[k] = value
	t.mu.Unlock()
}

// SetGauge sets a gauge series to its current value (e.g. sessions_active).
func (t *Telemetry) SetGauge(name string, value float64, labels map[string]string) {
	k := metricKey{name: name, labels: labelString(labels)}
	t.mu.Lock()
	t.gauges[k] = value
	t.mu.Unlock()
}

// DroppedCount reports queue overflows (acp_observer_dropped_total).
func (t *Telemetry) DroppedCount() int64 { return atomic.LoadInt64(&t.dropped) }

type series struct {
	k metricKey
	v float64
}

func snapshotSeries(m map[metricKey]float64) []series {
	out := make([]series, 0, len(m))
	for k, v := range m {
		out = append(out, series{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].k.name != out[j].k.name {
			return out[i].k.name < out[j].k.name
		}
		return out[i].k.labels < out[j].k.labels
	})
	return out
}

func renderSeries(b *strings.Builder, series []series, kind string) {
	last := ""
	for _, s := range series {
		if s.k.name != last {
			b.WriteString("# TYPE " + s.k.name + " " + kind + "\n")
			last = s.k.name
		}
		b.WriteString(s.k.name)
		if s.k.labels != "" {
			b.WriteString("{" + s.k.labels + "}")
		}
		b.WriteString(" ")
		b.WriteString(strconv.FormatFloat(s.v, 'g', -1, 64))
		b.WriteString("\n")
	}
}

// RenderMetrics emits stable Prometheus text: counters, then gauges, then the
// observer's own dropped-events counter.
func (t *Telemetry) RenderMetrics() string {
	t.mu.Lock()
	counters := snapshotSeries(t.metrics)
	gauges := snapshotSeries(t.gauges)
	t.mu.Unlock()

	var b strings.Builder
	renderSeries(&b, counters, "counter")
	renderSeries(&b, gauges, "gauge")
	b.WriteString("# TYPE acp_observer_dropped_total counter\n")
	b.WriteString("acp_observer_dropped_total ")
	b.WriteString(strconv.FormatInt(atomic.LoadInt64(&t.dropped), 10))
	b.WriteString("\n")
	return b.String()
}

func labelString(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+`="`+labels[k]+`"`)
	}
	return strings.Join(parts, ",")
}

var sensitiveKeys = []string{
	"token", "secret", "password", "authorization", "api_key", "apikey",
	"cookie", "credential", "body", "text", "content", "prompt", "transcript",
}

// redact walks attrs recursively (maps and slices), redacting secret-bearing
// keys and secret-shaped values at any depth, so nested credentials cannot leak
// (OB2, aligned with the MCP adapter's redaction).
func redact(attrs map[string]any) map[string]any {
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]any, len(attrs))
	for k, v := range attrs {
		if isSensitiveKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				out[k] = "[REDACTED]"
				continue
			}
			out[k] = redactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactValue(val)
		}
		return out
	case string:
		if isSensitiveValue(x) {
			return "[REDACTED]"
		}
		return x
	default:
		return v
	}
}

func isSensitiveKey(k string) bool {
	l := strings.ToLower(k)
	for _, s := range sensitiveKeys {
		if strings.Contains(l, s) {
			return true
		}
	}
	return false
}

func isSensitiveValue(s string) bool {
	l := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(l, "bearer ") {
		return true
	}
	for _, p := range []string{"sk_", "ghp_", "xoxb-", "akia"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}
