// Package fakeagent is a scriptable, deterministic ACP agent used by A0
// baseline tests and by the A1 AgentAdapter/supervisor tests.
//
// Wire format: JSON-RPC 2.0 over a byte stream, one JSON value per line
// (newline-delimited), matching the Agent Client Protocol (ACP) stdio framing.
// Supported requests: initialize, session/new, session/prompt. Any other method
// — including fs/*, terminal/* and authenticate — returns JSON-RPC -32601
// (method not found), per FR-S9 / A0-5.
package fakeagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultProtocolVersion is the stable ACP wire version the fake agent speaks
// when Server.ProtocolVersion is unset.
const DefaultProtocolVersion = 1

// ErrMethodNotFound is the JSON-RPC -32601 sentinel for client-side use.
var ErrMethodNotFound = &RPCError{Code: -32601, Message: "method not found"}

// ErrInvalidParams is the JSON-RPC -32602 sentinel. Real opcteam requires
// session/new to carry an mcpServers array (even empty); returning this when the
// field is absent keeps the fake faithful to that wire contract (W-ACP-MCP).
var ErrInvalidParams = &RPCError{Code: -32602, Message: "Invalid params"}

// ErrCrashed is returned by Serve when CrashOnPrompt consumes a prompt that
// carries the crash sentinel. The caller (a test helper process) exits non-zero
// to simulate an agent process dying mid-turn.
var ErrCrashed = errors.New("fake agent: simulated crash on prompt")

// RPCError is a JSON-RPC error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return e.Message }

// PromptResult is one scripted response to session/prompt.
type PromptResult struct {
	StopReason   string
	OutputText   string
	InputTokens  int
	OutputTokens int

	// PermissionKind, when set, makes the agent issue one
	// session/request_permission (with this ACP tool kind) before answering the
	// prompt, so a supervisor's permission decision path can be exercised.
	PermissionKind string
}

// Server is a scriptable fake ACP agent.
type Server struct {
	// Script is consumed in order by successive session/prompt calls. When
	// exhausted, a default end_turn response is used.
	Script []PromptResult

	// RepeatScript repeats the last scripted prompt result once the script is
	// exhausted, so acceptance can observe consecutive identical responses.
	RepeatScript bool

	// EchoPrompt answers with the prompt text (instead of the scripted output).
	// Combined with ToolSequence it produces distinct assistant texts over an
	// identical tool-call sequence, isolating the tool loop-breaker path.
	EchoPrompt bool

	// ToolSequence, when non-empty, emits one ACP tool_call session/update per
	// entry before the assistant message, so the runtime can persist the
	// per-turn tool-call sequence.
	ToolSequence []string

	// SupportResume enables session/resume; when false the method replies
	// JSON-RPC -32601 exactly like an agent without resume support.
	SupportResume bool
	// SupportResumeMCP enables mcpServers on session/resume. When false, a
	// resume carrying the field still replies -32602 (invalid params), matching
	// an agent that supports resume but not MCP re-injection.
	SupportResumeMCP bool
	// SupportLoad enables session/load; when false it replies -32601.
	SupportLoad bool
	// SupportLoadMCP is the session/load equivalent of SupportResumeMCP.
	SupportLoadMCP bool
	// SupportConfigOptions advertises agentCapabilities.configOptions and answers
	// session/set_config_option. When false, both the capability and the method
	// are absent (the request replies -32601), matching an agent without config
	// options.
	SupportConfigOptions bool
	// ProtocolVersion is the ACP protocolVersion reported in the initialize
	// result. Zero means DefaultProtocolVersion (v1). Set it to 2 to model a v2
	// Preview agent, or to an unsupported value to exercise mismatch handling.
	ProtocolVersion int
	// InitializeUnknownFields adds forward-compatibility surface to the
	// initialize result: a top-level _meta object, an unknown top-level field,
	// and an unknown agentCapabilities entry. A conforming client must ignore
	// all of them.
	InitializeUnknownFields bool
	// ConfigCapturePath, when set, appends every accepted
	// session/set_config_option params object as one JSON line.
	ConfigCapturePath string
	// PromptDelay simulates work inside session/prompt before responding, so a
	// supervisor can exercise cancel/timeout/kill paths deterministically.
	PromptDelay time.Duration
	// ContextUsed/ContextSize, when ContextSize > 0, emit one ACP
	// usage_update (context occupancy) during the prompt — separate from
	// billable token usage.
	ContextUsed int64
	ContextSize int64

	// OmitUsage simulates an agent that does not report token usage at all
	// (its session/prompt response has no usage field), so the runtime must
	// account the turn as "unreported", never as zero consumption.
	OmitUsage bool

	// FirstTokenDelay, when > 0, holds back the first content-bearing
	// session/update (tool_call or agent_message_chunk) by that long before
	// PromptDelay continues to the prompt response. It models a slow model that has
	// produced nothing yet, so the response_timeout detector's first-token bound
	// can be exercised (FR-SEN9). Zero keeps the previous single-delay behavior.
	FirstTokenDelay time.Duration

	// CapturePath, when set, appends every session/new params object as one JSON
	// line. Tests use it to assert the injected mcpServers payload (including
	// credentials the fake agent must never echo anywhere else).
	CapturePath string

	// CaptureResumePath / CaptureLoadPath do the same for session/resume and
	// session/load, so resume re-injection can be asserted without exposing
	// credentials through any response.
	CaptureResumePath string
	CaptureLoadPath   string

	// CrashOnPrompt makes Serve return ErrCrashed (without writing a response)
	// when a prompt's text contains the crashMarker. Only prompts carrying the
	// marker crash, so a resumed process can still serve later turns.
	CrashOnPrompt bool

	mu           sync.Mutex
	promptIdx    int
	sessionNo    int
	configValues map[string]any
	probed       bool

	// CaptureFramesPath, when set, appends every inbound request frame as one
	// JSON line: {"pid":N,"method":"...","bytes":N,"newline":true,"raw":"..."}.
	// raw is the exact wire line without its trailing newline, so acceptance
	// can prove newline-delimited JSON framing rather than infer it.
	CaptureFramesPath string

	// RequireNDJSON makes Serve read newline-delimited JSON: every inbound
	// message must be exactly one JSON value on its own newline-terminated line.
	RequireNDJSON bool

	// ProbeClientPath, when set, makes the agent issue unsupported client
	// method requests on the first session/prompt (inside a live turn) and
	// record each JSON-RPC response as one JSON line. It proves the client
	// advertises no fs/*, terminal/* or auth capabilities and rejects them
	// with -32601 without disturbing the turn in flight.
	ProbeClientPath string

	// ProbeMethods overrides the default unsupported client-method list.
	ProbeMethods []string

	// Stderr receives simulated agent log output. Nil discards it.
	Stderr io.Writer

	// StderrFloodBytes, when > 0, makes a prompt containing stderrFloodMarker
	// write that many bytes to Stderr before answering, so a supervisor's
	// bounded stderr drain can be exercised without blocking the frame stream.
	StderrFloodBytes int

	// FaultOnPrompt injects a wire fault when a prompt contains faultMarker:
	// "malformed" writes a truncated JSON object and exits; "oversized" writes
	// one large valid notification before answering normally.
	FaultOnPrompt string

	// OversizedBytes is the oversized notification payload size (default 4MiB).
	OversizedBytes int
}

// New returns a fake agent with a deterministic default script.
func New() *Server {
	return &Server{
		Script: []PromptResult{
			{StopReason: "end_turn", OutputText: "fake reply", InputTokens: 1, OutputTokens: 2},
		},
		configValues: map[string]any{},
	}
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

func (s *Server) nextPrompt() PromptResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.promptIdx < len(s.Script) {
		r := s.Script[s.promptIdx]
		s.promptIdx++
		return r
	}
	if s.RepeatScript && len(s.Script) > 0 {
		return s.Script[len(s.Script)-1]
	}
	return PromptResult{StopReason: "end_turn", OutputText: "", InputTokens: 0, OutputTokens: 0}
}

// promptText flattens the ACP text parts of one session/prompt.
func promptText(raw json.RawMessage) string {
	var p struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return ""
	}
	var b strings.Builder
	for _, part := range p.Prompt {
		b.WriteString(part.Text)
	}
	return b.String()
}

// toolCallUpdates builds one tool_call session/update per configured tool.
func toolCallUpdates(sessionID string, tools []string) []any {
	out := make([]any, 0, len(tools))
	for i, name := range tools {
		out = append(out, map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": sessionID,
				"update": map[string]any{
					"sessionUpdate": "tool_call",
					"toolCall": map[string]any{
						"toolCallId": "tc_" + strconv.Itoa(i+1),
						"title":      name,
						"kind":       "other",
						"status":     "pending",
					},
				},
			},
		})
	}
	return out
}

// replyProtocolVersion reports the version this fake selects in initialize.
func (s *Server) replyProtocolVersion() int {
	if s.ProtocolVersion == 0 {
		return DefaultProtocolVersion
	}
	return s.ProtocolVersion
}

func (s *Server) newSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionNo++
	return "sess_fake_" + strconv.Itoa(s.sessionNo)
}

// captureNewSession appends the raw session/new params for test assertions.
// Capture is best-effort: a missing path or write error never changes the
// protocol response.
func (s *Server) captureNewSession(params json.RawMessage) {
	s.captureParams(s.CapturePath, params)
}

// captureParams appends one raw params object as a JSON line.
func (s *Server) captureParams(path string, params json.RawMessage) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	line := append(append([]byte(nil), params...), '\n')
	_, _ = f.Write(line)
}

// frameSource reads one inbound message and, in NDJSON mode, the exact raw line
// (without its trailing newline) plus whether the frame was newline terminated.
type frameSource func() (rpcMessage, []byte, bool, error)

// Serve reads requests until EOF or ctx cancellation, writing responses.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	enc := json.NewEncoder(w)
	var next frameSource
	if s.RequireNDJSON {
		br := bufio.NewReader(r)
		next = func() (rpcMessage, []byte, bool, error) {
			line, err := br.ReadBytes('\n')
			if err != nil {
				if len(line) == 0 {
					return rpcMessage{}, nil, false, err
				}
				return rpcMessage{}, line, false, err
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				return rpcMessage{}, line, true, fmt.Errorf("fake agent: empty NDJSON frame")
			}
			var msg rpcMessage
			if err := json.Unmarshal(trimmed, &msg); err != nil {
				return rpcMessage{}, line, true, fmt.Errorf("fake agent: invalid NDJSON frame: %w", err)
			}
			return msg, bytes.TrimSuffix(line, []byte("\n")), true, nil
		}
	} else {
		dec := json.NewDecoder(r)
		next = func() (rpcMessage, []byte, bool, error) {
			var msg rpcMessage
			err := dec.Decode(&msg)
			return msg, nil, false, err
		}
	}
	return s.serve(ctx, enc, w, next)
}

func (s *Server) serve(ctx context.Context, enc *json.Encoder, w io.Writer, next frameSource) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		msg, raw, newline, err := next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if s.CaptureFramesPath != "" && raw != nil {
			s.captureFrame(msg.Method, raw, newline)
		}
		if s.ProbeClientPath != "" && msg.Method == "session/prompt" && !s.probed {
			s.probed = true
			s.probeClient(enc, next)
		}
		if s.FaultOnPrompt != "" && msg.Method == "session/prompt" && promptContains(msg.Params, faultMarker) {
			switch s.FaultOnPrompt {
			case "malformed":
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`)
				return nil
			case "oversized":
				if err := s.writeOversized(enc, msg.Params); err != nil {
					return err
				}
			}
		}
		if s.StderrFloodBytes > 0 && msg.Method == "session/prompt" && promptContains(msg.Params, stderrFloodMarker) {
			if err := writeFlood(s.Stderr, s.StderrFloodBytes); err != nil {
				return err
			}
		}
		if s.CrashOnPrompt && msg.Method == "session/prompt" && promptHasMarker(msg.Params) {
			return ErrCrashed
		}
		if msg.Method == "session/prompt" {
			// Prompt timing is streamed (first token, then the response), so it
			// is written here rather than through the generic notifs+resp path.
			if err := s.servePrompt(enc, msg); err != nil {
				return err
			}
			continue
		}
		resp, notifs := s.handle(msg)
		for _, n := range notifs {
			if err := enc.Encode(n); err != nil {
				return err
			}
		}
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
}

// captureFrame appends one inbound frame with its exact wire bytes so
// acceptance can assert one JSON value per newline-terminated line.
func (s *Server) captureFrame(method string, raw []byte, newline bool) {
	record, err := json.Marshal(map[string]any{
		"pid":     os.Getpid(),
		"method":  method,
		"bytes":   len(raw),
		"newline": newline,
		"raw":     string(raw),
	})
	if err != nil {
		return
	}
	s.appendLine(s.CaptureFramesPath, record)
}

// probeClient sends unsupported client-method requests to the supervisor and
// records each JSON-RPC error response. It runs before the initialize reply so
// no session/new request can interleave with the probes.
func (s *Server) probeClient(enc *json.Encoder, next frameSource) {
	methods := s.ProbeMethods
	if len(methods) == 0 {
		methods = []string{
			"fs/read_text_file", "fs/write_text_file",
			"terminal/create", "terminal/output", "terminal/kill",
			"auth/login", "authenticate", "logout", "auth/logout",
		}
	}
	pending := make(map[string]string, len(methods))
	for i, method := range methods {
		id := "probe-" + strconv.Itoa(i+1)
		pending[id] = method
		req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": map[string]any{}}
		if err := enc.Encode(req); err != nil {
			s.recordProbe(method, id, err.Error())
			return
		}
	}
	for len(pending) > 0 {
		msg, _, _, err := next()
		if err != nil {
			for id, method := range pending {
				s.recordProbe(method, id, err.Error())
			}
			return
		}
		if msg.Method != "" {
			continue
		}
		key := strings.Trim(string(msg.ID), `"`)
		method, ok := pending[key]
		if !ok {
			continue
		}
		delete(pending, key)
		probe := &probeResult{pid: os.Getpid(), method: method, requestID: key}
		if msg.Error != nil {
			probe.error = msg.Error
		} else if len(msg.Result) > 0 {
			probe.result = json.RawMessage(msg.Result)
		}
		s.appendProbe(probe)
	}
}

type probeResult struct {
	pid       int
	method    string
	requestID string
	result    json.RawMessage
	error     *RPCError
}

func (s *Server) recordProbe(method, id, readErr string) {
	s.appendProbe(&probeResult{pid: os.Getpid(), method: method, requestID: id, error: &RPCError{Code: 0, Message: readErr}})
}

func (s *Server) appendProbe(p *probeResult) {
	record := map[string]any{"pid": p.pid, "method": p.method, "request_id": p.requestID}
	if p.error != nil {
		record["error"] = p.error
	} else if len(p.result) > 0 {
		record["result"] = p.result
	} else {
		record["result"] = nil
	}
	line, err := json.Marshal(record)
	if err != nil {
		return
	}
	s.appendLine(s.ProbeClientPath, line)
}

func (s *Server) writeOversized(enc *json.Encoder, raw json.RawMessage) error {
	size := s.OversizedBytes
	if size <= 0 {
		size = 4 << 20
	}
	sessionID := paramsString(raw, "sessionId")
	text := strings.Repeat("x", size)
	return enc.Encode(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": text},
			},
		},
	})
}

func (s *Server) appendLine(path string, line []byte) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

func writeFlood(w io.Writer, n int) error {
	if w == nil || n <= 0 {
		return nil
	}
	chunk := bytes.Repeat([]byte("agent-stderr-line\n"), 64)
	for n > 0 {
		size := len(chunk)
		if n < size {
			size = n
		}
		if _, err := w.Write(chunk[:size]); err != nil {
			return err
		}
		n -= size
	}
	return nil
}

// servePrompt answers one session/prompt with realistic streaming: the first
// content-bearing update (tool_call or agent_message_chunk) is written after
// FirstTokenDelay, then PromptDelay models the remaining work before the prompt
// response. With FirstTokenDelay=0 every notification and the response are
// written after PromptDelay, exactly as before.
func (s *Server) servePrompt(enc *json.Encoder, msg rpcMessage) error {
	pr := s.nextPrompt()
	sessionID := paramsString(msg.Params, "sessionId")
	if s.EchoPrompt {
		pr.OutputText = promptText(msg.Params)
	}
	notifs := toolCallUpdates(sessionID, s.ToolSequence)
	if s.ContextSize > 0 {
		notifs = append(notifs, map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params": map[string]any{
				"sessionId": sessionID,
				"update": map[string]any{
					"sessionUpdate": "usage_update",
					"used":          s.ContextUsed,
					"size":          s.ContextSize,
				},
			},
		})
	}
	notifs = append(notifs, map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": sessionID,
			"update": map[string]any{
				"sessionUpdate": "agent_message_chunk",
				"content":       map[string]any{"type": "text", "text": pr.OutputText},
			},
		},
	})
	if pr.PermissionKind != "" {
		notifs = append(notifs, permissionRequest(sessionID, pr.PermissionKind))
	}
	if s.FirstTokenDelay > 0 {
		time.Sleep(s.FirstTokenDelay)
		if len(notifs) > 0 {
			if err := enc.Encode(notifs[0]); err != nil {
				return err
			}
			notifs = notifs[1:]
		}
	}
	if s.PromptDelay > 0 {
		time.Sleep(s.PromptDelay)
	}
	for _, n := range notifs {
		if err := enc.Encode(n); err != nil {
			return err
		}
	}
	result := map[string]any{"stopReason": pr.StopReason}
	if !s.OmitUsage {
		result["usage"] = map[string]any{
			"inputTokens":  pr.InputTokens,
			"outputTokens": pr.OutputTokens,
		}
	}
	return enc.Encode(okResp(msg.ID, result))
}

func (s *Server) handle(msg rpcMessage) (*rpcResponse, []any) {
	// Notification from client (no id): ignore.
	if len(msg.ID) == 0 {
		return nil, nil
	}
	id := msg.ID

	switch {
	case msg.Method == "initialize":
		caps := map[string]any{
			"loadSession":   false,
			"configOptions": s.SupportConfigOptions,
			"promptCapabilities": map[string]any{
				"image": false, "audio": false, "embeddedContext": false,
			},
		}
		if s.InitializeUnknownFields {
			// Forward-compatibility probe: these fields and the unknown
			// capability name are not part of the version the client requested.
			caps["futureCapability"] = map[string]any{"mode": "preview"}
		}
		result := map[string]any{
			"protocolVersion":   s.replyProtocolVersion(),
			"agentCapabilities": caps,
			"authMethods":       []any{},
		}
		if s.InitializeUnknownFields {
			result["_meta"] = map[string]any{"vendor": "fake-agent", "future": true}
			result["futureTopLevel"] = []any{"ignored"}
		}
		return okResp(id, result), nil

	case msg.Method == "session/new":
		// Real opcteam rejects session/new without an mcpServers array; enforce
		// the same contract so a client regression fails here instead of only
		// against the real binary (REG: session/new must send mcpServers).
		if !hasArrayField(msg.Params, "mcpServers") {
			return errResp(id, ErrInvalidParams), nil
		}
		s.captureNewSession(msg.Params)
		return okResp(id, map[string]any{"sessionId": s.newSessionID()}), nil

	case msg.Method == "session/resume":
		if !s.SupportResume {
			return errResp(id, ErrMethodNotFound), nil
		}
		if hasField(msg.Params, "mcpServers") && !s.SupportResumeMCP {
			return errResp(id, ErrInvalidParams), nil
		}
		s.captureParams(s.CaptureResumePath, msg.Params)
		return okResp(id, map[string]any{"sessionId": paramsString(msg.Params, "sessionId")}), nil

	case msg.Method == "session/load":
		if !s.SupportLoad {
			return errResp(id, ErrMethodNotFound), nil
		}
		if hasField(msg.Params, "mcpServers") && !s.SupportLoadMCP {
			return errResp(id, ErrInvalidParams), nil
		}
		s.captureParams(s.CaptureLoadPath, msg.Params)
		return okResp(id, map[string]any{"sessionId": paramsString(msg.Params, "sessionId")}), nil

	case msg.Method == "session/set_config_option":
		if !s.SupportConfigOptions {
			return errResp(id, ErrMethodNotFound), nil
		}
		res, rpcErr := s.setConfigOption(msg.Params)
		if rpcErr != nil {
			return errResp(id, rpcErr), nil
		}
		return okResp(id, res), nil

	case msg.Method == "session/cancel":
		// Cancellation is best-effort for the fake; a supervisor enforces the
		// grace+kill policy, so an empty acknowledgement is enough.
		return okResp(id, map[string]any{}), nil

	default:
		// fs/*, terminal/*, authenticate, and any unknown method are unsupported.
		return &rpcResponse{JSONRPC: "2.0", ID: id, Error: ErrMethodNotFound}, nil
	}
}

// configOptionDef is one fake agent config option. Values are ACP select
// options; the first is the default.
type configOptionDef struct {
	id     string
	name   string
	values []string
}

var configOptionDefs = []configOptionDef{
	{id: "model", name: "Model", values: []string{"fake-small", "fake-large"}},
	{id: "thought_level", name: "Thought level", values: []string{"low", "medium", "high"}},
}

// setConfigOption validates and applies one session/set_config_option request.
// An unknown id or an out-of-catalog value is -32602, the same error a real
// agent returns for a configuration it cannot accept; the session stays usable.
func (s *Server) setConfigOption(raw json.RawMessage) (map[string]any, *RPCError) {
	var p struct {
		SessionID string          `json:"sessionId"`
		ConfigID  string          `json:"configId"`
		Value     json.RawMessage `json:"value"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p.SessionID == "" || p.ConfigID == "" || len(p.Value) == 0 {
		return nil, ErrInvalidParams
	}
	defIdx := -1
	for i := range configOptionDefs {
		if configOptionDefs[i].id == p.ConfigID {
			defIdx = i
			break
		}
	}
	if defIdx < 0 {
		return nil, &RPCError{Code: -32602, Message: "unknown config option"}
	}
	var value string
	if err := json.Unmarshal(p.Value, &value); err != nil {
		return nil, ErrInvalidParams
	}
	allowed := false
	for _, candidate := range configOptionDefs[defIdx].values {
		if candidate == value {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, &RPCError{Code: -32602, Message: "invalid config option value"}
	}
	s.mu.Lock()
	if s.configValues == nil {
		s.configValues = map[string]any{}
	}
	s.configValues[p.ConfigID] = value
	options := s.configOptionsLocked()
	s.mu.Unlock()
	s.captureParams(s.ConfigCapturePath, raw)
	return map[string]any{"configOptions": options}, nil
}

// configOptionsLocked renders the catalog with each option's current value. The
// caller must hold s.mu.
func (s *Server) configOptionsLocked() []map[string]any {
	out := make([]map[string]any, 0, len(configOptionDefs))
	for _, def := range configOptionDefs {
		current, ok := s.configValues[def.id]
		if !ok {
			current = def.values[0]
		}
		values := make([]map[string]any, 0, len(def.values))
		for _, v := range def.values {
			values = append(values, map[string]any{"value": v, "name": v})
		}
		out = append(out, map[string]any{
			"configId":     def.id,
			"name":         def.name,
			"type":         "select",
			"currentValue": current,
			"options":      values,
		})
	}
	return out
}

// permissionRequest builds an agent→client session/request_permission request
// with allow/reject options. The client's answer is ignored by the scripted
// prompt; only the decision path matters to the caller.
func permissionRequest(sessionID, kind string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      "perm-1",
		"method":  "session/request_permission",
		"params": map[string]any{
			"sessionId": sessionID,
			"toolCall": map[string]any{
				"toolCallId": "tc_1",
				"title":      kind + " tool",
				"kind":       kind,
			},
			"options": []any{
				map[string]any{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				map[string]any{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
			},
		},
	}
}

func okResp(id json.RawMessage, result any) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func errResp(id json.RawMessage, e *RPCError) *rpcResponse {
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: e}
}

// crashMarker is the substring a prompt must contain to trigger CrashOnPrompt.
const crashMarker = "CRASH"

// faultMarker / stderrFloodMarker select explicit acceptance fault modes.
const (
	faultMarker       = "FAULT"
	stderrFloodMarker = "STDERR_FLOOD"
)

// promptHasMarker reports whether a session/prompt's text contains crashMarker.
// Params shape: {"prompt":[{"type":"text","text":"..."}], ...}.
func promptHasMarker(raw json.RawMessage) bool {
	return promptContains(raw, crashMarker)
}

// promptContains reports whether any text part contains marker.
func promptContains(raw json.RawMessage, marker string) bool {
	if len(raw) == 0 {
		return false
	}
	var p struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return false
	}
	for _, part := range p.Prompt {
		if strings.Contains(part.Text, marker) {
			return true
		}
	}
	return false
}

func hasArrayField(raw json.RawMessage, field string) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	v, ok := m[field]
	if !ok {
		return false
	}
	var arr []json.RawMessage
	return json.Unmarshal(v, &arr) == nil
}

// hasField reports whether a params object contains the named field at all,
// regardless of its JSON type.
func hasField(raw json.RawMessage, field string) bool {
	if len(raw) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	_, ok := m[field]
	return ok
}

func paramsString(raw json.RawMessage, field string) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	v, _ := m[field].(string)
	return v
}

// Conn is a minimal synchronous ACP client over a byte stream.
type Conn struct {
	rw  io.ReadWriteCloser
	br  *bufio.Reader
	enc *json.Encoder
	mu  sync.Mutex
	seq int64
}

// Dial wraps a duplex byte stream as an ACP client connection.
func Dial(rw io.ReadWriteCloser) *Conn {
	return &Conn{rw: rw, br: bufio.NewReader(rw), enc: json.NewEncoder(rw)}
}

// Call sends a request and waits for the matching response, skipping any
// interleaved notifications. It returns *RPCError on a JSON-RPC error reply.
func (c *Conn) Call(ctx context.Context, method string, params any, result any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	id := c.seq
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	if err := c.enc.Encode(req); err != nil {
		return err
	}
	wantID := strconv.FormatInt(id, 10)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line, err := c.br.ReadBytes('\n')
		if err != nil {
			return err
		}
		var resp rpcMessage
		if err := json.Unmarshal(line, &resp); err != nil {
			return err
		}
		if strings.TrimSpace(string(resp.ID)) != wantID {
			continue // notification or unrelated message
		}
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	}
}

// Close closes the underlying stream.
func (c *Conn) Close() error { return c.rw.Close() }
