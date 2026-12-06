package webhookmatcher

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"acpprod/internal/platform/db"
	"acpprod/internal/platform/secretref"
	"acpprod/internal/ports"
)

// Injector enqueues a turn into a resident session. The supervisor satisfies it.
type Injector interface {
	Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error)
}

// Options configures ingress verification and side effects.
type Options struct {
	Now          func() time.Time
	Window       time.Duration // timestamp validity window, default 5m
	MaxBodyBytes int64         // default body cap, default 256 KiB
	// SecretGrace bounds how long a rotated-out secret is still accepted (W8).
	// Zero uses each endpoint's dedup_window_seconds.
	SecretGrace time.Duration
	Events      ports.EventLog
	Secrets     ports.SecretResolver
	Injector    Injector
}

func (o *Options) defaults() {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Window <= 0 {
		o.Window = 5 * time.Minute
	}
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 256 * 1024
	}
}

// Tunables for the write batching / async dispatch split (webhook-matcher.md §6:
// the request path persists one delivery row and returns 202; matching and
// injection happen off the request path).
const (
	ingressBatchMax    = 256
	ingressBatchWindow = time.Millisecond
	ingressQueueDepth  = 4096
	dispatchQueueDepth = ingressQueueDepth * 2
)

// pendingIngest is one request waiting for its delivery row to be committed.
type pendingIngest struct {
	ctx      context.Context
	endpoint string
	method   string
	path     string
	headers  http.Header
	body     []byte
	now      time.Time
	reply    chan ingestReply
}

type ingestReply struct {
	code int
	out  map[string]any
	err  error
}

// dispatchJob is a committed delivery (or duplicate) whose match/inject side
// effects run off the request path (W4). Keeping it a value type means the
// bounded queue never retains caller request state.
type dispatchJob struct {
	op         string // "accepted" | "duplicate"
	ep         endpointRow
	deliveryID string
	method     string
	body       []byte
}

// Ingress owns webhook endpoint CRUD, signed ingest, delivery persistence and
// replay. It implements ports.WebhookMatcher and the access-plane service seams.
type Ingress struct {
	db  *db.DB
	opt Options

	replayMu sync.Mutex

	rateMu  sync.Mutex
	buckets map[string]*bucket

	// writeQ carries requests to the single writer goroutine that commits
	// deliveries in batches (one transaction per batch, W4).
	writeQ chan *pendingIngest

	closed    chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	pendingWrites   atomic.Int64
	pendingDispatch atomic.Int64
}

type bucket struct {
	start time.Time
	count int
}

var (
	_ ports.WebhookMatcher = (*Ingress)(nil)
	_ ports.WebhookIngress = (*Ingress)(nil)
)

// New builds an Ingress over the shared, already-migrated database and starts
// the single ingest worker.
func New(database *db.DB, opt Options) *Ingress {
	opt.defaults()
	ing := &Ingress{
		db:      database,
		opt:     opt,
		buckets: map[string]*bucket{},
		writeQ:  make(chan *pendingIngest, ingressQueueDepth),
		closed:  make(chan struct{}),
	}
	ing.wg.Add(1)
	go ing.run()
	return ing
}

// Close stops the ingest worker. It is idempotent.
func (ing *Ingress) Close() {
	ing.closeOnce.Do(func() { close(ing.closed) })
	ing.wg.Wait()
}

// WaitIdle blocks until every submitted delivery has been persisted and every
// queued match/inject job has finished. Tests and graceful shutdown use it.
func (ing *Ingress) WaitIdle(ctx context.Context) error {
	for {
		if ing.pendingWrites.Load() == 0 && ing.pendingDispatch.Load() == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Millisecond):
		}
	}
}

// --- endpoint CRUD ----------------------------------------------------------

type endpointRow struct {
	ID              string
	Key             string
	WorkspaceID     string
	EnvironmentID   string
	Name            string
	EndpointKey     string
	SecretRef       string
	SecretPrevRef   string
	SecretRotatedAt *time.Time
	SecretPrevUntil *time.Time
	AllowedMethods  string
	MaxBodyBytes    int64
	SignatureHeader string
	TimestampHeader string
	DedupWindow     int64
	RateLimit       string
	IPAllowlist     string
	Status          string
	Generation      int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const endpointColumns = `id, key, workspace_id, environment_id, name, endpoint_key,
	secret_ref, secret_prev_ref, secret_rotated_at, secret_prev_until, allowed_methods,
	max_body_bytes, signature_header, timestamp_header, dedup_window_seconds, rate_limit,
	ip_allowlist, status, generation, created_at, updated_at`

func scanEndpoint(sc interface{ Scan(...any) error }) (endpointRow, error) {
	var (
		e                                      endpointRow
		name, allowed, sigH, tsH, rl, ip, prev sql.NullString
		rotatedAt, prevUntil                   sql.NullString
		maxBody, dedup                         int64
		gen                                    int64
		created, updated                       string
	)
	if err := sc.Scan(&e.ID, &e.Key, &e.WorkspaceID, &e.EnvironmentID, &name,
		&e.EndpointKey, &e.SecretRef, &prev, &rotatedAt, &prevUntil, &allowed, &maxBody,
		&sigH, &tsH, &dedup, &rl, &ip, &e.Status, &gen, &created, &updated); err != nil {
		return endpointRow{}, err
	}
	e.SecretPrevRef = prev.String
	e.SecretRotatedAt = parseTimePtr(rotatedAt)
	e.SecretPrevUntil = parseTimePtr(prevUntil)
	e.Name = name.String
	e.AllowedMethods = allowed.String
	e.MaxBodyBytes = maxBody
	e.SignatureHeader = sigH.String
	e.TimestampHeader = tsH.String
	e.DedupWindow = dedup
	e.RateLimit = rl.String
	e.IPAllowlist = ip.String
	e.Generation = gen
	e.CreatedAt = parseTimeOrZero(created)
	e.UpdatedAt = parseTimeOrZero(updated)
	return e, nil
}

func (ing *Ingress) endpointByKey(ctx context.Context, key string) (endpointRow, error) {
	row := ing.db.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoint WHERE endpoint_key = ?`, key)
	e, err := scanEndpoint(row)
	if err == sql.ErrNoRows {
		return endpointRow{}, webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
	}
	return e, err
}

func (ing *Ingress) endpointByID(ctx context.Context, id string) (endpointRow, error) {
	row := ing.db.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoint WHERE id = ?`, id)
	e, err := scanEndpoint(row)
	if err == sql.ErrNoRows {
		return endpointRow{}, webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
	}
	return e, err
}

// CreateEndpoint stores a new endpoint with a random endpoint_key (W1).
func (ing *Ingress) CreateEndpoint(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	now := ing.opt.Now().UTC()
	id := newID("whe_")
	endpointKey := newID("whk_")
	name := str(body["name"])
	secretRef, err := secretRefFrom(body)
	if err != nil {
		return nil, err
	}
	if secretRef == "" {
		return nil, &ports.Error{Code: "validation_failed", Message: "secret_ref is required", HTTPStatus: 422, Pointers: []string{"/secret_ref"}}
	}
	methods := allowedMethods(body["allowed_methods"])
	maxBody := int64(ing.opt.MaxBodyBytes)
	if v, ok := num(body["max_body_bytes"]); ok && v > 0 {
		maxBody = int64(v)
	}
	status := "active"
	if s := str(body["status"]); s != "" {
		status = s
	}
	allowedJSON, _ := json.Marshal(methods)
	err = ing.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			INSERT INTO webhook_endpoint
			  (id, key, workspace_id, environment_id, name, endpoint_key, secret_ref,
			   secret_prev_ref, allowed_methods, max_body_bytes, signature_header,
			   timestamp_header, dedup_window_seconds, rate_limit, ip_allowlist, status,
			   generation, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, NULL, ?, 1, ?, ?)`,
			id, keyOr(body, id), env.WorkspaceID, env.EnvironmentID, nullable(name),
			endpointKey, secretRef, string(allowedJSON), maxBody,
			headerOr(body, "signature_header", "X-ACP-Signature"),
			headerOr(body, "timestamp_header", "X-ACP-Timestamp"),
			int64OrDefault(body["dedup_window_seconds"], 86400),
			nullable(str(body["rate_limit"])), status,
			now.Format(time.RFC3339), now.Format(time.RFC3339))
		return err
	})
	if err != nil {
		return nil, err
	}
	return ing.GetEndpoint(ctx, env, id)
}

func (ing *Ingress) GetEndpoint(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	e, err := ing.endpointByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if e.WorkspaceID != env.WorkspaceID || e.EnvironmentID != env.EnvironmentID {
		return nil, webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
	}
	return endpointProjection(e), nil
}

func (ing *Ingress) ListEndpoints(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	rows, err := ing.db.QueryContext(ctx,
		`SELECT `+endpointColumns+` FROM webhook_endpoint
		  WHERE workspace_id = ? AND environment_id = ?
		  ORDER BY created_at ASC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		e, err := scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, endpointProjection(e))
	}
	return out, rows.Err()
}

func (ing *Ingress) UpdateEndpoint(ctx context.Context, env ports.EnvScope, id string, body map[string]any) (map[string]any, error) {
	now := ing.opt.Now().UTC()
	// Validate a rotation before opening the transaction. An empty result means
	// the body carried no secret/secret_ref field (ordinary partial update).
	rotate, err := secretRefFrom(body)
	if err != nil {
		return nil, err
	}
	err = ing.immediate(ctx, func(conn *sql.Conn) error {
		row := conn.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoint WHERE id = ?`, id)
		e, err := scanEndpoint(row)
		if err == sql.ErrNoRows {
			return webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
		}
		if err != nil {
			return err
		}
		if e.WorkspaceID != env.WorkspaceID || e.EnvironmentID != env.EnvironmentID {
			return webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
		}
		if name := str(body["name"]); name != "" {
			e.Name = name
		}
		if v, ok := body["allowed_methods"]; ok {
			raw, _ := json.Marshal(allowedMethods(v))
			e.AllowedMethods = string(raw)
		}
		if v, ok := num(body["max_body_bytes"]); ok && v > 0 {
			e.MaxBodyBytes = int64(v)
		}
		if v := str(body["status"]); v != "" {
			e.Status = v
		}
		if v := str(body["rate_limit"]); v != "" {
			e.RateLimit = v
		}
		if v, ok := num(body["dedup_window_seconds"]); ok && v > 0 {
			e.DedupWindow = int64(v)
		}
		// W8: rotating the secret keeps the outgoing value readable for a grace
		// window so signed senders can switch without a hard 401.
		nextSecret := e.SecretRef
		if rotate != "" {
			nextSecret = rotate
		}
		if nextSecret != e.SecretRef {
			e.SecretPrevRef = e.SecretRef
			until := now.Add(ing.secretGrace(e))
			e.SecretRotatedAt = &now
			e.SecretPrevUntil = &until
			e.SecretRef = nextSecret
		}
		_, err = conn.ExecContext(ctx, `
			UPDATE webhook_endpoint
			   SET name = ?, allowed_methods = ?, max_body_bytes = ?, status = ?,
			       rate_limit = ?, dedup_window_seconds = ?, secret_ref = ?,
			       secret_prev_ref = ?, secret_rotated_at = ?, secret_prev_until = ?,
			       generation = generation + 1, updated_at = ?
			 WHERE id = ?`,
			nullable(e.Name), e.AllowedMethods, e.MaxBodyBytes, e.Status,
			nullable(e.RateLimit), e.DedupWindow, e.SecretRef,
			nullable(e.SecretPrevRef), nullableTime(e.SecretRotatedAt),
			nullableTime(e.SecretPrevUntil), now.Format(time.RFC3339), id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ing.GetEndpoint(ctx, env, id)
}

func (ing *Ingress) DeleteEndpoint(ctx context.Context, env ports.EnvScope, id string) error {
	return ing.immediate(ctx, func(conn *sql.Conn) error {
		e, err := func() (endpointRow, error) {
			row := conn.QueryRowContext(ctx, `SELECT `+endpointColumns+` FROM webhook_endpoint WHERE id = ?`, id)
			return scanEndpoint(row)
		}()
		if err == sql.ErrNoRows {
			return webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
		}
		if err != nil {
			return err
		}
		if e.WorkspaceID != env.WorkspaceID || e.EnvironmentID != env.EnvironmentID {
			return webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM webhook_delivery WHERE endpoint_id = ?`, id); err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx, `DELETE FROM webhook_endpoint WHERE id = ?`, id)
		return err
	})
}

func endpointProjection(e endpointRow) map[string]any {
	methods := []string{"POST"}
	if e.AllowedMethods != "" {
		_ = json.Unmarshal([]byte(e.AllowedMethods), &methods)
	}
	out := map[string]any{
		"id":               e.ID,
		"key":              e.Key,
		"name":             e.Name,
		"endpoint_key":     e.EndpointKey,
		"url":              "/hooks/" + e.EndpointKey,
		"allowed_methods":  methods,
		"max_body_bytes":   e.MaxBodyBytes,
		"signature_header": e.SignatureHeader,
		"timestamp_header": e.TimestampHeader,
		"status":           e.Status,
		"generation":       e.Generation,
		"created_at":       e.CreatedAt.Format(time.RFC3339),
		"updated_at":       e.UpdatedAt.Format(time.RFC3339),
	}
	return out
}

// --- ingest -----------------------------------------------------------------

type storedRequest struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	BodyB64 string            `json:"body_b64"`
}

// maxIngressRead bounds the bytes the net/http adapter reads before the
// endpoint-specific cap is applied, so a hostile request cannot exhaust memory.
const maxIngressRead = 8 << 20

// ReceiveHook is the net/http adapter over Ingest (used by the access plane and
// tests); it reads the body and delegates to the shared pipeline.
func (ing *Ingress) ReceiveHook(ctx context.Context, endpointKey string, r *http.Request) (int, map[string]any, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxIngressRead))
	if err != nil {
		return 0, nil, webhookErr("invalid_request", "read body failed", 400)
	}
	return ing.ingest(ctx, endpointKey, r.Method, r.URL.Path, r.Header, body)
}

// Ingest implements ports.WebhookIngress for an already-read request. The
// pipeline order is fixed: method/rate limit -> body cap -> timestamp window ->
// HMAC -> dedup -> persist -> match -> inject -> 202 (webhook-matcher.md §4).
func (ing *Ingress) Ingest(ctx context.Context, endpointKey string, req ports.IngressRequest) (ports.IngressResult, error) {
	code, out, err := ing.ingest(ctx, endpointKey, req.Method, req.Path, http.Header(req.Headers), req.Body)
	if err != nil {
		return ports.IngressResult{}, err
	}
	res := ports.IngressResult{HTTPStatus: code}
	if id, ok := out["delivery_id"].(string); ok {
		res.DeliveryID = id
	}
	if st, ok := out["status"].(string); ok {
		res.Status = st
	}
	return res, nil
}

// Replay implements ports.WebhookIngress.Replay (environment-wide lookup).
func (ing *Ingress) Replay(ctx context.Context, deliveryID string) (ports.IngressResult, error) {
	out, err := ing.replayDelivery(ctx, deliveryID, nil, "api")
	if err != nil {
		return ports.IngressResult{}, err
	}
	res := ports.IngressResult{HTTPStatus: http.StatusAccepted}
	if st, ok := out["status"].(string); ok {
		res.Status = st
	}
	res.DeliveryID = deliveryID
	return res, nil
}

// ingest is the minimal request path: it hands the request to the single writer
// goroutine and waits for the delivery row to be committed. Signature checks,
// matching, injection and status transitions never run here (W4).
func (ing *Ingress) ingest(ctx context.Context, endpointKey, method, path string, hdr http.Header, body []byte) (int, map[string]any, error) {
	p := &pendingIngest{
		ctx:      ctx,
		endpoint: endpointKey,
		method:   method,
		path:     path,
		headers:  hdr,
		body:     body,
		now:      ing.opt.Now().UTC(),
		reply:    make(chan ingestReply, 1),
	}
	ing.pendingWrites.Add(1)
	select {
	case ing.writeQ <- p:
	case <-ctx.Done():
		ing.pendingWrites.Add(-1)
		return 0, nil, ctx.Err()
	case <-ing.closed:
		ing.pendingWrites.Add(-1)
		return 0, nil, webhookErr("service_unavailable", "webhook ingress is closed", 503)
	}
	select {
	case r := <-p.reply:
		return r.code, r.out, r.err
	case <-ctx.Done():
		// The worker still commits the row (durability wins); the buffered reply is
		// discarded. Surface the caller's cancellation.
		return 0, nil, ctx.Err()
	}
}

// run is the single ingest worker. It gives delivery writes strict priority over
// match/inject work so a burst of hooks is persisted with one transaction per
// batch before any background side effect touches the single SQLite writer.
func (ing *Ingress) run() {
	defer ing.wg.Done()
	var jobs []dispatchJob
	for {
		// Strict write priority: process a queued write if one is available,
		// otherwise service one background job or block for work.
		var batch []*pendingIngest
		select {
		case <-ing.closed:
			return
		case p := <-ing.writeQ:
			batch = append(batch, p)
		default:
			if len(jobs) > 0 {
				ing.handleJob(jobs[0])
				jobs = jobs[1:]
				continue
			}
			select {
			case <-ing.closed:
				return
			case p := <-ing.writeQ:
				batch = append(batch, p)
			}
		}

		timer := time.NewTimer(ingressBatchWindow)
	collect:
		for len(batch) < ingressBatchMax {
			select {
			case p := <-ing.writeQ:
				batch = append(batch, p)
			case <-timer.C:
				break collect
			case <-ing.closed:
				break collect
			}
		}
		timer.Stop()

		jobs = append(jobs, ing.processBatch(batch)...)
	}
}

// validPending is a request that passed verification and is ready to persist.
type validPending struct {
	p       *pendingIngest
	ep      endpointRow
	dedup   string
	reqJSON string
}

// processBatch verifies a whole batch and commits every new delivery in one
// transaction. Duplicate keys resolve to the original delivery id via the
// UNIQUE(endpoint_id, dedup_key) constraint, so concurrent same-key requests in
// one batch and across batches both converge on exactly one accepted row.
func (ing *Ingress) processBatch(batch []*pendingIngest) []dispatchJob {
	if len(batch) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	endpoints, err := ing.resolveEndpoints(ctx, batch)
	if err != nil {
		for _, p := range batch {
			ing.reply(p, ingestReply{err: err})
		}
		return nil
	}

	valid := make([]validPending, 0, len(batch))
	for _, p := range batch {
		ep, ok := endpoints[p.endpoint]
		if !ok || ep.Status != "active" {
			ing.reply(p, ingestReply{err: webhookErr("webhook_endpoint_not_found", "endpoint not found", 404)})
			continue
		}
		if !methodAllowed(ep, p.method) {
			ing.reply(p, ingestReply{err: webhookErr("method_not_allowed", "method not allowed", 405)})
			continue
		}
		if !ing.rateAllow(ep, p.now) {
			ing.reply(p, ingestReply{err: webhookErr("rate_limited", "too many requests", 429)})
			continue
		}
		maxBody := ep.MaxBodyBytes
		if maxBody <= 0 {
			maxBody = ing.opt.MaxBodyBytes
		}
		if int64(len(p.body)) > maxBody {
			ing.reply(p, ingestReply{err: webhookErr("payload_too_large", "body exceeds limit", 413)})
			continue
		}
		tsRaw := p.headers.Get(ep.TimestampHeader)
		ts, ok := parseTimestamp(tsRaw)
		if !ok || absDuration(p.now.Sub(ts)) > ing.opt.Window {
			ing.reply(p, ingestReply{err: webhookErr("timestamp_out_of_window", "timestamp missing or out of window", 401)})
			continue
		}
		sigHeader := p.headers.Get(ep.SignatureHeader)
		if !ing.verifyAnySecret(ctx, ep, tsRaw, p.body, sigHeader) {
			ing.reply(p, ingestReply{err: webhookErr("invalid_signature", "signature verification failed", 401)})
			continue
		}
		dedup := dedupKey(p.headers.Get("X-ACP-Dedup-Key"), sigHeader, tsRaw)
		req := storedRequest{
			Method: p.method,
			Path:   p.path,
			Headers: map[string]string{
				ep.SignatureHeader: sigHeader,
				ep.TimestampHeader: tsRaw,
			},
			BodyB64: base64.StdEncoding.EncodeToString(p.body),
		}
		reqRaw, _ := json.Marshal(req)
		valid = append(valid, validPending{p: p, ep: ep, dedup: dedup, reqJSON: string(reqRaw)})
	}
	if len(valid) == 0 {
		return nil
	}

	type outcome struct {
		deliveryID string
		duplicate  bool
	}
	outcomes := make([]outcome, len(valid))
	txErr := ing.immediate(ctx, func(conn *sql.Conn) error {
		for i, v := range valid {
			id := newID("whd_")
			res, err := conn.ExecContext(ctx, `
				INSERT INTO webhook_delivery
				  (id, endpoint_id, workspace_id, environment_id, status, dedup_key,
				   request, signature_ok, matched_triggers, received_at)
				VALUES (?, ?, ?, ?, 'received', ?, ?, 1, NULL, ?)
				ON CONFLICT(endpoint_id, dedup_key) DO NOTHING`,
				id, v.ep.ID, v.ep.WorkspaceID, v.ep.EnvironmentID, v.dedup,
				v.reqJSON, v.p.now.Format(time.RFC3339))
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 1 {
				outcomes[i] = outcome{deliveryID: id}
				continue
			}
			// The key already exists: return the original delivery id (W3).
			var existing string
			if err := conn.QueryRowContext(ctx,
				`SELECT id FROM webhook_delivery WHERE endpoint_id = ? AND dedup_key = ?`,
				v.ep.ID, v.dedup).Scan(&existing); err != nil {
				return err
			}
			outcomes[i] = outcome{deliveryID: existing, duplicate: true}
		}
		return nil
	})
	if txErr != nil {
		for _, v := range valid {
			ing.reply(v.p, ingestReply{err: txErr})
		}
		return nil
	}

	jobs := make([]dispatchJob, 0, len(valid))
	for i, v := range valid {
		o := outcomes[i]
		if o.duplicate {
			// Count the background job before unblocking the caller so WaitIdle
			// never observes a transient idle state.
			ing.pendingDispatch.Add(1)
			ing.reply(v.p, ingestReply{code: http.StatusAccepted, out: map[string]any{
				"delivery_id": o.deliveryID, "status": "duplicate",
			}})
			jobs = append(jobs, dispatchJob{op: "duplicate", ep: v.ep, deliveryID: o.deliveryID})
			continue
		}
		ing.pendingDispatch.Add(1)
		ing.reply(v.p, ingestReply{code: http.StatusAccepted, out: map[string]any{
			"delivery_id": o.deliveryID, "status": "accepted",
		}})
		jobs = append(jobs, dispatchJob{op: "accepted", ep: v.ep, deliveryID: o.deliveryID,
			method: v.p.method, body: v.p.body})
	}
	return jobs
}

// resolveEndpoints reads every distinct endpoint for a batch in one query.
func (ing *Ingress) resolveEndpoints(ctx context.Context, batch []*pendingIngest) (map[string]endpointRow, error) {
	seen := make(map[string]bool, len(batch))
	keys := make([]string, 0, len(batch))
	for _, p := range batch {
		if !seen[p.endpoint] {
			seen[p.endpoint] = true
			keys = append(keys, p.endpoint)
		}
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",")
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := ing.db.QueryContext(ctx,
		`SELECT `+endpointColumns+` FROM webhook_endpoint WHERE endpoint_key IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]endpointRow, len(keys))
	for rows.Next() {
		e, err := scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out[e.EndpointKey] = e
	}
	return out, rows.Err()
}

func (ing *Ingress) reply(p *pendingIngest, r ingestReply) {
	p.reply <- r
	ing.pendingWrites.Add(-1)
}

// handleJob runs one committed delivery's match/inject side effects off the
// request path.
func (ing *Ingress) handleJob(job dispatchJob) {
	defer ing.pendingDispatch.Add(-1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if job.op == "duplicate" {
		ing.emit(ctx, job.ep.WorkspaceID, job.ep.EnvironmentID, "webhook.duplicate",
			map[string]any{"delivery_id": job.deliveryID, "original_delivery_id": job.deliveryID})
		return
	}
	ing.emit(ctx, job.ep.WorkspaceID, job.ep.EnvironmentID, "webhook.received",
		map[string]any{"endpoint_id": job.ep.ID, "delivery_id": job.deliveryID, "method": job.method})
	ing.emit(ctx, job.ep.WorkspaceID, job.ep.EnvironmentID, "webhook.verified",
		map[string]any{"delivery_id": job.deliveryID})
	_, _, _ = ing.dispatch(ctx, job.ep, job.deliveryID, job.method, job.body, "webhook_delivery")
}

// dispatch matches the delivery and injects one turn per matched trigger. It
// never drives the agent itself: the injector only enqueues a turn.
func (ing *Ingress) dispatch(ctx context.Context, ep endpointRow, deliveryID, method string, body []byte, idemPrefix string) (int, map[string]any, error) {
	env := ports.EnvScope{WorkspaceID: ep.WorkspaceID, EnvironmentID: ep.EnvironmentID}
	var payload any
	_ = json.Unmarshal(body, &payload)
	triggers, err := ing.matchTriggers(ctx, env, ep, method, payload)
	if err != nil {
		return 0, nil, err
	}
	if len(triggers) == 0 {
		_ = ing.setDeliveryStatus(ctx, deliveryID, "no_match", nil, "")
		ing.emit(ctx, ep.WorkspaceID, ep.EnvironmentID, "webhook.no_match",
			map[string]any{"delivery_id": deliveryID})
		return http.StatusAccepted, map[string]any{"delivery_id": deliveryID, "status": "no_match"}, nil
	}
	ids := make([]string, 0, len(triggers))
	for _, t := range triggers {
		ids = append(ids, t.ID)
	}
	_ = ing.setDeliveryStatus(ctx, deliveryID, "matched", ids, "")
	ing.emit(ctx, ep.WorkspaceID, ep.EnvironmentID, "webhook.matched",
		map[string]any{"delivery_id": deliveryID, "trigger_ids": ids})

	payloadMap, _ := payload.(map[string]any)
	// Record "injected" before enqueueing so a reader that observes turn.queued
	// also observes the terminal delivery status. Failures downgrade to matched.
	_ = ing.setDeliveryStatus(ctx, deliveryID, "injected", ids, "")
	var injectErr string
	for _, t := range triggers {
		if _, err := ing.injectTrigger(ctx, t, deliveryID, method, payloadMap, idemPrefix); err != nil {
			injectErr = codeOf(err)
			ing.emit(ctx, ep.WorkspaceID, ep.EnvironmentID, "trigger.run_failed",
				map[string]any{"trigger_id": t.ID, "delivery_id": deliveryID, "code": injectErr})
		}
	}
	if injectErr != "" {
		_ = ing.setDeliveryStatus(ctx, deliveryID, "matched", ids, injectErr)
	}
	return http.StatusAccepted, map[string]any{
		"delivery_id":      deliveryID,
		"status":           "accepted",
		"matched_triggers": ids,
	}, nil
}

func (ing *Ingress) injectTrigger(ctx context.Context, t webhookTrigger, deliveryID, method string, payload map[string]any, idemPrefix string) (ports.TurnID, error) {
	if ing.opt.Injector == nil {
		return "", webhookErr("webhook_ingress_unavailable", "no injector wired", 503)
	}
	var target struct {
		Kind    string `json:"kind"`
		Session string `json:"session"`
	}
	if t.Target != "" {
		_ = json.Unmarshal([]byte(t.Target), &target)
	}
	if target.Kind == "ephemeral" {
		return "", webhookErr("ephemeral_unsupported", "ephemeral webhook targets require session provisioning", 501)
	}
	if target.Session == "" {
		return "", webhookErr("target_session_required", "webhook trigger target.session is required", 422)
	}
	text := renderWebhookEnvelope(t, deliveryID, method, payload)
	idem := idemPrefix + ":" + deliveryID + ":" + t.ID
	return ing.opt.Injector.Prompt(ctx, target.Session, ports.TurnInput{
		Text:           text,
		Source:         "webhook",
		IdempotencyKey: idem,
		TraceID:        deliveryID,
	})
}

// --- replay -----------------------------------------------------------------

// ReplayDelivery re-runs matching and injection for an existing delivery
// without re-verifying the signature (W7).
func (ing *Ingress) ReplayDelivery(ctx context.Context, env ports.EnvScope, deliveryID, by string) (map[string]any, error) {
	return ing.replayDelivery(ctx, deliveryID, &env, by)
}

// replayDelivery replays a stored delivery. env nil means environment-wide
// (the ports.WebhookIngress.Replay form); env non-nil enforces scoping.
func (ing *Ingress) replayDelivery(ctx context.Context, deliveryID string, env *ports.EnvScope, by string) (map[string]any, error) {
	ing.replayMu.Lock()
	defer ing.replayMu.Unlock()

	var ep endpointRow
	var req storedRequest
	err := func() error {
		query := `SELECT endpoint_id, request FROM webhook_delivery WHERE id = ?`
		args := []any{deliveryID}
		if env != nil {
			query += ` AND workspace_id = ? AND environment_id = ?`
			args = append(args, env.WorkspaceID, env.EnvironmentID)
		}
		var requestRaw sql.NullString
		var epID string
		err := ing.db.QueryRowContext(ctx, query, args...).Scan(&epID, &requestRaw)
		if err == sql.ErrNoRows {
			return webhookErr("webhook_delivery_not_found", "delivery not found", 404)
		}
		if err != nil {
			return err
		}
		ep, err = ing.endpointByID(ctx, epID)
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(requestRaw.String), &req)
	}()
	if err != nil {
		return nil, err
	}
	body, err := base64.StdEncoding.DecodeString(req.BodyB64)
	if err != nil {
		return nil, err
	}
	if _, out, err := ing.dispatch(ctx, ep, deliveryID, req.Method, body, "webhook_replay"); err != nil {
		return nil, err
	} else {
		ing.emit(ctx, ep.WorkspaceID, ep.EnvironmentID, "webhook.replay",
			map[string]any{"delivery_id": deliveryID, "by": by})
		return out, nil
	}
}

// ListDeliveries returns delivery projections for the env.
func (ing *Ingress) ListDeliveries(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := ing.db.QueryContext(ctx, `
		SELECT id, endpoint_id, status, dedup_key, matched_triggers, error, received_at
		  FROM webhook_delivery
		 WHERE workspace_id = ? AND environment_id = ?
		 ORDER BY received_at DESC LIMIT ?`,
		env.WorkspaceID, env.EnvironmentID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, epID, status, dedup, received string
			matched, errStr                   sql.NullString
		)
		if err := rows.Scan(&id, &epID, &status, &dedup, &matched, &errStr, &received); err != nil {
			return nil, err
		}
		out = append(out, deliveryProjection(id, epID, status, dedup, matched.String, errStr.String, received))
	}
	return out, rows.Err()
}

func (ing *Ingress) setDeliveryStatus(ctx context.Context, deliveryID, status string, triggers []string, errStr string) error {
	var matched any
	if triggers != nil {
		raw, _ := json.Marshal(triggers)
		matched = string(raw)
	}
	return ing.immediate(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `
			UPDATE webhook_delivery
			   SET status = ?, matched_triggers = COALESCE(?, matched_triggers), error = ?
			 WHERE id = ?`,
			status, matched, nullable(errStr), deliveryID)
		return err
	})
}

func deliveryProjection(id, epID, status, dedup, matched, errStr, received string) map[string]any {
	var trigs []string
	if matched != "" {
		_ = json.Unmarshal([]byte(matched), &trigs)
	}
	return map[string]any{
		"delivery_id":      id,
		"endpoint_id":      epID,
		"status":           status,
		"dedup_key":        dedup,
		"matched_triggers": trigs,
		"error":            errStr,
		"received_at":      received,
	}
}

// --- helpers ----------------------------------------------------------------

// verifyAnySecret accepts the current secret, plus the previous secret while it
// is inside the rotation grace window (W8). After the window only the new secret
// verifies.
func (ing *Ingress) verifyAnySecret(ctx context.Context, ep endpointRow, ts string, body []byte, sig string) bool {
	if ing.verifyWith(ctx, ep.SecretRef, ts, body, sig) {
		return true
	}
	if ep.SecretPrevRef != "" && ep.SecretPrevUntil != nil && !ing.opt.Now().UTC().After(*ep.SecretPrevUntil) {
		return ing.verifyWith(ctx, ep.SecretPrevRef, ts, body, sig)
	}
	return false
}

// secretGrace resolves the dual-read window for an endpoint: the explicit option
// wins, otherwise the endpoint's dedup_window_seconds, otherwise one hour.
func (ing *Ingress) secretGrace(ep endpointRow) time.Duration {
	if ing.opt.SecretGrace > 0 {
		return ing.opt.SecretGrace
	}
	if ep.DedupWindow > 0 {
		return time.Duration(ep.DedupWindow) * time.Second
	}
	return time.Hour
}

func (ing *Ingress) verifyWith(ctx context.Context, ref, ts string, body []byte, sig string) bool {
	secret, err := ing.secret(ctx, ref)
	if err != nil {
		return false
	}
	return verifyHMAC(secret, ts, body, sig)
}

func (ing *Ingress) secret(ctx context.Context, ref string) ([]byte, error) {
	if ing.opt.Secrets != nil {
		s, err := ing.opt.Secrets.Resolve(ctx, ref)
		if err != nil {
			return nil, err
		}
		return s.Value, nil
	}
	return resolveSecretValue(ref)
}

func (ing *Ingress) rateAllow(ep endpointRow, now time.Time) bool {
	limit, window, ok := parseRateLimit(ep.RateLimit)
	if !ok || limit <= 0 {
		return true
	}
	ing.rateMu.Lock()
	defer ing.rateMu.Unlock()
	b := ing.buckets[ep.ID]
	if b == nil || now.Sub(b.start) >= window {
		ing.buckets[ep.ID] = &bucket{start: now, count: 1}
		return true
	}
	if b.count >= limit {
		return false
	}
	b.count++
	return true
}

func parseRateLimit(raw string) (int, time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, 0, false
	}
	parts := strings.SplitN(raw, "/", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || n <= 0 {
		return 0, 0, false
	}
	switch strings.TrimSpace(parts[1]) {
	case "s", "sec", "second":
		return n, time.Second, true
	case "m", "min", "minute":
		return n, time.Minute, true
	case "h", "hr", "hour":
		return n, time.Hour, true
	}
	if secs, err := strconv.Atoi(strings.TrimSuffix(parts[1], "s")); err == nil && secs > 0 {
		return n, time.Duration(secs) * time.Second, true
	}
	return 0, 0, false
}

func methodAllowed(ep endpointRow, method string) bool {
	if ep.AllowedMethods == "" {
		return method == http.MethodPost
	}
	var allowed []string
	if err := json.Unmarshal([]byte(ep.AllowedMethods), &allowed); err != nil || len(allowed) == 0 {
		return method == http.MethodPost
	}
	for _, m := range allowed {
		if strings.EqualFold(m, method) {
			return true
		}
	}
	return false
}

func allowedMethods(v any) []string {
	switch m := v.(type) {
	case []any:
		out := make([]string, 0, len(m))
		for _, raw := range m {
			if s := str(raw); s != "" {
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	case []string:
		if len(m) > 0 {
			return m
		}
	}
	return []string{"POST"}
}

// secretRefFrom validates and normalizes the secret fields of a webhook
// endpoint create/update body. secret_ref wins over secret; a secret value is
// stored as a literal: reference. It returns "" with no error when neither
// field is present, so updates can use it for optional rotation. An explicit
// but empty/invalid value is always a validation failure, never a silent
// fallback.
func secretRefFrom(body map[string]any) (string, error) {
	if _, ok := body["secret_ref"]; ok {
		ref := str(body["secret_ref"])
		if err := secretref.Validate(ref); err != nil {
			return "", invalidSecretRef("/secret_ref")
		}
		return ref, nil
	}
	if _, ok := body["secret"]; ok {
		ref := "literal:" + str(body["secret"])
		if err := secretref.Validate(ref); err != nil {
			return "", invalidSecretRef("/secret")
		}
		return ref, nil
	}
	return "", nil
}

// invalidSecretRef is the single 422 for a bad reference. Its message is fixed
// so a secret value can never be reflected back to the caller.
func invalidSecretRef(pointer string) *ports.Error {
	return &ports.Error{
		Code:       "validation_failed",
		Message:    "secret reference must be a set, non-empty env:, file:, inline: or literal: reference",
		HTTPStatus: 422,
		Pointers:   []string{pointer},
	}
}

func headerOr(body map[string]any, key, def string) string {
	if v := str(body[key]); v != "" {
		return v
	}
	return def
}

func keyOr(body map[string]any, def string) string {
	if v := str(body["key"]); v != "" {
		return v
	}
	return def
}

func int64OrDefault(v any, def int64) int64 {
	if n, ok := num(v); ok && n > 0 {
		return int64(n)
	}
	return def
}

var webhookTemplateVar = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.\[\]-]+)\s*\}\}`)

// renderWebhookEnvelope builds the injected turn text with the source, delivery
// metadata and payload (05 §2.5).
func renderWebhookEnvelope(t webhookTrigger, deliveryID, method string, payload map[string]any) string {
	body := webhookTemplateVar.ReplaceAllStringFunc(t.PromptTemplate, func(match string) string {
		name := strings.TrimSpace(match[2 : len(match)-2])
		switch {
		case name == "trigger.name":
			return t.Name
		case name == "trigger.id":
			return t.ID
		case name == "delivery.id":
			return deliveryID
		case strings.HasPrefix(name, "payload."):
			if v, ok := lookupPath(payload, strings.TrimPrefix(name, "payload.")); ok {
				return fmt.Sprint(v)
			}
		}
		return match
	})
	label := t.Name
	if label == "" {
		label = t.Key
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[%s]\n", time.Now().UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "[TRIGGER: webhook/%s]\n", label)
	fmt.Fprintf(&b, "Task: %s\n", body)
	if payload != nil && (t.PayloadMode == "json_block" || t.PayloadMode == "raw" || t.PayloadMode == "") {
		meta := map[string]any{"delivery_id": deliveryID, "method": method}
		for k, v := range payload {
			meta[k] = v
		}
		if raw, err := json.Marshal(meta); err == nil {
			b.WriteString("\n")
			b.Write(raw)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func lookupPath(root map[string]any, path string) (any, bool) {
	var cur any = root
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[seg]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

func (ing *Ingress) emit(ctx context.Context, ws, env, typ string, data map[string]any) {
	if ing.opt.Events == nil || ws == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, _ = ing.opt.Events.Append(cctx, []ports.Event{{WorkspaceID: ws, EnvironmentID: env, Type: typ, Data: data}})
}

func (ing *Ingress) immediate(ctx context.Context, fn func(conn *sql.Conn) error) error {
	conn, err := ing.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	if err := fn(conn); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		_, _ = conn.ExecContext(ctx, "ROLLBACK")
		return err
	}
	return nil
}

func webhookErr(code, msg string, status int) error {
	return &ports.Error{Code: code, Message: msg, HTTPStatus: status}
}

func codeOf(err error) string {
	if pe, ok := err.(*ports.Error); ok && pe.Code != "" {
		return pe.Code
	}
	return "webhook_inject_failed"
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func parseTimeOrZero(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t
	}
	return time.Time{}
}

func parseTimePtr(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, v.String); err == nil {
		u := t.UTC()
		return &u
	}
	return nil
}

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func num(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func newID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("webhookmatcher: entropy source failed: " + err.Error())
	}
	return prefix + hex.EncodeToString(b[:])
}
