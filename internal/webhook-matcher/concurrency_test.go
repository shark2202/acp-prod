package webhookmatcher

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"acpprod/internal/ports"
)

// countingInjector records every Prompt call without collapsing repeated
// idempotency keys. The production supervisor dedups by key, so a raw count is
// the strict assertion that the ingress itself never dispatches a delivery
// twice (A2-4 "无重复注入").
type countingInjector struct {
	mu    sync.Mutex
	calls int
	keys  map[string]int
}

func newCountingInjector() *countingInjector {
	return &countingInjector{keys: map[string]int{}}
}

func (c *countingInjector) Prompt(_ context.Context, _ string, in ports.TurnInput) (ports.TurnID, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	c.keys[in.IdempotencyKey]++
	return ports.TurnID(fmt.Sprintf("turn_%d", c.calls)), nil
}

func (c *countingInjector) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *countingInjector) maxPerKey() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	max := 0
	for _, n := range c.keys {
		if n > max {
			max = n
		}
	}
	return max
}

type hookOutcome struct {
	code    int
	status  string
	id      string
	err     error
	latency time.Duration
}

func signedDedupRequest(endpointKey, secret, dedup string, ts time.Time, body []byte) *http.Request {
	tsRaw := strconv.FormatInt(ts.Unix(), 10)
	req := httptest.NewRequest(http.MethodPost, "/hooks/"+endpointKey, bytes.NewReader(body))
	req.Header.Set("X-ACP-Timestamp", tsRaw)
	req.Header.Set("X-ACP-Signature", signHMAC([]byte(secret), tsRaw, body))
	req.Header.Set("X-ACP-Dedup-Key", dedup)
	return req
}

func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sorted := append([]time.Duration(nil), ds...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(float64(len(sorted)) * p)
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

// TestA2_4_ConcurrentIngressNoLossNoDuplicate floods the signed ingress with
// 1000 concurrent deliveries per wave:
//   - five distinct-key waves: every request 202/accepted, exactly one delivery
//     row and one injection per request (no loss);
//   - a final same-key wave replaying wave 0's 1000 dedup keys: every request
//     202/duplicate with the original delivery_id and no new injection
//     (no duplicate injection).
//
// Latency samples (p50/p99) are recorded as informational benchmark data only;
// wall-clock thresholds are not a gate because they depend on machine load. The
// "202 path is not blocked by injection" property is asserted semantically in
// TestA2_4_AcceptedPathDoesNotWaitForInjection. Set ACP_TEST_PERF=1 to opt into
// the historical 100ms p99 design-target check on a quiet machine.
func TestA2_4_ConcurrentIngressNoLossNoDuplicate(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	inj := newCountingInjector()
	ing := newIngress(t, d, inj, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 1<<20)
	insertWebhookTrigger(t, d, "ci", key, "POST", "run {{payload.seq}}",
		`[{"path":"$.action","equals":"completed"}]`)

	const n = 1000
	const waves = 5

	type waveResult struct {
		ids map[int]string
		p99 time.Duration
	}
	runWave := func(label, keyPrefix, wantStatus string) waveResult {
		outcomes := make(map[int]hookOutcome, n)
		ids := make(map[int]string, n)
		var mu sync.Mutex
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				body := []byte(fmt.Sprintf(`{"action":"completed","seq":%d}`, i))
				dedup := fmt.Sprintf("%s-%d", keyPrefix, i)
				began := time.Now()
				code, res, err := ing.ReceiveHook(context.Background(), key,
					signedDedupRequest(key, "s3cr3t", dedup, now, body))
				out := hookOutcome{code: code, err: err, latency: time.Since(began)}
				if err == nil {
					out.status, _ = res["status"].(string)
					out.id, _ = res["delivery_id"].(string)
				}
				mu.Lock()
				outcomes[i] = out
				if out.id != "" {
					ids[i] = out.id
				}
				mu.Unlock()
			}(i)
		}
		close(start)
		wg.Wait()

		latencies := make([]time.Duration, 0, n)
		for i := 0; i < n; i++ {
			o, ok := outcomes[i]
			if !ok {
				t.Fatalf("%s: delivery %d missing from results (lost)", label, i)
			}
			if o.err != nil {
				t.Fatalf("%s: delivery %d error: %v", label, i, o.err)
			}
			if o.code != http.StatusAccepted {
				t.Fatalf("%s: delivery %d code=%d want 202", label, i, o.code)
			}
			if o.status != wantStatus {
				t.Fatalf("%s: delivery %d status=%q want %q", label, i, o.status, wantStatus)
			}
			if o.id == "" {
				t.Fatalf("%s: delivery %d has no delivery_id", label, i)
			}
			latencies = append(latencies, o.latency)
		}
		// Injections are dispatched asynchronously off the 202 path; wait for the
		// worker to drain before asserting counts.
		waitIdle(t, ing)
		p99 := percentile(latencies, 0.99)
		t.Logf("%s: n=%d p50=%v p99=%v", label, n, percentile(latencies, 0.50), p99)
		return waveResult{ids: ids, p99: p99}
	}

	// Five normal-mode samples; take the worst p99 as the W4 verdict.
	var worst time.Duration
	var firstIDs map[int]string
	for w := 0; w < waves; w++ {
		label := fmt.Sprintf("distinct wave %d", w)
		res := runWave(label, fmt.Sprintf("w%d", w), "accepted")
		if w == 0 {
			firstIDs = res.ids
		}
		if res.p99 > worst {
			worst = res.p99
		}
		if got := inj.total(); got != (w+1)*n {
			t.Fatalf("%s: injections=%d want %d (no loss)", label, got, (w+1)*n)
		}
		var counted int
		if err := d.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM webhook_delivery`).Scan(&counted); err != nil {
			t.Fatalf("count deliveries: %v", err)
		}
		if counted != (w+1)*n {
			t.Fatalf("%s: persisted deliveries=%d want %d", label, counted, (w+1)*n)
		}
		if len(res.ids) != n {
			t.Fatalf("%s: unique delivery ids=%d want %d", label, len(res.ids), n)
		}
	}

	t.Logf("W4 sample: worst-of-%d p99=%v (informational; wall-clock is not a gate)", waves, worst)
	if raceDetectorEnabled {
		t.Logf("race detector enabled; latency sample is informational only")
	} else if os.Getenv("ACP_TEST_PERF") == "1" && worst >= 100*time.Millisecond {
		t.Fatalf("W4 (ACP_TEST_PERF=1): worst p99=%v exceeds the 100ms design target", worst)
	}

	// Same-key wave: replay wave 0's keys concurrently. Exactly one of each key
	// must resolve to the original delivery and nothing new is injected.
	beforeInjections := inj.total()
	dup := runWave("same-key wave", "w0", "duplicate")
	for i := 0; i < n; i++ {
		if dup.ids[i] == "" {
			t.Fatalf("duplicate %d missing delivery id", i)
		}
		if dup.ids[i] != firstIDs[i] {
			t.Fatalf("duplicate %d returned delivery_id=%q want %q", i, dup.ids[i], firstIDs[i])
		}
	}
	if got := inj.total(); got != beforeInjections {
		t.Fatalf("same-key wave re-injected: total=%d want %d (dedup failed)", got, beforeInjections)
	}
	if got := inj.maxPerKey(); got != 1 {
		t.Fatalf("an idempotency key was injected %d times, want 1", got)
	}
}

// blockingInjector blocks inside Prompt until release is closed, recording how
// many injections started and completed. It proves the 202 request path returns
// without waiting for injection completion (semantic evidence, not wall clock).
type blockingInjector struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	calls   int
	done    int
}

func (b *blockingInjector) Prompt(ctx context.Context, _ string, _ ports.TurnInput) (ports.TurnID, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	b.once.Do(func() { close(b.started) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	b.mu.Lock()
	b.done++
	b.mu.Unlock()
	return "turn_blocked", nil
}

func (b *blockingInjector) counts() (calls, done int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls, b.done
}

// TestA2_4_AcceptedPathDoesNotWaitForInjection proves semantically that the 202
// path never waits for injection: the request returns 202 while Prompt is still
// blocked, then after release the accounting reconciles
// (1 request == 1 persisted delivery == 1 completed injection).
func TestA2_4_AcceptedPathDoesNotWaitForInjection(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	d := openDB(t)
	inj := &blockingInjector{started: make(chan struct{}), release: make(chan struct{})}
	ing := newIngress(t, d, inj, nil, now)
	_, key := createEndpoint(t, ing, "s3cr3t", 1<<20)
	insertWebhookTrigger(t, d, "ci", key, "POST", "run {{payload.seq}}",
		`[{"path":"$.action","equals":"completed"}]`)

	body := []byte(`{"action":"completed","seq":0}`)
	type hookResult struct {
		code int
		res  map[string]any
		err  error
	}
	done := make(chan hookResult, 1)
	go func() {
		code, res, err := ing.ReceiveHook(context.Background(), key,
			signedDedupRequest(key, "s3cr3t", "block-0", now, body))
		done <- hookResult{code, res, err}
	}()

	var got hookResult
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("ReceiveHook never returned 202 while injection was blocked: the request path waits on injection")
	}
	if got.err != nil || got.code != http.StatusAccepted {
		t.Fatalf("ReceiveHook code=%d err=%v want 202", got.code, got.err)
	}
	select {
	case <-inj.started:
	case <-time.After(10 * time.Second):
		t.Fatal("injection never started after the 202 response")
	}
	if calls, completed := inj.counts(); calls != 1 || completed != 0 {
		t.Fatalf("while blocked: calls=%d completed=%d want calls=1 completed=0 (202 must not wait for injection)", calls, completed)
	}
	close(inj.release)
	waitIdle(t, ing)
	calls, completed := inj.counts()
	var deliveries int
	if err := d.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM webhook_delivery`).Scan(&deliveries); err != nil {
		t.Fatalf("count deliveries: %v", err)
	}
	if deliveries != 1 || calls != 1 || completed != 1 {
		t.Fatalf("accounting mismatch: requests=1 deliveries=%d injections=%d completed=%d (want 1/1/1)", deliveries, calls, completed)
	}
}
