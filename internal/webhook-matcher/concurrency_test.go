package webhookmatcher

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
// W4 latency: each wave records p99 of the 202 path. The worst of the five
// normal-mode samples must stay under the 100ms design target. Under -race the
// instrumentation dominates wall-clock time, so only correctness is asserted.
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

	t.Logf("W4 sample: worst-of-%d p99=%v", waves, worst)
	if raceDetectorEnabled {
		t.Logf("race detector enabled; latency bound not asserted")
	} else if worst >= 100*time.Millisecond {
		t.Fatalf("W4: worst p99=%v exceeds the 100ms design target", worst)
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
