package pluginhost

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	"acpprod/internal/ports"
)

// The process form speaks newline-delimited JSON-RPC 2.0 over stdio. Requests
// carry an integer id and are answered in order; the child may push "inbound"
// notifications at any time. Every read is bounded by maxRPCLine.

const (
	channelProtocol = "acp-channel/1"
	maxRPCLine      = 1 << 20 // 1 MiB per line
)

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

// procClient is the process-form ChannelModule: it owns one child process and
// routes its inbound notifications to per-binding channels.
type procClient struct {
	spec        ports.PluginSpec
	manifest    ports.ModuleManifest
	onCrash     func()
	maxLineOnce sync.Once

	mu      sync.Mutex
	nextID  uint64
	pending map[uint64]chan rpcResponse
	cmd     *exec.Cmd
	stdin   io.WriteCloser

	subMu sync.Mutex
	subs  map[string]chan ports.Inbound

	done     chan struct{}
	stopping atomic.Bool
	crashed  atomic.Bool
}

var _ ports.ChannelModule = (*procClient)(nil)

func newProcClient(spec ports.PluginSpec, onCrash func()) *procClient {
	return &procClient{
		spec: spec,
		manifest: ports.ModuleManifest{
			Key: spec.Key, Kind: spec.Kind, Integration: "process",
			Version: spec.Version, Protocol: channelProtocol,
		},
		onCrash: onCrash,
		pending: make(map[uint64]chan rpcResponse),
		subs:    make(map[string]chan ports.Inbound),
		done:    make(chan struct{}),
	}
}

func (p *procClient) Manifest() ports.ModuleManifest { return p.manifest }

// spawn starts the child with a filtered environment (env_allow) and wires the
// reader / crash-watcher goroutines. It does not perform the hello handshake.
func (p *procClient) spawn(ctx context.Context) error {
	if len(p.spec.Entrypoint) == 0 {
		return &ports.Error{Code: "plugin_invalid", Message: "process plugin requires entrypoint", HTTPStatus: 422}
	}
	// The child outlives any single request; Stop/kill governs its lifetime so a
	// canceled Start context cannot tear down a running plugin.
	_ = ctx
	cmd := exec.Command(p.spec.Entrypoint[0], p.spec.Entrypoint[1:]...)
	cmd.Env = filteredEnv(p.spec)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	p.mu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.mu.Unlock()

	go p.readLoop(stdout)
	go p.waitLoop(cmd)
	return nil
}

func (p *procClient) readLoop(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64<<10), maxRPCLine)
	for sc.Scan() {
		line := sc.Bytes()
		var r rpcResponse
		if err := json.Unmarshal(line, &r); err != nil {
			continue // malformed line: skip, never crash the host
		}
		if r.Method != "" {
			if r.Method == "inbound" {
				var in ports.Inbound
				if json.Unmarshal(r.Params, &in) == nil {
					p.route(in)
				}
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

func (p *procClient) waitLoop(cmd *exec.Cmd) {
	_ = cmd.Wait()
	p.finish()
}

// finish unblocks pending calls and flags a crash unless a stop was requested.
func (p *procClient) finish() {
	p.mu.Lock()
	alreadyClosed := false
	select {
	case <-p.done:
		alreadyClosed = true
	default:
		close(p.done)
	}
	pending := p.pending
	p.pending = make(map[uint64]chan rpcResponse)
	p.mu.Unlock()
	if alreadyClosed {
		return
	}
	for _, ch := range pending {
		close(ch)
	}
	if !p.stopping.Load() {
		p.crashed.Store(true)
		if p.onCrash != nil {
			p.onCrash()
		}
	}
}

func (p *procClient) dead() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *procClient) route(in ports.Inbound) {
	p.subMu.Lock()
	defer p.subMu.Unlock()
	if in.BindingRef.BindingID != "" {
		if ch, ok := p.subs[in.BindingRef.BindingID]; ok {
			select {
			case ch <- in:
			default:
			}
			return
		}
	}
	// Unaddressed notification: fan out to every binding (bounded, non-blocking).
	for id, ch := range p.subs {
		if in.BindingRef.BindingID == "" {
			in.BindingRef.BindingID = id
		}
		select {
		case ch <- in:
		default:
		}
	}
}

// call sends one request and waits for its response or ctx/host death.
func (p *procClient) call(ctx context.Context, method string, params any, out any) error {
	if p.dead() || p.crashed.Load() {
		return &ports.Error{Code: "plugin_crashed", Message: "plugin process is not running", HTTPStatus: 502}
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
	if stdin == nil {
		// The child never spawned (e.g. a failed upgrade candidate): fail closed
		// instead of dereferencing a nil pipe.
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return &ports.Error{Code: "plugin_crashed", Message: "plugin process is not running", HTTPStatus: 502}
	}

	line, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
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
		return &ports.Error{Code: "plugin_crashed", Message: "write to plugin failed", HTTPStatus: 502}
	}

	select {
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return ctx.Err()
	case <-p.done:
		return &ports.Error{Code: "plugin_crashed", Message: "plugin process exited", HTTPStatus: 502}
	case resp, ok := <-ch:
		if !ok {
			return &ports.Error{Code: "plugin_crashed", Message: "plugin process exited", HTTPStatus: 502}
		}
		if resp.Error != nil {
			return &ports.Error{
				Code:       "plugin_error",
				Message:    fmt.Sprintf("plugin %s: %s", method, resp.Error.Message),
				HTTPStatus: 502,
			}
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return &ports.Error{Code: "plugin_protocol_error", Message: "invalid result: " + err.Error(), HTTPStatus: 502}
			}
		}
		return nil
	}
}

// --- ChannelModule ----------------------------------------------------------

func (p *procClient) Hello(ctx context.Context) (ports.ModuleCapabilities, error) {
	var caps ports.ModuleCapabilities
	if err := p.spawn(ctx); err != nil {
		return caps, err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.call(cctx, "hello", map[string]any{"protocol": channelProtocol}, &caps); err != nil {
		p.kill()
		return caps, err
	}
	return caps, nil
}

func (p *procClient) Start(ctx context.Context, cfg ports.BindingConfig) error {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return p.call(cctx, "start", cfg, nil)
}

func (p *procClient) Stop(ctx context.Context, reason string) error {
	p.stopping.Store(true)
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := p.call(cctx, "stop", map[string]any{"reason": reason}, nil)
	p.kill()
	return err
}

func (p *procClient) Send(ctx context.Context, out ports.Outbound) (ports.DeliveryReceipt, error) {
	var rcpt ports.DeliveryReceipt
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.call(cctx, "send", out, &rcpt); err != nil {
		return ports.DeliveryReceipt{}, err
	}
	return rcpt, nil
}

func (p *procClient) Subscribe(_ context.Context, b ports.BindingRef) (<-chan ports.Inbound, error) {
	ch := make(chan ports.Inbound, 64)
	p.subMu.Lock()
	p.subs[b.BindingID] = ch
	p.subMu.Unlock()
	return ch, nil
}

func (p *procClient) Unsubscribe(_ context.Context, b ports.BindingRef) error {
	p.subMu.Lock()
	delete(p.subs, b.BindingID)
	p.subMu.Unlock()
	return nil
}

func (p *procClient) Health(ctx context.Context) (ports.ModuleHealth, error) {
	if p.crashed.Load() || p.dead() {
		return ports.ModuleHealth{Status: "failed", Detail: "process exited"}, nil
	}
	var h ports.ModuleHealth
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.call(cctx, "health", nil, &h); err != nil {
		return ports.ModuleHealth{Status: "failed", Detail: err.Error()}, nil
	}
	return h, nil
}

func (p *procClient) kill() {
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

// basePluginEnv is the minimal inherited environment for a plugin process when
// the spec omits env_allow. Omission must not inherit the whole server
// environment (fail-closed): otherwise a plugin could read unrelated credentials
// simply by not declaring an allowlist.
var basePluginEnv = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "TMP": true, "TEMP": true,
	"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "USER": true, "LOGNAME": true,
	"SHELL": true, "TERM": true,
}

// filteredEnv applies spec.Config["env_allow"] as the process environment
// allowlist (PL3: argv/env cannot be widened by an agent). A missing key
// inherits only the minimal base set; a present list passes exactly those names.
func filteredEnv(spec ports.PluginSpec) []string {
	set := basePluginEnv
	if raw, ok := spec.Config["env_allow"]; ok {
		set = make(map[string]bool)
		for _, k := range toStrings(raw) {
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

func toStrings(v any) []string {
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
