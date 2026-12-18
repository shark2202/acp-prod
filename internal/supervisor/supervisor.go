package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"acpprod/internal/platform/bounded"
	"acpprod/internal/platform/pricing"
	"acpprod/internal/ports"
)

// Status values on the session state machine (design §5).
const (
	statusProvisioning = "provisioning"
	statusIdle         = "idle"
	statusRunning      = "running"
	statusWaiting      = "waiting"
	statusFailed       = "failed"
	statusSuspended    = "suspended"
	statusClosed       = "closed"
)

// Options tunes lifecycle timings. Zero values fall back to the design defaults.
type Options struct {
	// AgentSpec maps a SessionSpec to the AgentSpec the adapter launches. Tests
	// use it to launch a fixture subprocess with a short cancel grace.
	AgentSpec func(ports.SessionSpec) ports.AgentSpec
	// AdapterFor selects the adapter for one AgentSpec. nil keeps the single
	// adapter passed to New (the primary agent); multi-agent deployments use it
	// to launch a session under its own agent row.
	AdapterFor func(ports.AgentSpec) (ports.AgentAdapter, error)

	// LeaseTTL is the turn-queue lease; defaults to 2× TurnTimeout.
	LeaseTTL time.Duration
	// TurnTimeout bounds a single session/prompt.
	TurnTimeout time.Duration
	// CancelGrace is the window between session/cancel and SIGKILL.
	CancelGrace time.Duration
	// OpTimeout bounds a launch/negotiate/resume operation.
	OpTimeout time.Duration
	// StderrLimit caps captured stderr bytes.
	StderrLimit int
	// Now is injectable for tests.
	Now func() time.Time
	// ID mints session ids (testable).
	ID func() string

	// EventLog, when non-nil, receives lifecycle events (session.*, turn.*).
	// Emission is best-effort and bounded: a slow or failed log never stalls or
	// fails a turn.
	EventLog ports.EventLog

	// DecidePermission is the permission policy. It mirrors
	// authn.ResolvePermission: given (policy, class, interactive, decided,
	// timedOut) it returns allow|deny|pending. nil denies everything (fail
	// closed).
	DecidePermission func(policy, class string, interactive bool, decided *bool, timedOut bool) string

	// DefaultPermissionPolicy is applied to a session whose SessionSpec leaves
	// PermissionPolicy empty. Empty means approve-reads, the documented A1-3
	// default; a production server sets deny-all (FR-ENV5). An explicit
	// per-session policy always wins.
	DefaultPermissionPolicy string

	// ApprovalTimeout bounds how long a "pending" permission waits for a
	// decision before it is denied (FR-A3); defaults to 5m.
	ApprovalTimeout time.Duration

	// Interactive reports whether a human can decide approvals for a session.
	// A1 has no approval API, so the default (nil) is non-interactive: deny.
	Interactive func(sessionID string) bool

	// DrainTimeout bounds how long Shutdown waits for in-flight turns to reach a
	// terminal state before it force-fails the stragglers. Defaults to 5s (D7).
	DrainTimeout time.Duration

	// IdleTTL reclaims (suspends) a session's agent process once the session has
	// been idle longer than this. 0 disables idle reclaim. Only status=idle
	// sessions with no running/queued/in-flight turn are eligible; the session
	// record and its acp_session_id survive, so a later prompt resumes through
	// the normal session/resume path. closed/failed/waiting (parked for a
	// human) and already-suspended sessions are never touched.
	IdleTTL time.Duration

	// MaxResidentSessions caps resident agent processes per supervisor. When the
	// cap is exceeded, the least-recently-updated eligible idle sessions are
	// suspended until the count fits. 0 disables the cap. Running and queued
	// sessions are never evicted, so a cap below the number of active sessions
	// is a soft bound (reclaim resumes as sessions go idle). Suspended sessions
	// hold no process and do not count.
	MaxResidentSessions int

	// ReclaimInterval is the janitor scan cadence. <=0 uses 30s. The janitor
	// runs only when IdleTTL or MaxResidentSessions is configured and stops
	// during Shutdown.
	ReclaimInterval time.Duration

	// OnStateChange, when non-nil, is called after a turn ends and the session's
	// durable status changed (parked/idle/failed/cancelled). The composition root
	// uses it to mirror the in-memory record to agent_session so pollers see the
	// park without an API call. It is invoked off the turn path with a bounded
	// context and must never block on agent I/O. A nil hook is a no-op (the
	// supervisor then persists lazily via Snapshot, as in A1).
	OnStateChange func(ctx context.Context, sessionID string)

	// OnTurnQueued, when non-nil, is called synchronously after a turn is
	// enqueued and before the per-session worker is kicked. The composition
	// root persists the durable turn row here, so a fast turn cannot complete
	// (and write turn.output) before that row exists. It runs with a bounded
	// context; a failure must not silently drop the turn.
	OnTurnQueued func(ctx context.Context, sessionID, turnID string, in ports.TurnInput)

	// OnTurnEnd, when non-nil, receives one successfully completed turn's
	// bounded output summary and tool sequence. The composition root uses it to
	// persist turn.output synchronously, before the session parks and a Sentinel
	// tick can observe it. It runs with a bounded context after the queue Ack;
	// a failure must never fail the turn.
	OnTurnEnd func(ctx context.Context, sessionID, turnID string, res ports.TurnResult)

	// MCPServers, when non-nil, builds the mcpServers list injected into both
	// session/new and session/resume / session/load. It runs before the agent
	// process is launched, so a failure launches nothing; an error fails
	// provisioning or resume with a typed agent_handshake_failed error rather
	// than silently sending/resuming without the list. On resume the previous
	// session credential is revoked before the factory mints the replacement.
	// The returned entries may carry secrets (session-scoped MCP tokens); the
	// supervisor only writes them to the ACP request frame and never logs,
	// emits, or snapshots them. nil keeps the v1 empty-list behavior.
	MCPServers func(ctx context.Context, sessionID string, spec ports.SessionSpec) ([]map[string]any, error)

	// RevokeMCPToken, when non-nil, releases any credential minted by MCPServers
	// for the session. It is called before a resume mints a replacement, on
	// provisioning/resume failure, on Close, when a turn leaves the session
	// failed, and for every outstanding session during Shutdown. It must be
	// idempotent and bounded; its error is ignored because a closed/failed
	// session is already rejected by token lookup.
	RevokeMCPToken func(ctx context.Context, sessionID string)

	// ResponseTimeouts, when non-nil, reports the supervised response_timeout
	// detector thresholds (FR-SEN9) for a session: first-token and whole-turn
	// bounds. ok=false (or a nil provider) means no policy exists, so a
	// supervised session uses the documented 120s/900s defaults. A per-dimension
	// value of 0 disables that dimension. The whole-turn bound only tightens the
	// supervisor's TurnTimeout; it never loosens it.
	ResponseTimeouts func(ctx context.Context, sessionID string) (firstToken, turn time.Duration, ok bool)
}

const (
	// defaultFirstTokenTimeout / defaultTurnTimeout are the documented
	// response_timeout defaults (docs/05 §5.3.1, FR-SEN9) used for a supervised
	// session with no policy row.
	defaultFirstTokenTimeout = 120 * time.Second
	defaultTurnTimeout       = 900 * time.Second
)

func (o *Options) applyDefaults() {
	if o.AgentSpec == nil {
		o.AgentSpec = func(spec ports.SessionSpec) ports.AgentSpec {
			return ports.AgentSpec{
				AgentKey: spec.AgentKey, WorkspaceID: spec.WorkspaceID,
				EnvironmentID: spec.EnvironmentID, Adapter: spec.AgentKey,
				CWD: spec.Workdir, AccessMode: spec.Mode,
			}
		}
	}
	if o.TurnTimeout <= 0 {
		o.TurnTimeout = 30 * time.Minute
	}
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 2 * o.TurnTimeout
	}
	if o.CancelGrace <= 0 {
		o.CancelGrace = 5 * time.Second
	}
	if o.OpTimeout <= 0 {
		o.OpTimeout = 30 * time.Second
	}
	if o.StderrLimit <= 0 {
		o.StderrLimit = 8 << 10
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.ID == nil {
		o.ID = newSessionID
	}
	if o.DecidePermission == nil {
		o.DecidePermission = func(string, string, bool, *bool, bool) string { return "deny" }
	}
	if strings.TrimSpace(o.DefaultPermissionPolicy) == "" {
		o.DefaultPermissionPolicy = "approve-reads"
	}
	if o.ApprovalTimeout <= 0 {
		o.ApprovalTimeout = 5 * time.Minute
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = 5 * time.Second
	}
	if o.ReclaimInterval <= 0 {
		o.ReclaimInterval = 30 * time.Second
	}
}

// Supervisor implements ports.Supervisor.
type Supervisor struct {
	adapter ports.AgentAdapter
	queue   ports.TurnQueue
	store   *Store
	opts    Options

	root       context.Context
	rootCancel context.CancelFunc

	mu       sync.Mutex
	procs    map[string]*process
	workers  map[string]bool
	inflight map[string]int
	active   map[string]string             // sessionID -> running turnID
	cancels  map[string]context.CancelFunc // turnID -> cancel
	closed   bool                          // set by Shutdown; rejects new work
	mcpMints map[string]struct{}           // sessions with a live injected MCP credential

	// wg tracks per-session worker goroutines so Shutdown can drain in-flight
	// turns before the composition root closes the database (D7).
	wg sync.WaitGroup

	// janitorCancel/janitorDone control the idle-reclaim loop. Both are nil
	// when no reclaim limit is configured.
	janitorCancel context.CancelFunc
	janitorDone   chan struct{}
}

var _ ports.Supervisor = (*Supervisor)(nil)

// New wires a Supervisor. A nil store gets a fresh one.
func New(adapter ports.AgentAdapter, queue ports.TurnQueue, store *Store, opts Options) *Supervisor {
	opts.applyDefaults()
	if store == nil {
		store = NewStore()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Supervisor{
		adapter:    adapter,
		queue:      queue,
		store:      store,
		opts:       opts,
		root:       ctx,
		rootCancel: cancel,
		procs:      make(map[string]*process),
		workers:    make(map[string]bool),
		inflight:   make(map[string]int),
		active:     make(map[string]string),
		cancels:    make(map[string]context.CancelFunc),
		mcpMints:   make(map[string]struct{}),
	}
	s.startJanitor()
	return s
}

// startJanitor launches the idle-reclaim loop when a limit is configured. It is
// a no-op (and Shutdown's stopJanitor is nil-safe) otherwise, preserving the
// disabled-by-default behavior.
func (s *Supervisor) startJanitor() {
	if s.opts.IdleTTL <= 0 && s.opts.MaxResidentSessions <= 0 {
		return
	}
	ctx, cancel := context.WithCancel(s.root)
	done := make(chan struct{})
	s.janitorCancel = cancel
	s.janitorDone = done
	go func() {
		defer close(done)
		t := time.NewTicker(s.opts.ReclaimInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.reclaimOnce(ctx)
			}
		}
	}()
}

// stopJanitor stops the reclaim loop and waits for an in-flight sweep to
// return, so Shutdown never races a reclaim against the drain.
func (s *Supervisor) stopJanitor() {
	if s.janitorCancel == nil {
		return
	}
	s.janitorCancel()
	<-s.janitorDone
}

// reclaimOnce is one janitor sweep. Semantics:
//   - Candidates are sessions that are status=idle, resident (have a live
//     process), and have no active/in-flight/queued turn at sweep time.
//   - IdleTTL suspends every candidate whose UpdatedAt is older than the TTL.
//   - MaxResidentSessions then suspends remaining candidates in LRU order until
//     the resident process count fits. Running/queued sessions are never
//     evicted, so the cap is a soft bound under load.
//   - Suspension goes through Suspend, which re-checks the active turn under
//     the supervisor lock and returns 409 rather than evicting a busy session;
//     a failed suspend is simply skipped (the session stays resident).
//
// Reclaimed sessions keep their record and acp_session_id, so the next input
// resumes through the existing session/resume path.
func (s *Supervisor) reclaimOnce(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	resident := make(map[string]bool, len(s.procs))
	for id := range s.procs {
		resident[id] = true
	}
	s.mu.Unlock()

	type candidate struct {
		id      string
		updated time.Time
	}
	var cands []candidate
	for _, rec := range s.store.List() {
		if rec.Closed || rec.Status != statusIdle || !resident[rec.ID] {
			continue
		}
		// Unknown activity time: never guess it idle. Records restored from
		// the durable store carry UpdatedAt, so this only skips malformed rows.
		if rec.UpdatedAt.IsZero() {
			continue
		}
		if !s.reclaimable(ctx, rec.ID) {
			continue
		}
		cands = append(cands, candidate{id: rec.ID, updated: rec.UpdatedAt})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].updated.Equal(cands[j].updated) {
			return cands[i].id < cands[j].id
		}
		return cands[i].updated.Before(cands[j].updated)
	})

	residentCount := len(resident)
	suspended := make(map[string]bool, len(cands))
	if s.opts.IdleTTL > 0 {
		for _, c := range cands {
			if ctx.Err() != nil {
				return
			}
			if now.Sub(c.updated) < s.opts.IdleTTL {
				continue
			}
			if s.suspendForReclaim(ctx, c.id) {
				suspended[c.id] = true
				residentCount--
			}
		}
	}
	if s.opts.MaxResidentSessions > 0 && residentCount > s.opts.MaxResidentSessions {
		for _, c := range cands {
			if ctx.Err() != nil || residentCount <= s.opts.MaxResidentSessions {
				break
			}
			if suspended[c.id] {
				continue
			}
			if s.suspendForReclaim(ctx, c.id) {
				residentCount--
			}
		}
	}
}

// reclaimable reports whether a session has no running, in-flight, or queued
// turn right now. The check is advisory (a turn can be enqueued immediately
// after); Suspend's own active-turn guard is the authoritative gate.
func (s *Supervisor) reclaimable(ctx context.Context, sessionID string) bool {
	s.mu.Lock()
	active := s.active[sessionID]
	inflight := s.inflight[sessionID]
	s.mu.Unlock()
	if active != "" || inflight > 0 {
		return false
	}
	depth, err := s.queue.Depth(ctx, sessionID)
	return err == nil && depth == 0
}

// suspendForReclaim reclaims one session through the public suspend path so the
// durable mirror and session.suspended event stay identical to a manual
// suspend. A 409 (turn started) or any other failure leaves it resident.
func (s *Supervisor) suspendForReclaim(ctx context.Context, sessionID string) bool {
	rctx, cancel := bounded.WithTimeout(ctx, s.opts.OpTimeout)
	defer cancel()
	return s.Suspend(rctx, sessionID) == nil
}

// Store exposes the shared session store (for the composition root).
func (s *Supervisor) Store() *Store { return s.store }

func (s *Supervisor) now() time.Time { return s.opts.Now() }

// process holds one resident agent subprocess and its RPC connection.
type process struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	conn      *rpcConn
	pgid      int
	sessionID string
	// configOptions is the capability negotiated at initialize. It gates
	// session/set_config_option so a non-supporting agent yields a typed 422
	// without sending an unsupported request.
	configOptions bool

	once sync.Once

	mu          sync.Mutex
	output      []byte
	toolSeq     []string
	contextUsed int64
	contextSize int64
	// firstToken is closed by the first content-bearing session/update of the
	// current turn (agent_message_chunk with text, or a named tool_call), so
	// sendPrompt can tell a slow first token from a slow whole turn (FR-SEN9).
	// Both fields are recreated per turn under mu.
	firstToken     chan struct{}
	firstTokenOnce *sync.Once
}

func (p *process) resetTurnCapture() {
	p.mu.Lock()
	p.output = p.output[:0]
	p.toolSeq = nil
	p.firstToken = make(chan struct{})
	p.firstTokenOnce = &sync.Once{}
	p.mu.Unlock()
}

// firstTokenSignal returns the current turn's first-token channel, creating one
// if no turn has started (defensive: an unsolicited update must never panic).
func (p *process) firstTokenSignal() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.firstToken == nil {
		p.firstToken = make(chan struct{})
		p.firstTokenOnce = &sync.Once{}
	}
	return p.firstToken
}

// markFirstToken closes the first-token channel exactly once per turn. The
// caller must hold p.mu.
func (p *process) markFirstToken() {
	if p.firstTokenOnce == nil {
		return
	}
	p.firstTokenOnce.Do(func() { close(p.firstToken) })
}

func (p *process) kill() {
	p.once.Do(func() {
		_ = p.stdin.Close()
		killProcessGroup(p.pgid)
		_ = p.wait()
		_ = p.conn.Close()
	})
}

func (p *process) wait() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Wait()
}

func (p *process) noteUpdate(params json.RawMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var env struct {
		Update struct {
			SessionUpdate string `json:"sessionUpdate"`
			Used          int64  `json:"used"`
			Size          int64  `json:"size"`
			Content       struct {
				Text string `json:"text"`
			} `json:"content"`
			ToolCall struct {
				ToolCallID string `json:"toolCallId"`
				Title      string `json:"title"`
				Kind       string `json:"kind"`
			} `json:"toolCall"`
		} `json:"update"`
	}
	if err := json.Unmarshal(params, &env); err != nil {
		return
	}
	switch env.Update.SessionUpdate {
	case "usage_update":
		// pi-acp reports context occupancy here, not billable token usage.
		if env.Update.Used > 0 || env.Update.Size > 0 {
			p.contextUsed = env.Update.Used
			p.contextSize = env.Update.Size
		}
	case "agent_message_chunk":
		if env.Update.Content.Text == "" {
			return
		}
		// Content-bearing: the response has started, so the first-token bound
		// is satisfied (FR-SEN9). Empty chunks and other protocol noise do not
		// count as a first token.
		p.markFirstToken()
		// Keep the buffer bounded; we only need a short summary.
		const max = 4 << 10
		room := max - len(p.output)
		if room > 0 {
			text := env.Update.Content.Text
			if len(text) > room {
				text = text[:room]
			}
			p.output = append(p.output, text...)
		}
	case "tool_call":
		// Persist a bounded identifier sequence only: tool arguments can carry
		// secrets and are not part of the loop-breaker signal (FR-SEN10).
		const maxTools = 64
		if len(p.toolSeq) >= maxTools {
			return
		}
		name := env.Update.ToolCall.Title
		if name == "" {
			name = env.Update.ToolCall.Kind
		}
		if name == "" {
			name = env.Update.ToolCall.ToolCallID
		}
		if name == "" {
			return
		}
		p.markFirstToken()
		if len(name) > 128 {
			name = name[:128]
		}
		p.toolSeq = append(p.toolSeq, name)
	}
}

func (p *process) summary() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.output)
}

func (p *process) toolSequence() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.toolSeq) == 0 {
		return nil
	}
	out := make([]string, len(p.toolSeq))
	copy(out, p.toolSeq)
	return out
}

// launch starts the agent process in its own process group and wires RPC.
func (s *Supervisor) launch(ctx context.Context, sessionID string, spec ports.AgentSpec) (*process, error) {
	adapter := s.adapter
	if s.opts.AdapterFor != nil {
		selected, err := s.opts.AdapterFor(spec)
		if err != nil {
			return nil, err
		}
		if selected != nil {
			adapter = selected
		}
	}
	argv, err := adapter.Command(spec)
	if err != nil {
		return nil, err
	}
	env, err := adapter.Environment(ctx, spec)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	if spec.CWD != "" {
		cmd.Dir = spec.CWD
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	configureProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, typedErr("agent_unavailable", 503, "start agent: "+err.Error())
	}
	pr := &process{cmd: cmd, stdin: stdin, pgid: processGroupOf(cmd), sessionID: sessionID}
	pr.conn = newRPCConn(stdout, stdin, func(method string, params json.RawMessage) {
		if method == "session/update" {
			pr.noteUpdate(params)
		}
	})
	pr.conn.setRequestHandler(func(c *rpcConn, id json.RawMessage, method string, params json.RawMessage) bool {
		if method != "session/request_permission" {
			return false
		}
		// Answer off the read loop: a pending decision may wait the approval
		// window, which must not stall other inbound traffic.
		go s.decidePermission(c, id, sessionID, params)
		return true
	})
	pr.conn.start()
	// Drain stderr so a chatty agent never blocks on a full pipe. Content is
	// discarded (bounded); it must not pollute the stdout protocol stream (A1).
	// Keep draining past the retained cap: stopping at StderrLimit would leave
	// the pipe full and block an agent that logs more than the cap.
	go func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(stderr, int64(s.opts.StderrLimit)))
		_, _ = io.Copy(io.Discard, stderr)
	}()
	return pr, nil
}

// Ensure provisions a resident session (initialize + session/new).
func (s *Supervisor) Ensure(ctx context.Context, spec ports.SessionSpec) (ports.SessionHandle, error) {
	// Every managed creation path (API, sessions.json reconciler, ephemeral
	// trigger targets, gateway) reaches Ensure. ACP session/new requires an
	// absolute cwd, so fill an omitted workdir here rather than only in the API.
	if strings.TrimSpace(spec.Workdir) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return ports.SessionHandle{}, typedErr("agent_unavailable", 500, "resolve default workdir: "+err.Error())
		}
		spec.Workdir = wd
	}
	id := s.opts.ID()
	if id == "" {
		id = newSessionID()
	}
	// A session created without an explicit policy inherits the supervisor
	// default: approve-reads normally, deny-all on a production server
	// (FR-ENV5). An explicit per-session value is never overwritten.
	if strings.TrimSpace(spec.PermissionPolicy) == "" {
		spec.PermissionPolicy = s.opts.DefaultPermissionPolicy
	}
	rec := &Session{
		ID:                 id,
		WorkspaceID:        spec.WorkspaceID,
		EnvironmentID:      spec.EnvironmentID,
		AgentKey:           spec.AgentKey,
		Mode:               spec.Mode,
		Workdir:            spec.Workdir,
		PermissionPolicy:   spec.PermissionPolicy,
		SupervisionEnabled: spec.SupervisionEnabled,
		Status:             statusProvisioning,
		CreatedAt:          s.now(),
		UpdatedAt:          s.now(),
	}
	s.store.Put(rec)

	actx, cancel := bounded.WithTimeout(ctx, s.opts.OpTimeout)
	defer cancel()

	proc, acpID, err := s.provision(actx, id, spec)
	if err != nil {
		s.store.Update(id, func(r *Session) { r.Status = statusFailed; r.UpdatedAt = s.now() })
		// Persist the failure before releasing the credential: a provisioning
		// row created for token minting must never be left looking active.
		s.notifyState(id)
		s.revokeMCPToken(id)
		s.emit(id, "", "session.failed", map[string]any{"code": codeOfError(err)})
		return ports.SessionHandle{SessionID: id, Status: statusFailed}, err
	}
	s.mu.Lock()
	s.procs[id] = proc
	s.mu.Unlock()
	s.store.Update(id, func(r *Session) {
		r.Status = statusIdle
		r.AcpSessionID = acpID
		r.UpdatedAt = s.now()
	})
	s.emit(id, "", "session.created", map[string]any{"agent": spec.AgentKey, "mode": spec.Mode})
	return ports.SessionHandle{SessionID: id, Status: statusIdle}, nil
}

// provision launches a process, negotiates, and requests session/new. MCP
// servers are resolved first: a mint failure must not launch a process at all.
func (s *Supervisor) provision(ctx context.Context, sessionID string, spec ports.SessionSpec) (*process, string, error) {
	mcpServers := []any{}
	if s.opts.MCPServers != nil {
		servers, err := s.opts.MCPServers(ctx, sessionID, spec)
		if err != nil {
			// A typed handshake error, never a silent empty list: a session that
			// asked for a scoped credential must not run without one.
			return nil, "", typedErr("agent_handshake_failed", 502, "session/new: mcp servers: "+err.Error())
		}
		if len(servers) > 0 {
			mcpServers = make([]any, 0, len(servers))
			for _, srv := range servers {
				mcpServers = append(mcpServers, srv)
			}
		}
	}

	proc, err := s.launch(ctx, sessionID, s.opts.AgentSpec(spec))
	if err != nil {
		return nil, "", err
	}
	caps, err := s.adapter.Negotiate(ctx, proc.conn)
	if err != nil {
		proc.kill()
		return nil, "", err
	}
	proc.configOptions = caps.ConfigOptions
	var res struct {
		SessionID string `json:"sessionId"`
	}
	params := map[string]any{"cwd": spec.Workdir, "mcpServers": mcpServers}
	if err := proc.conn.Call(ctx, "session/new", params, &res); err != nil {
		proc.kill()
		if len(mcpServers) > 0 {
			// Never echo the agent's error text here: the request carried a
			// session credential and a chatty agent could quote it back.
			return nil, "", typedErr("agent_handshake_failed", 502, "session/new rejected the injected mcpServers")
		}
		return nil, "", typedErr("agent_handshake_failed", 502, "session/new: "+err.Error())
	}
	if len(mcpServers) > 0 {
		s.markMCPMint(sessionID)
	}
	return proc, res.SessionID, nil
}

// Prompt enqueues a turn and ensures a per-session worker is running.
func (s *Supervisor) Prompt(ctx context.Context, sessionID string, in ports.TurnInput) (ports.TurnID, error) {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return "", typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return "", typedErr("session_closed", 409, "session "+sessionID+" is closed")
	}
	turnID, err := s.queue.Enqueue(ctx, sessionID, in)
	if err != nil {
		return "", err
	}
	// Persist the durable turn row before the worker can claim and finish the
	// turn: a fast completion must not write turn.output into a row that does
	// not exist yet, and a Sentinel tick must see the row before the park.
	s.notifyTurnQueued(ctx, sessionID, turnID, in)
	s.emit(sessionID, string(turnID), "turn.queued", map[string]any{"text_len": len(in.Text), "source": in.Source})
	// Activity bookkeeping: a queued turn is activity even before it starts
	// running, so the idle/LRU janitor never treats a just-enqueued session as
	// stale (and a reclaim that races the enqueue is followed by a resume).
	s.store.Update(sessionID, func(r *Session) { r.UpdatedAt = s.now() })
	s.kick(sessionID)
	return turnID, nil
}

func (s *Supervisor) kick(sessionID string) {
	s.mu.Lock()
	if s.closed || s.workers[sessionID] {
		s.mu.Unlock()
		return
	}
	s.workers[sessionID] = true
	// Add under the same lock Shutdown uses to set closed, so a worker spawned
	// concurrently with drain is always counted before wg.Wait observes zero.
	s.wg.Add(1)
	s.mu.Unlock()
	go s.worker(s.root, sessionID)
}

// worker drains a session's queue serially: the single-active invariant.
func (s *Supervisor) worker(ctx context.Context, sessionID string) {
	defer s.wg.Done()
	for {
		turn, err := s.queue.Claim(ctx, sessionID, s.opts.LeaseTTL)
		if err != nil {
			if isCode(err, "no_turn") {
				s.mu.Lock()
				depth, _ := s.queue.Depth(context.Background(), sessionID)
				if depth == 0 {
					delete(s.workers, sessionID)
					s.mu.Unlock()
					// Close the idle/exit race: an enqueue between the depth
					// snapshot and the delete sees workers[sessionID]=true and
					// skips kick. Re-check after publishing the idle state; a
					// later enqueue sees false and starts a worker itself.
					if depth, _ := s.queue.Depth(context.Background(), sessionID); depth > 0 {
						s.kick(sessionID)
					}
					return
				}
				s.mu.Unlock()
				continue
			}
			s.mu.Lock()
			delete(s.workers, sessionID)
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		s.inflight[sessionID]++
		s.mu.Unlock()

		s.runTurn(ctx, sessionID, turn)

		s.mu.Lock()
		s.inflight[sessionID]--
		s.mu.Unlock()
	}
}

func (s *Supervisor) runTurn(ctx context.Context, sessionID string, turn ports.Turn) {
	actx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancels[turn.ID] = cancel
	s.active[sessionID] = turn.ID
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.cancels, turn.ID)
		if s.active[sessionID] == turn.ID {
			delete(s.active, sessionID)
		}
		s.mu.Unlock()
	}()

	proc, err := s.ensureProcess(actx, sessionID)
	if err != nil {
		_ = s.queue.Ack(context.Background(), turn.ID, ports.TurnResult{Err: toTyped(err)})
		s.emit(sessionID, turn.ID, "turn.failed", map[string]any{"code": codeOfError(err)})
		return
	}
	s.store.Update(sessionID, func(r *Session) { r.Status = statusRunning; r.UpdatedAt = s.now() })
	s.emit(sessionID, turn.ID, "turn.started", nil)

	res, err := s.sendPrompt(actx, proc, sessionID, turn.ID, turn.Input)
	if err != nil {
		s.failTurn(actx, proc, sessionID, turn, err)
		// Persist the terminal failure/cancel/park status so a stale waiting row
		// never survives a turn that could not complete.
		s.notifyState(sessionID)
		return
	}
	_ = s.queue.Ack(context.Background(), turn.ID, res)
	s.notifyTurnEnd(sessionID, turn.ID, res)
	// Annotate cost from the configured pricing table (never invents amounts).
	table, pricingErr := pricing.LoadPricing(os.Getenv)
	costed := table.AnnotateUsage(res.Usage, pricingErr)
	parkedReason := ""
	s.store.Update(sessionID, func(r *Session) {
		r.Usage = addUsage(r.Usage, costed)
		r.UpdatedAt = s.now()
		// A supervised session with no explicit completion parks at turn end: the
		// runtime never infers completion, so an idle supervised session is a
		// Sentinel candidate (docs/15 §2/§6). A turn that declared completion
		// (completion_pending_turn_id) is not parked; non-supervised sessions keep
		// the A1 idle<-running behavior.
		if r.SupervisionEnabled && r.CompletedAt == nil && r.CompletionPendingTurnID != turn.ID {
			r.Status = statusWaiting
			r.WaitReason = waitReasonForStop(res.StopReason)
			parkedReason = r.WaitReason
		} else {
			r.Status = statusIdle
			r.WaitReason = ""
		}
	})
	// Mirror the terminal status (park/idle) before publishing events, so a
	// session.parked consumer always finds the matching agent_session row.
	s.notifyState(sessionID)
	s.emit(sessionID, turn.ID, "turn.completed", map[string]any{
		"stop_reason":         res.StopReason,
		"input_tokens":        res.Usage.InputTokens,
		"output_tokens":       res.Usage.OutputTokens,
		"cached_input_tokens": res.Usage.CachedInputTokens,
		"tokens_reported":     res.Usage.Reported,
		"model":               res.Usage.Model,
		"provider":            res.Usage.Provider,
		"context_used":        res.Usage.ContextUsed,
		"context_size":        res.Usage.ContextSize,
		"context_reported":    res.Usage.ContextSize > 0,
		"cost_status":         costed.CostStatus,
		"cost_usd":            costed.CostUSD,
		"currency":            costed.Currency,
		"tool_sequence":       res.ToolSequence,
	})
	if parkedReason != "" {
		s.emit(sessionID, turn.ID, "session.parked", map[string]any{
			"wait_reason": parkedReason,
			"stop_reason": res.StopReason,
		})
	}
}

func (s *Supervisor) sendPrompt(ctx context.Context, proc *process, sessionID, turnID string, in ports.TurnInput) (ports.TurnResult, error) {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return ports.TurnResult{}, typedErr("session_not_found", 404, "session "+sessionID)
	}
	// FR-SEN9: a supervised session runs under the built-in response_timeout
	// detector. Its whole-turn threshold only tightens the supervisor's own
	// bound, never loosens it; 0 disables one dimension. An unsupervised
	// session keeps the A1 behavior exactly (no detector, no timer).
	turnLimit := s.opts.TurnTimeout
	var firstTokenTimeout, turnThreshold time.Duration
	if rec.SupervisionEnabled {
		firstTokenTimeout, turnThreshold = defaultFirstTokenTimeout, defaultTurnTimeout
		if s.opts.ResponseTimeouts != nil {
			if ft, turn, ok := s.opts.ResponseTimeouts(ctx, sessionID); ok {
				firstTokenTimeout, turnThreshold = ft, turn
			}
		}
		if turnThreshold > 0 && turnThreshold < turnLimit {
			turnLimit = turnThreshold
		} else {
			// The supervisor deadline is the binding one; hitting it is not a
			// response_timeout detection, so no anomaly is attributed to it.
			turnThreshold = 0
		}
	}
	pctx, cancel := context.WithTimeout(ctx, turnLimit)
	defer cancel()
	// Capture assistant text and tool identifiers per turn: the process buffer
	// lives across turns, so a cumulative summary would make every later turn
	// look like a copy of the previous one.
	proc.resetTurnCapture()

	params := map[string]any{
		"sessionId": rec.AcpSessionID,
		"prompt":    []map[string]any{{"type": "text", "text": in.Text}},
	}
	var resp struct {
		StopReason string `json:"stopReason"`
		// Pointer: absent usage means "not reported", not "zero consumption".
		Usage *struct {
			InputTokens       int    `json:"inputTokens"`
			OutputTokens      int    `json:"outputTokens"`
			CachedInputTokens int    `json:"cachedInputTokens"`
			Model             string `json:"model"`
			Provider          string `json:"provider"`
		} `json:"usage"`
	}
	start := s.now()
	// Run the prompt off the turn goroutine so the first-token timer and the
	// whole-turn deadline can win: Call itself only unblocks on the response,
	// EOF, or its context.
	done := make(chan error, 1)
	go func() {
		done <- proc.conn.Call(pctx, "session/prompt", params, &resp)
	}()
	firstToken := proc.firstTokenSignal()
	var firstTimer <-chan time.Time
	if firstTokenTimeout > 0 {
		timer := time.NewTimer(firstTokenTimeout)
		defer timer.Stop()
		firstTimer = timer.C
	}

	finish := func(err error) (ports.TurnResult, error) {
		if err != nil {
			if ctx.Err() != nil {
				return ports.TurnResult{}, ctx.Err()
			}
			if pctx.Err() != nil {
				return ports.TurnResult{}, typedErr("turn_timeout", 504, "turn exceeded timeout")
			}
			return ports.TurnResult{}, err
		}
		usage := ports.Usage{}
		if resp.Usage != nil {
			usage = ports.Usage{
				InputTokens:       int64(resp.Usage.InputTokens),
				OutputTokens:      int64(resp.Usage.OutputTokens),
				CachedInputTokens: int64(resp.Usage.CachedInputTokens),
				Reported:          true,
				Model:             resp.Usage.Model,
				Provider:          resp.Usage.Provider,
			}
		}
		usage.ContextUsed, usage.ContextSize = proc.contextOccupancy()
		return ports.TurnResult{
			StopReason:    resp.StopReason,
			Usage:         usage,
			OutputSummary: proc.summary(),
			ToolSequence:  proc.toolSequence(),
		}, nil
	}
	turnDeadline := func() (ports.TurnResult, error) {
		if ctx.Err() != nil {
			return ports.TurnResult{}, ctx.Err()
		}
		if turnThreshold > 0 {
			s.emitResponseAnomaly(sessionID, turnID, "turn", s.now().Sub(start), turnThreshold)
		}
		return ports.TurnResult{}, typedErr("turn_timeout", 504, "turn exceeded timeout")
	}

	firstSeen := false
	for {
		if firstSeen {
			select {
			case err := <-done:
				return finish(err)
			case <-pctx.Done():
				return turnDeadline()
			}
		}
		select {
		case err := <-done:
			return finish(err)
		case <-firstToken:
			firstSeen = true
			firstTimer = nil
		case <-firstTimer:
			// A content update may have arrived concurrently with the timer;
			// re-check before declaring a first-token timeout, so the anomaly is
			// emitted for a real miss only.
			select {
			case <-firstToken:
				firstSeen = true
				firstTimer = nil
			default:
				s.emitResponseAnomaly(sessionID, turnID, "first_token", s.now().Sub(start), firstTokenTimeout)
				return ports.TurnResult{}, typedErr("first_token_timeout", 504, "turn produced no first token within timeout")
			}
		case <-pctx.Done():
			return turnDeadline()
		}
	}
}

// emitResponseAnomaly records one deterministic response_timeout detection
// (FR-SEN9). It carries identifiers and durations only, never agent content,
// and is emitted exactly once per dimension per turn by sendPrompt.
func (s *Supervisor) emitResponseAnomaly(sessionID, turnID, dimension string, elapsed, threshold time.Duration) {
	s.emit(sessionID, turnID, "anomaly.detected", map[string]any{
		"kind":         "response_timeout",
		"session_id":   sessionID,
		"turn_id":      turnID,
		"dimension":    dimension,
		"elapsed_ms":   elapsed.Milliseconds(),
		"threshold_ms": threshold.Milliseconds(),
	})
}

// failTurn settles one failed prompt exactly as the turn state machine requires:
// cancel -> turn.cancelled, timeout -> turn.failed(turn_timeout/
// first_token_timeout), anything else -> turn.failed + failed status. A
// supervised timeout parks the session as waiting/error instead of failed, so
// the existing Sentinel tick escalates it as a blocker (FR-SEN9); an
// unsupervised timeout keeps the A1 behavior (the session returns to idle).
func (s *Supervisor) failTurn(ctx context.Context, proc *process, sessionID string, turn ports.Turn, err error) {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		s.cancelAndKill(sessionID, proc)
		_ = s.queue.Ack(context.Background(), turn.ID, ports.TurnResult{StopReason: "cancelled"})
		s.emit(sessionID, turn.ID, "turn.cancelled", nil)
	case errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		isCode(err, "turn_timeout") || isCode(err, "first_token_timeout"):
		s.cancelAndKill(sessionID, proc)
		code := "turn_timeout"
		message := "turn exceeded timeout"
		if isCode(err, "first_token_timeout") {
			code = "first_token_timeout"
			message = "turn produced no first token within timeout"
		}
		_ = s.queue.Ack(context.Background(), turn.ID, ports.TurnResult{
			Err: &ports.TypedError{Code: code, Message: message, HTTPStatus: 504},
		})
		s.emit(sessionID, turn.ID, "turn.failed", map[string]any{"code": code})
		// A timeout is not a failure for a supervised session: park it with
		// wait_reason=error so the Sentinel treats it as a hard blocker and
		// escalates per policy. The session, queue and process stay usable.
		if s.parkTimedOut(sessionID, turn.ID) {
			return
		}
		// Unsupervised: cancelAndKill already returned the session to idle.
	default:
		s.dropProcess(sessionID, proc)
		s.store.Update(sessionID, func(r *Session) { r.Status = statusFailed; r.UpdatedAt = s.now() })
		s.revokeMCPToken(sessionID)
		_ = s.queue.Ack(context.Background(), turn.ID, ports.TurnResult{Err: toTyped(err)})
		s.emit(sessionID, turn.ID, "turn.failed", map[string]any{"code": codeOfError(err)})
	}
}

// parkTimedOut parks a supervised timed-out turn as waiting/error and emits
// session.parked. ok=false means the session is not supervised and the caller
// must keep the existing (idle) timeout behavior.
func (s *Supervisor) parkTimedOut(sessionID, turnID string) bool {
	rec, ok := s.store.Get(sessionID)
	if !ok || !rec.SupervisionEnabled {
		return false
	}
	s.store.Update(sessionID, func(r *Session) {
		r.Status = statusWaiting
		r.WaitReason = waitError
		r.UpdatedAt = s.now()
	})
	s.emit(sessionID, turnID, "session.parked", map[string]any{
		"wait_reason": waitError,
		"stop_reason": "error",
	})
	return true
}

// waitError is the park reason the Sentinel maps to escalate(blocker).
const waitError = "error"

// cancelAndKill sends session/cancel, waits the grace window, then kills the
// process group and recovers the session to idle.
func (s *Supervisor) cancelAndKill(sessionID string, proc *process) {
	rec, _ := s.store.Get(sessionID)
	sid := ""
	if rec != nil {
		sid = rec.AcpSessionID
	}
	_ = proc.conn.notify("session/cancel", map[string]any{"sessionId": sid})
	select {
	case <-time.After(s.opts.CancelGrace):
	case <-proc.conn.Done():
	}
	s.dropProcess(sessionID, proc)
	proc.kill()
	s.store.Update(sessionID, func(r *Session) { r.Status = statusIdle; r.UpdatedAt = s.now() })
}

func (s *Supervisor) dropProcess(sessionID string, proc *process) {
	s.mu.Lock()
	if s.procs[sessionID] == proc {
		delete(s.procs, sessionID)
	}
	s.mu.Unlock()
}

// ensureProcess returns the live process or resumes a suspended session. It
// never creates a new session: without an acp_session_id it fails explicitly.
// When MCP injection is configured it mints a fresh session-scoped credential,
// sends the same acp_prod server set on session/resume (or session/load), and
// fails closed if the adapter or agent cannot carry mcpServers.
func (s *Supervisor) ensureProcess(ctx context.Context, sessionID string) (*process, error) {
	s.mu.Lock()
	proc := s.procs[sessionID]
	s.mu.Unlock()
	if proc != nil {
		return proc, nil
	}

	rec, ok := s.store.Get(sessionID)
	if !ok {
		return nil, typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return nil, typedErr("session_closed", 409, "session is closed")
	}
	if rec.AcpSessionID == "" {
		return nil, typedErr("session_not_resumable", 409, "session has no acp_session_id")
	}
	spec := ports.SessionSpec{
		WorkspaceID:        rec.WorkspaceID,
		EnvironmentID:      rec.EnvironmentID,
		AgentKey:           rec.AgentKey,
		Mode:               rec.Mode,
		Workdir:            rec.Workdir,
		PermissionPolicy:   rec.PermissionPolicy,
		SupervisionEnabled: rec.SupervisionEnabled,
	}

	injectMCP := s.opts.MCPServers != nil
	var (
		mcpResume  ports.MCPResumeAdapter
		mcpServers []map[string]any
	)
	if injectMCP {
		var supported bool
		mcpResume, supported = s.adapter.(ports.MCPResumeAdapter)
		if !supported {
			// Fail closed: an adapter that cannot carry mcpServers on
			// resume/load must not silently resume without the server. Release
			// any old credential too; this session cannot be resumed usefully.
			s.failMCPResume(sessionID)
			return nil, typedErr("agent_handshake_failed", 502, "agent adapter does not support mcp servers on resume")
		}
		// A resumed session gets a new credential: never reuse the old token.
		s.revokeMCPToken(sessionID)
		// The durable row must not look failed/closed while the token store
		// mints; the session is between processes during resume.
		s.store.Update(sessionID, func(r *Session) { r.Status = statusProvisioning; r.UpdatedAt = s.now() })
		servers, err := s.opts.MCPServers(ctx, sessionID, spec)
		if err != nil {
			s.failMCPResume(sessionID)
			// A typed handshake error, never a silent resume without the server.
			return nil, typedErr("agent_handshake_failed", 502, "session/resume: mcp servers: "+err.Error())
		}
		mcpServers = servers
	}

	proc, err := s.launch(ctx, sessionID, s.opts.AgentSpec(spec))
	if err != nil {
		if injectMCP {
			s.failMCPResume(sessionID)
		}
		return nil, err
	}
	caps, err := s.adapter.Negotiate(ctx, proc.conn)
	if err != nil {
		proc.kill()
		if injectMCP {
			s.failMCPResume(sessionID)
		}
		return nil, err
	}
	proc.configOptions = caps.ConfigOptions
	if injectMCP {
		if err := mcpResume.ResumeWithMCP(ctx, proc.conn, rec.AcpSessionID, rec.Workdir, 0, mcpServers); err != nil {
			proc.kill()
			s.failMCPResume(sessionID)
			return nil, mcpResumeError(err)
		}
		if len(mcpServers) > 0 {
			s.markMCPMint(sessionID)
		}
	} else if err := s.adapter.Resume(ctx, proc.conn, rec.AcpSessionID, rec.Workdir, 0); err != nil {
		proc.kill()
		return nil, err
	}
	s.mu.Lock()
	s.procs[sessionID] = proc
	s.mu.Unlock()
	s.store.Update(sessionID, func(r *Session) { r.Status = statusIdle; r.UpdatedAt = s.now() })
	if injectMCP {
		// Mirror the active status after the resume mint replaced the row's
		// provisioning state; otherwise a long turn would leave the durable row
		// looking provisioning for its whole duration.
		s.notifyState(sessionID)
	}
	return proc, nil
}

// failMCPResume marks the session failed and releases any credential minted for
// (or still held by) the failed MCP resume. It is used only when MCPServers is
// configured, so the nil seam keeps its historical resume status handling.
func (s *Supervisor) failMCPResume(sessionID string) {
	s.store.Update(sessionID, func(r *Session) { r.Status = statusFailed; r.UpdatedAt = s.now() })
	s.revokeMCPToken(sessionID)
	// Persist the failure so the resume mint's provisioning row can never be
	// left looking active.
	s.notifyState(sessionID)
}

// mcpResumeError maps an adapter resume/load failure to a typed error without
// echoing the agent's message: the request carried a session-scoped credential
// and a chatty agent could quote it back.
func mcpResumeError(err error) error {
	var pe *ports.Error
	if errors.As(err, &pe) && pe.Code == "session_not_resumable" {
		return typedErr("session_not_resumable", 409, "agent rejected mcp servers on resume/load")
	}
	return typedErr("agent_handshake_failed", 502, "agent failed to resume with mcp servers")
}

// Cancel terminates the named running turn.
func (s *Supervisor) Cancel(ctx context.Context, turnID string) error {
	s.mu.Lock()
	cancel := s.cancels[turnID]
	s.mu.Unlock()
	if cancel == nil {
		return typedErr("turn_not_cancellable", 409, "turn "+turnID+" is not running")
	}
	cancel()
	return nil
}

// Resume re-establishes a suspended/failed session's process (never a new one).
func (s *Supervisor) Resume(ctx context.Context, sessionID string) error {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return typedErr("session_closed", 409, "session is closed")
	}
	actx, cancel := bounded.WithTimeout(ctx, s.opts.OpTimeout)
	defer cancel()
	if _, err := s.ensureProcess(actx, sessionID); err != nil {
		s.store.Update(sessionID, func(r *Session) { r.Status = statusFailed; r.UpdatedAt = s.now() })
		s.revokeMCPToken(sessionID)
		return err
	}
	s.store.Update(sessionID, func(r *Session) { r.Status = statusIdle; r.UpdatedAt = s.now() })
	s.emit(sessionID, "", "session.resumed", nil)
	return nil
}

// SetConfigOption applies one ACP session/set_config_option on the session's
// resident connection. A suspended session is resumed first through the normal
// session/resume path, never recreated. Unsupported capability and rejected
// options surface as typed 422 errors and deliberately leave the session status
// and process untouched, so the agent stays usable after a rejected option.
func (s *Supervisor) SetConfigOption(ctx context.Context, sessionID, configID string, value any) (ports.ConfigOptionResult, error) {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return ports.ConfigOptionResult{}, typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return ports.ConfigOptionResult{}, typedErr("session_closed", 409, "session is closed")
	}
	actx, cancel := bounded.WithTimeout(ctx, s.opts.OpTimeout)
	defer cancel()
	proc, err := s.ensureProcess(actx, sessionID)
	if err != nil {
		return ports.ConfigOptionResult{}, err
	}
	if !proc.configOptions {
		return ports.ConfigOptionResult{}, typedErr("agent_capability_missing", 422, "agent does not advertise configOptions")
	}
	var res struct {
		ConfigOptions []map[string]any `json:"configOptions"`
	}
	params := map[string]any{
		"sessionId": rec.AcpSessionID,
		"configId":  configID,
		"value":     value,
	}
	if err := proc.conn.Call(actx, "session/set_config_option", params, &res); err != nil {
		return ports.ConfigOptionResult{}, configOptionError(err)
	}
	return ports.ConfigOptionResult{ConfigOptions: res.ConfigOptions}, nil
}

// Suspend reclaims the process while keeping the session resumable (idle_ttl
// path). It refuses while a turn is active.
func (s *Supervisor) Suspend(ctx context.Context, sessionID string) error {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return typedErr("session_closed", 409, "session is closed")
	}
	s.mu.Lock()
	active := s.active[sessionID]
	proc := s.procs[sessionID]
	delete(s.procs, sessionID)
	s.mu.Unlock()
	if active != "" {
		if proc != nil {
			s.mu.Lock()
			s.procs[sessionID] = proc
			s.mu.Unlock()
		}
		return typedErr("session_busy", 409, "session has a running turn")
	}
	if proc != nil {
		proc.kill()
	}
	s.store.Update(sessionID, func(r *Session) { r.Status = statusSuspended; r.UpdatedAt = s.now() })
	s.emit(sessionID, "", "session.suspended", nil)
	return nil
}

// Close terminates the process group and marks the session closed.
func (s *Supervisor) Close(ctx context.Context, sessionID string) error {
	if _, ok := s.store.Get(sessionID); !ok {
		return typedErr("session_not_found", 404, "session "+sessionID)
	}
	s.mu.Lock()
	turnID := s.active[sessionID]
	cancel := s.cancels[turnID]
	proc := s.procs[sessionID]
	delete(s.procs, sessionID)
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if proc != nil {
		proc.kill()
	}
	s.store.Close(sessionID)
	s.emit(sessionID, "", "session.closed", nil)
	// The session is terminal: release its scoped MCP credential. Lookup also
	// rejects closed sessions, so this is defense in depth, not the only gate.
	s.revokeMCPToken(sessionID)
	return nil
}

// Snapshot reports the session projection.
func (s *Supervisor) Snapshot(ctx context.Context, sessionID string) (ports.SessionSnapshot, error) {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return ports.SessionSnapshot{}, typedErr("session_not_found", 404, "session "+sessionID)
	}
	depth, _ := s.queue.Depth(ctx, sessionID)
	return ports.SessionSnapshot{
		SessionID:  sessionID,
		Status:     rec.Status,
		WaitReason: rec.WaitReason,
		Depth:      depth,
		Usage:      rec.Usage,
	}, nil
}

// SessionScope reports the (workspace, environment) owning a session so the
// access plane can reject cross-tenant by-id reads/writes with 404 (D1).
func (s *Supervisor) SessionScope(_ context.Context, sessionID string) (ports.EnvScope, bool) {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return ports.EnvScope{}, false
	}
	return ports.EnvScope{WorkspaceID: rec.WorkspaceID, EnvironmentID: rec.EnvironmentID}, true
}

// TurnScope reports the (workspace, environment) owning the session a turn
// belongs to. A turn maps back to its session only while it is running; once it
// settles the durable turn row is the cross-restart record, not this map.
func (s *Supervisor) TurnScope(ctx context.Context, turnID string) (ports.EnvScope, bool) {
	s.mu.Lock()
	var sid string
	for session, tid := range s.active {
		if tid == turnID {
			sid = session
			break
		}
	}
	s.mu.Unlock()
	if sid == "" {
		return ports.EnvScope{}, false
	}
	return s.SessionScope(ctx, sid)
}

// Complete records a completion declaration. In-turn declarations are applied
// only after the turn succeeds; out-of-turn declarations apply immediately.
func (s *Supervisor) Complete(ctx context.Context, sessionID string, decl ports.CompletionDecl) error {
	if _, ok := s.store.Get(sessionID); !ok {
		return typedErr("session_not_found", 404, "session "+sessionID)
	}
	s.mu.Lock()
	active := s.active[sessionID]
	s.mu.Unlock()
	if active != "" {
		s.store.Update(sessionID, func(r *Session) { r.CompletionPendingTurnID = active })
		return nil
	}
	now := s.now()
	s.store.Update(sessionID, func(r *Session) { r.CompletedAt = &now; r.UpdatedAt = s.now() })
	return nil
}

// Park moves an idle session to status=waiting with a reason so the Sentinel
// treats it as a park candidate (docs/15 §2). It is the explicit human/policy
// park source; supervised sessions also park automatically at turn end. Parking
// while a turn is running is refused (park is a between-turns state).
func (s *Supervisor) Park(ctx context.Context, sessionID, waitReason string) error {
	rec, ok := s.store.Get(sessionID)
	if !ok {
		return typedErr("session_not_found", 404, "session "+sessionID)
	}
	if rec.Closed {
		return typedErr("session_closed", 409, "session "+sessionID+" is closed")
	}
	s.mu.Lock()
	active := s.active[sessionID]
	s.mu.Unlock()
	if active != "" {
		return typedErr("session_busy", 409, "session has a running turn")
	}
	reason := normalizeWaitReason(waitReason)
	s.store.Update(sessionID, func(r *Session) {
		r.Status = statusWaiting
		r.WaitReason = reason
		r.UpdatedAt = s.now()
	})
	s.emit(sessionID, "", "session.parked", map[string]any{"wait_reason": reason})
	s.notifyState(sessionID)
	return nil
}

// notifyState invokes the durable-mirror hook (if any) under a bounded context.
// It never propagates an error: a failed mirror must not fail a completed turn.
func (s *Supervisor) notifyState(sessionID string) {
	if s.opts.OnStateChange == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.opts.OnStateChange(ctx, sessionID)
}

// notifyTurnQueued persists the durable turn row before the worker can claim
// the turn. The hook runs synchronously in Prompt; the context is detached from
// a caller cancellation so an already-enqueued turn still gets its row.
func (s *Supervisor) notifyTurnQueued(ctx context.Context, sessionID string, turnID ports.TurnID, in ports.TurnInput) {
	if s.opts.OnTurnQueued == nil {
		return
	}
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	s.opts.OnTurnQueued(qctx, sessionID, string(turnID), in)
}

// notifyTurnEnd persists the completed turn's output/tool sequence through the
// composition-root hook under a bounded context. It never propagates an error.
func (s *Supervisor) notifyTurnEnd(sessionID, turnID string, res ports.TurnResult) {
	if s.opts.OnTurnEnd == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.opts.OnTurnEnd(ctx, sessionID, turnID, res)
}

// waitReasonForStop maps an ACP stop reason to the park wait_reason the Sentinel
// evaluates (docs/15 §6). refusal/error are hard blockers (deterministic
// escalate); everything else is an ambiguous park left to the classifier.
func waitReasonForStop(stop string) string {
	switch stop {
	case "refusal":
		return "blocker"
	case "error":
		return "error"
	default: // end_turn, max_tokens, max_turn_requests, cancelled, ""
		return "supervision"
	}
}

// normalizeWaitReason defaults an empty reason to ask_user (a human parking an
// agent that is asking a question).
func normalizeWaitReason(reason string) string {
	if reason == "" {
		return "ask_user"
	}
	return reason
}

// AwaitIdle blocks until no turn is queued or in flight for the session
// (diagnostic helper; not part of the port).
func (s *Supervisor) AwaitIdle(ctx context.Context, sessionID string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	// Require several consecutive idle observations: this closes the tiny
	// window where a worker has Claimed (depth 0) but not yet marked in-flight.
	const stable = 3
	idle := 0
	for {
		depth, _ := s.queue.Depth(ctx, sessionID)
		s.mu.Lock()
		busy := s.inflight[sessionID]
		active := s.active[sessionID]
		s.mu.Unlock()
		if depth == 0 && busy == 0 && active == "" {
			idle++
			if idle >= stable {
				return nil
			}
		} else {
			idle = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ActiveTurn reports the currently running turn for a session, if any
// (diagnostic helper).
func (s *Supervisor) ActiveTurn(sessionID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.active[sessionID]
	return id, ok
}

// Shutdown gracefully drains the supervisor. It stops accepting new work, kills
// resident processes so any blocked sendPrompt unblocks immediately, then waits
// (bounded by DrainTimeout) for in-flight turns to reach a terminal state. Only
// after that does it return, so the composition root can close the database
// without losing a turn.cancelled/turn.failed event. A worker that does not
// converge within the bound has its turn force-failed (code drain_timeout) so an
// abandoned turn is never silently dropped (D7).
func (s *Supervisor) Shutdown() {
	// Stop the reclaim janitor before draining: no reclaim sweep may race the
	// shutdown drain or touch the store after the composition root closes it.
	s.stopJanitor()
	// Stop accepting new work; reject any concurrent kick.
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.rootCancel()

	// Kill processes to unblock in-flight reads; their sends fail fast and
	// converge to a cancelled terminal state.
	s.killAllProcesses()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(s.opts.DrainTimeout):
		s.failAbandonedTurns()
	}
	// The processes that could use session-scoped MCP credentials are gone.
	// Release every outstanding token now, while the composition root's database
	// is still open (Runtime.Close calls Shutdown before DB.Close).
	s.revokeAllMCPTokens()
}

// markMCPMint records that sessionID carries an injected credential to release.
func (s *Supervisor) markMCPMint(sessionID string) {
	s.mu.Lock()
	s.mcpMints[sessionID] = struct{}{}
	s.mu.Unlock()
}

// revokeMCPToken releases the session's credential exactly once from the
// supervisor's view. The callback itself must be idempotent, so an Ensure
// failure before the mint was recorded still releases a half-created token.
func (s *Supervisor) revokeMCPToken(sessionID string) {
	if s.opts.RevokeMCPToken == nil {
		return
	}
	s.mu.Lock()
	delete(s.mcpMints, sessionID)
	s.mu.Unlock()
	// Always call through: a provisioning failure can leave a token minted
	// before the failure was observable here, and revoke is idempotent.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	s.opts.RevokeMCPToken(ctx, sessionID)
}

// revokeAllMCPTokens releases every credential still tracked at shutdown.
func (s *Supervisor) revokeAllMCPTokens() {
	if s.opts.RevokeMCPToken == nil {
		return
	}
	s.mu.Lock()
	ids := make([]string, 0, len(s.mcpMints))
	for id := range s.mcpMints {
		ids = append(ids, id)
	}
	s.mcpMints = make(map[string]struct{})
	s.mu.Unlock()
	for _, id := range ids {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		s.opts.RevokeMCPToken(ctx, id)
		cancel()
	}
}

// killAllProcesses kills and forgets every resident process under the lock.
func (s *Supervisor) killAllProcesses() []*process {
	s.mu.Lock()
	procs := make([]*process, 0, len(s.procs))
	for _, p := range s.procs {
		procs = append(procs, p)
	}
	s.procs = make(map[string]*process)
	s.mu.Unlock()
	for _, p := range procs {
		p.kill()
	}
	return procs
}

// failAbandonedTurns marks every still-active turn as explicitly failed so a
// worker that exceeded DrainTimeout is not lost. Ack is idempotent, so a straggler
// that later converges cannot clobber this terminal state.
func (s *Supervisor) failAbandonedTurns() {
	s.mu.Lock()
	active := make(map[string]string, len(s.active))
	for sid, tid := range s.active {
		active[sid] = tid
	}
	s.mu.Unlock()

	for sid, tid := range active {
		_ = s.queue.Ack(context.Background(), tid, ports.TurnResult{
			Err: &ports.TypedError{Code: "drain_timeout", Message: "turn abandoned during shutdown", HTTPStatus: 503},
		})
		s.emit(sid, tid, "turn.failed", map[string]any{"code": "drain_timeout"})
		s.store.Update(sid, func(r *Session) { r.Status = statusFailed; r.UpdatedAt = s.now() })
		s.revokeMCPToken(sid)
		s.notifyState(sid)
	}
	// Kill anything still resident after the bound (defensive; usually empty).
	s.killAllProcesses()
}

// ProcessGroupID returns the live process-group id for a session, or 0.
// Diagnostic helper for the A1-5 orphan assertion.
func (s *Supervisor) ProcessGroupID(sessionID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if proc := s.procs[sessionID]; proc != nil {
		return proc.pgid
	}
	return 0
}

func addUsage(a, b ports.Usage) ports.Usage {
	out := ports.Usage{
		InputTokens:       a.InputTokens + b.InputTokens,
		OutputTokens:      a.OutputTokens + b.OutputTokens,
		CachedInputTokens: a.CachedInputTokens + b.CachedInputTokens,
		ActiveMinutes:     a.ActiveMinutes + b.ActiveMinutes,
		Turns:             a.Turns + b.Turns + 1,
		CostUSD:           a.CostUSD + b.CostUSD,
		CostStatus:        b.CostStatus,
		Currency:          b.Currency,
		Reported:          a.Reported || b.Reported,
		Model:             a.Model,
		Provider:          a.Provider,
		ContextUsed:       a.ContextUsed,
		ContextSize:       a.ContextSize,
	}
	if b.Model != "" {
		out.Model = b.Model
	}
	if b.Provider != "" {
		out.Provider = b.Provider
	}
	if b.ContextSize > 0 {
		out.ContextUsed, out.ContextSize = b.ContextUsed, b.ContextSize
	}
	return out
}

// contextOccupancy returns the last ACP usage_update context occupancy, which
// is recorded separately from billable tokens.
func (p *process) contextOccupancy() (int64, int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.contextUsed, p.contextSize
}

func typedErr(code string, status int, msg string) *ports.Error {
	return &ports.Error{Code: code, HTTPStatus: status, Message: msg}
}

// configOptionError maps an agent's session/set_config_option failure to a
// structured client error. -32601 means the method is unavailable and -32602
// means the option/value was rejected; both are 422 because the caller can fix
// the request. Other failures are upstream 502s. The agent's raw message is not
// echoed (values may be operator-supplied), and the supervisor never mutates
// the session on this path.
func configOptionError(err error) error {
	var re interface{ RPCErrorCode() int }
	if errors.As(err, &re) {
		switch re.RPCErrorCode() {
		case -32601:
			return typedErr("agent_capability_missing", 422, "agent does not support session/set_config_option")
		case -32602:
			return typedErr("config_option_unsupported", 422, "agent rejected the config option")
		}
	}
	return typedErr("agent_config_option_failed", 502, "session/set_config_option failed")
}

func toTyped(err error) *ports.TypedError {
	var pe *ports.Error
	if errors.As(err, &pe) {
		return &ports.TypedError{Code: pe.Code, Message: pe.Message, HTTPStatus: pe.HTTPStatus}
	}
	return &ports.TypedError{Code: "agent_crashed", Message: err.Error(), HTTPStatus: 502}
}

func isCode(err error, code string) bool {
	var pe *ports.Error
	return errors.As(err, &pe) && pe.Code == code
}

var sessMu sync.Mutex
var sessSeq int64

func newSessionID() string {
	sessMu.Lock()
	sessSeq++
	n := sessSeq
	sessMu.Unlock()
	return "sess_" + strconv.FormatInt(n, 10)
}
