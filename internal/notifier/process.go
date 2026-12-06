package notifier

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"acpprod/internal/ports"
)

// The process form is an external notifier speaking newline-delimited
// JSON-RPC 2.0 over stdio (docs/05-mechanisms.md §5.12.2, protocol
// acp-sentinel-notifier/1). The host sends `send` / `health` / `stop`
// requests; the child may push `reply` notifications at any time.
//
// The process is a transport, not a decision maker (invariants K1/K2/K4): it
// sees only the bounded NotificationEnvelope and the opaque reply token, and an
// inbound reply is handed to the Kernel's ReplySink without interpretation.
// This file deliberately depends on nothing but the standard library and
// internal/ports so the notifier stays a leaf module.
const (
	processProtocol = "acp-sentinel-notifier/1"
	// processMaxLine bounds one NDJSON frame so a broken child cannot exhaust
	// host memory.
	processMaxLine = 1 << 20

	defaultProcessSendTimeout   = 5 * time.Second
	defaultProcessStopTimeout   = 3 * time.Second
	defaultProcessHealthTimeout = 5 * time.Second
	processReplySinkTimeout     = 10 * time.Second
)

// ProcessOptions configures a process-form notifier.
type ProcessOptions struct {
	// ReplySink receives an inbound human reply. The process notifier only
	// forwards it; token -> escalation resolution belongs to the Kernel.
	ReplySink ports.ReplySink
	// OnCrash is called once when the child exits without Stop being requested
	// (for example to mark the plugin row failed). It must not block.
	OnCrash func(err error)
	// Timeouts override the bounded defaults in tests; zero keeps the default.
	SendTimeout   time.Duration
	StopTimeout   time.Duration
	HealthTimeout time.Duration
	// HelloTimeout bounds the mandatory protocol negotiation after spawn; zero
	// uses the same 5s default as Send.
	HelloTimeout time.Duration
}

// ProcessNotifier implements ports.Notifier over one child process.
type ProcessNotifier struct {
	spec ports.PluginSpec
	opt  ProcessOptions

	// spawnMu serializes Start so two concurrent Sends cannot spawn two children.
	spawnMu sync.Mutex
	// mu guards the request table and process handles. It is never held while
	// waiting on a response.
	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan rpcResponse
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	started bool

	done       chan struct{}
	finishOnce sync.Once
	stopping   atomic.Bool
	crashed    atomic.Bool
}

var _ ports.Notifier = (*ProcessNotifier)(nil)

// rpcRequest / rpcResponse mirror the plugin-host wire conventions without
// importing plugin-host (notifier is a leaf module).
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      uint64          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
	// Method is set on notifications (no id).
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

// processReceipt is the wire form of the outbound result
// (docs/05 §5.12.3: Delivery{status, provider_message_id?, ...}).
type processReceipt struct {
	ID                string    `json:"id"`
	Status            string    `json:"status"`
	ProviderMessageID string    `json:"provider_message_id,omitempty"`
	At                time.Time `json:"at"`
}

// processReply is the wire form of an inbound reply. It carries only the opaque
// token, the human text and the actor — never a session id (K2/K4).
type processReply struct {
	ReplyToken string    `json:"reply_token"`
	Text       string    `json:"text"`
	By         string    `json:"by"`
	ReceivedAt time.Time `json:"received_at"`
}

// processHelloParams is the capability negotiation every child must answer
// before it is used: the host states the protocol and the directions it needs,
// and the child must confirm both inbound (reply) and outbound (send).
type processHelloParams struct {
	Protocol     string              `json:"protocol"`
	Capabilities processCapabilities `json:"capabilities"`
}

type processCapabilities struct {
	Inbound  bool `json:"inbound"`
	Outbound bool `json:"outbound"`
}

type processHelloResult struct {
	Protocol     string              `json:"protocol"`
	Capabilities processCapabilities `json:"capabilities"`
}

// NewProcess builds a process notifier for spec. The child is spawned by Start
// (or lazily by the first Send), so construction never fails.
func NewProcess(spec ports.PluginSpec, opt ProcessOptions) *ProcessNotifier {
	return &ProcessNotifier{
		spec:    spec,
		opt:     opt,
		pending: make(map[uint64]chan rpcResponse),
		done:    make(chan struct{}),
	}
}

// Key returns the plugin key this notifier serves.
func (p *ProcessNotifier) Key() string { return p.spec.Key }

// Protocol returns the notifier process protocol this client speaks.
func (p *ProcessNotifier) Protocol() string { return processProtocol }

// Start spawns the child once. A crashed child is not respawned: recovery is
// the runtime's job (a new instance replaces it), so an in-flight escalation is
// never silently re-sent to a different process.
func (p *ProcessNotifier) Start(ctx context.Context) error {
	p.spawnMu.Lock()
	defer p.spawnMu.Unlock()
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if started {
		if p.crashed.Load() || p.dead() {
			return &ports.Error{Code: "notifier_failed", Message: "process notifier is not running", HTTPStatus: 502}
		}
		return nil
	}
	if err := p.spawn(ctx); err != nil {
		return err
	}
	// Hello is mandatory: a child that cannot confirm the protocol and both
	// directions is never used, so a half-implemented transport cannot swallow
	// an escalation (or invent an outbound-only one).
	if err := p.negotiate(ctx); err != nil {
		p.kill()
		p.mu.Lock()
		p.started = false
		p.mu.Unlock()
		return err
	}
	return nil
}

// negotiate performs the bounded hello handshake. The child must echo
// acp-sentinel-notifier/1 and advertise inbound+outbound; anything else is a
// protocol error and Start fails closed.
func (p *ProcessNotifier) negotiate(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, p.helloTimeout())
	defer cancel()
	var hello processHelloResult
	err := p.call(cctx, "hello", processHelloParams{
		Protocol:     processProtocol,
		Capabilities: processCapabilities{Inbound: true, Outbound: true},
	}, &hello)
	if err != nil {
		return &ports.Error{Code: "notifier_protocol_error", Message: "process notifier hello failed: " + err.Error(), HTTPStatus: 502}
	}
	if hello.Protocol != processProtocol || !hello.Capabilities.Inbound || !hello.Capabilities.Outbound {
		return &ports.Error{
			Code:       "notifier_protocol_error",
			Message:    "process notifier hello did not confirm " + processProtocol + " with inbound+outbound",
			HTTPStatus: 502,
		}
	}
	return nil
}

func (p *ProcessNotifier) spawn(ctx context.Context) error {
	if len(p.spec.Entrypoint) == 0 {
		return &ports.Error{Code: "notifier_invalid", Message: "process notifier requires entrypoint argv", HTTPStatus: 422}
	}
	// The child outlives any single request; Stop/kill governs its lifetime so a
	// canceled Send context cannot tear down a running notifier.
	_ = ctx
	cmd := exec.Command(p.spec.Entrypoint[0], p.spec.Entrypoint[1:]...)
	cmd.Env = processEnv(p.spec)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return &ports.Error{Code: "notifier_failed", Message: err.Error(), HTTPStatus: 502}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return &ports.Error{Code: "notifier_failed", Message: err.Error(), HTTPStatus: 502}
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return &ports.Error{Code: "notifier_failed", Message: err.Error(), HTTPStatus: 502}
	}
	p.mu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.started = true
	p.mu.Unlock()

	go p.readLoop(stdout)
	go p.waitLoop(cmd)
	return nil
}

// Send dispatches one envelope through the child and returns its receipt.
func (p *ProcessNotifier) Send(ctx context.Context, env ports.NotificationEnvelope) (ports.DeliveryReceipt, error) {
	if err := p.Start(ctx); err != nil {
		return ports.DeliveryReceipt{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, p.sendTimeout())
	defer cancel()
	var rcpt processReceipt
	if err := p.call(cctx, "send", outboundEnvelope(env), &rcpt); err != nil {
		return ports.DeliveryReceipt{}, err
	}
	switch rcpt.Status {
	case "delivered", "duplicate", "skipped":
		return ports.DeliveryReceipt{
			ID: rcpt.ID, Status: rcpt.Status, ProviderMessageID: rcpt.ProviderMessageID, At: rcpt.At,
		}, nil
	case "":
		return ports.DeliveryReceipt{}, &ports.Error{
			Code: "notifier_protocol_error", Message: "process notifier returned no delivery status", HTTPStatus: 502,
		}
	default:
		return ports.DeliveryReceipt{}, &ports.Error{
			Code: "notifier_failed", Message: "process notifier status " + rcpt.Status, HTTPStatus: 502,
		}
	}
}

// Alive reports whether the child is running and has not crashed.
func (p *ProcessNotifier) Alive() bool { return p.running() }

// Health reports the child's health. A dead or crashed child is `failed`
// without spawning a replacement.
func (p *ProcessNotifier) Health(ctx context.Context) (ports.ModuleHealth, error) {
	if !p.running() {
		return ports.ModuleHealth{Status: "failed", Detail: "process not running"}, nil
	}
	cctx, cancel := context.WithTimeout(ctx, p.healthTimeout())
	defer cancel()
	var h ports.ModuleHealth
	if err := p.call(cctx, "health", nil, &h); err != nil {
		return ports.ModuleHealth{Status: "failed", Detail: err.Error()}, nil
	}
	if h.Status == "" {
		h.Status = "healthy"
	}
	return h, nil
}

// Stop asks the child to stop, then kills it. The request is bounded by
// StopTimeout; kill always runs so a hung child cannot outlive the runtime.
func (p *ProcessNotifier) Stop(ctx context.Context) error {
	p.stopping.Store(true)
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(ctx, p.stopTimeout())
	err := p.call(stopCtx, "stop", map[string]any{"reason": "shutdown"}, nil)
	cancel()
	p.kill()
	// Bound the wait for the reader/wait loop; the process is already killed.
	select {
	case <-p.done:
	case <-time.After(time.Second):
	}
	return err
}

func (p *ProcessNotifier) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), processMaxLine)
	for sc.Scan() {
		var r rpcResponse
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			continue // malformed line: skip, never crash the host
		}
		if r.Method != "" {
			switch r.Method {
			case "reply", "inbound":
				p.handleReply(r.Params)
			}
			continue
		}
		p.mu.Lock()
		ch, ok := p.pending[r.ID]
		if ok {
			delete(p.pending, r.ID)
		}
		p.mu.Unlock()
		if ok {
			select {
			case ch <- r:
			default:
			}
		}
	}
	p.finish()
}

func (p *ProcessNotifier) waitLoop(cmd *exec.Cmd) {
	_ = cmd.Wait()
	p.finish()
}

// finish marks the process dead exactly once and flags a crash unless Stop was
// requested. A crash only fails this notifier; other registry entries (and
// builtin inbox/callback) keep delivering.
func (p *ProcessNotifier) finish() {
	p.finishOnce.Do(func() {
		close(p.done)
		p.mu.Lock()
		pending := p.pending
		p.pending = make(map[uint64]chan rpcResponse)
		p.mu.Unlock()
		for _, ch := range pending {
			close(ch)
		}
		if !p.stopping.Load() {
			p.crashed.Store(true)
			if p.opt.OnCrash != nil {
				p.opt.OnCrash(&ports.Error{Code: "notifier_failed", Message: "process notifier exited", HTTPStatus: 502})
			}
		}
	})
}

// handleReply forwards an inbound reply to the Kernel-provided sink. The
// notifier never interprets the token or touches state (K1/K4); a sink error
// only means the Kernel did not ack it.
func (p *ProcessNotifier) handleReply(params json.RawMessage) {
	if p.opt.ReplySink == nil {
		return
	}
	var in processReply
	if err := json.Unmarshal(params, &in); err != nil {
		return
	}
	if in.ReplyToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), processReplySinkTimeout)
	defer cancel()
	_ = p.opt.ReplySink(ctx, ports.Reply{
		Token: in.ReplyToken, Text: in.Text, By: in.By, ReceivedAt: in.ReceivedAt,
	})
}

func (p *ProcessNotifier) dead() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *ProcessNotifier) running() bool {
	if p.crashed.Load() || p.dead() {
		return false
	}
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	return started
}

// call sends one request and waits for its response or ctx/host death.
func (p *ProcessNotifier) call(ctx context.Context, method string, params any, out any) error {
	if p.crashed.Load() || p.dead() {
		return &ports.Error{Code: "notifier_failed", Message: "process notifier is not running", HTTPStatus: 502}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan rpcResponse, 1)
	p.mu.Lock()
	p.nextID++
	id := p.nextID
	p.pending[id] = ch
	stdin := p.stdin
	p.mu.Unlock()

	line, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return err
	}
	line = append(line, '\n')
	p.mu.Lock()
	_, werr := stdin.Write(line)
	p.mu.Unlock()
	if werr != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return &ports.Error{Code: "notifier_failed", Message: "write to process notifier failed", HTTPStatus: 502}
	}

	select {
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return ctx.Err()
	case <-p.done:
		return &ports.Error{Code: "notifier_failed", Message: "process notifier exited", HTTPStatus: 502}
	case resp, ok := <-ch:
		if !ok {
			return &ports.Error{Code: "notifier_failed", Message: "process notifier exited", HTTPStatus: 502}
		}
		if resp.Error != nil {
			return &ports.Error{
				Code:       "notifier_failed",
				Message:    method + ": " + resp.Error.Message,
				HTTPStatus: 502,
			}
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return &ports.Error{Code: "notifier_protocol_error", Message: "invalid result: " + err.Error(), HTTPStatus: 502}
			}
		}
		return nil
	}
}

func (p *ProcessNotifier) kill() {
	p.mu.Lock()
	stdin := p.stdin
	cmd := p.cmd
	p.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (p *ProcessNotifier) sendTimeout() time.Duration {
	if p.opt.SendTimeout > 0 {
		return p.opt.SendTimeout
	}
	return defaultProcessSendTimeout
}

func (p *ProcessNotifier) stopTimeout() time.Duration {
	if p.opt.StopTimeout > 0 {
		return p.opt.StopTimeout
	}
	return defaultProcessStopTimeout
}

func (p *ProcessNotifier) healthTimeout() time.Duration {
	if p.opt.HealthTimeout > 0 {
		return p.opt.HealthTimeout
	}
	return defaultProcessHealthTimeout
}

func (p *ProcessNotifier) helloTimeout() time.Duration {
	if p.opt.HelloTimeout > 0 {
		return p.opt.HelloTimeout
	}
	return defaultProcessHealthTimeout
}

// outboundEnvelope is the closed outbound JSON contract (docs/05 §5.12.4). It
// is shared with the callback outlet so both transports expose exactly the same
// fields, and it deliberately has no session id (K2).
func outboundEnvelope(env ports.NotificationEnvelope) callbackPayload {
	target := env.Target
	if target == nil {
		target = map[string]any{}
	}
	return callbackPayload{
		NotificationID: env.NotificationID,
		EscalationID:   env.EscalationID,
		Channel:        env.Channel,
		Text:           env.Text,
		Target:         target,
		ReplyToken:     env.ReplyToken,
		ThreadAnchor:   env.ThreadAnchor,
		CreatedAt:      env.CreatedAt,
	}
}

// baseProcessEnv is the minimal inherited environment for a notifier process
// when the spec omits env_allow. Omission must not inherit the whole server
// environment (fail-closed): otherwise a plugin could read unrelated
// credentials simply by not declaring an allowlist.
var baseProcessEnv = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "TMP": true, "TEMP": true,
	"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "USER": true, "LOGNAME": true,
	"SHELL": true, "TERM": true,
}

// processEnv applies spec.Config["env_allow"] as the child environment
// allowlist. A missing key inherits only the minimal base set; a present list
// passes exactly those names. The entrypoint argv is never widened with config
// values, so a credential cannot leak into the process table.
func processEnv(spec ports.PluginSpec) []string {
	set := baseProcessEnv
	if raw, ok := spec.Config["env_allow"]; ok {
		set = make(map[string]bool)
		for _, k := range processStrings(raw) {
			set[k] = true
		}
	}
	var env []string
	for _, kv := range os.Environ() {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				if set[kv[:i]] {
					env = append(env, kv)
				}
				break
			}
		}
	}
	return env
}

func processStrings(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
