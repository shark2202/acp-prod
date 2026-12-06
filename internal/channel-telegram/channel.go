package telegramchannel

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"acpprod/internal/ports"
)

// acp-channel/1 JSON-RPC method and response contract. See
// docs/05-mechanisms.md §4.3 and internal/plugin-host/process.go.
const (
	rpcVersion = "2.0"
	maxLine    = 1 << 20 // matches plugin-host's per-line bound
	stopWait   = 5 * time.Second
)

const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeNotConfigured  = -32001
	codeUpstream       = -32002
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *uint64         `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      *uint64   `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type notification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type helloResult struct {
	Inbound   bool     `json:"inbound"`
	Outbound  bool     `json:"outbound"`
	Platforms []string `json:"platforms"`
}

type sendResult struct {
	Status            string    `json:"status"`
	MessageID         int64     `json:"message_id"`
	ProviderMessageID string    `json:"ProviderMessageID"`
	At                time.Time `json:"At"`
}

type healthResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// binding is one active channel binding. One process shares one bot token and
// therefore one getUpdates offset; bindings are routed by Telegram chat id.
type binding struct {
	BindingID   string
	ChannelID   string
	ChatID      string
	PollTimeout time.Duration
	HTTPTimeout time.Duration
}

// Options configures a Server. Token and APIBase normally come from the
// environment (TELEGRAM_BOT_TOKEN, TELEGRAM_API_BASE); tests may override them.
type Options struct {
	In      io.Reader
	Out     io.Writer
	Err     io.Writer
	Token   string
	APIBase string

	// HTTPClient is optional; tests inject httptest's client.
	HTTPClient *http.Client

	PollTimeout time.Duration
	SendTimeout time.Duration
	RetryBase   time.Duration
}

// Server owns the JSON-RPC loop and the poller lifecycle.
type Server struct {
	in     io.Reader
	out    io.Writer
	logger *log.Logger
	client *Client

	defaultPollTimeout time.Duration
	sendTimeout        time.Duration
	retryBase          time.Duration

	writeMu sync.Mutex

	mu          sync.Mutex
	bindings    map[string]*binding
	order       []string
	refs        map[string]ports.BindingRef // chat id -> last BindingRef seen on send
	started     bool
	stopped     bool
	lastPollErr string
	pollCancel  context.CancelFunc
	pollDone    chan struct{}
	pollRunning bool
}

// NewServer builds a channel module. A missing token is not fatal here: the
// process stays alive so hello/start can fail with a precise error.
func NewServer(opts Options) *Server {
	token := opts.Token
	if token == "" {
		token = os.Getenv("TELEGRAM_BOT_TOKEN")
	}
	base := opts.APIBase
	if base == "" {
		base = os.Getenv("TELEGRAM_API_BASE")
	}
	logw := opts.Err
	if logw == nil {
		logw = io.Discard
	}
	pollTimeout := opts.PollTimeout
	if pollTimeout <= 0 {
		pollTimeout = defaultPollTimeout
	}
	sendTimeout := opts.SendTimeout
	if sendTimeout <= 0 {
		sendTimeout = defaultSendTimeout
	}
	retryBase := opts.RetryBase
	if retryBase <= 0 {
		retryBase = defaultRetryBase
	}
	return &Server{
		in:                 opts.In,
		out:                opts.Out,
		logger:             log.New(logw, "telegram-channel: ", log.LstdFlags),
		client:             newClient(base, token, opts.HTTPClient),
		defaultPollTimeout: pollTimeout,
		sendTimeout:        sendTimeout,
		retryBase:          retryBase,
		bindings:           make(map[string]*binding),
		refs:               make(map[string]ports.BindingRef),
	}
}

// Run reads newline-delimited JSON-RPC requests until EOF or stop.
func (s *Server) Run(ctx context.Context) error {
	sc := bufio.NewScanner(s.in)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		line := sc.Bytes()
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			if werr := s.write(rpcResponse{JSONRPC: rpcVersion, Error: &rpcError{Code: codeParse, Message: "parse error: " + err.Error()}}); werr != nil {
				s.shutdown()
				return werr
			}
			continue
		}
		if req.Method == "" || req.JSONRPC != rpcVersion {
			if werr := s.write(rpcResponse{JSONRPC: rpcVersion, ID: req.ID, Error: &rpcError{Code: codeInvalidRequest, Message: "invalid JSON-RPC 2.0 request"}}); werr != nil {
				s.shutdown()
				return werr
			}
			continue
		}

		if req.Method == "stop" {
			if err := s.stopPolling(stopWait); err != nil {
				s.logger.Print(err)
			}
			if werr := s.write(rpcResponse{JSONRPC: rpcVersion, ID: req.ID, Result: struct{}{}}); werr != nil {
				return werr
			}
			return nil
		}

		result, rerr := s.handle(ctx, &req)
		resp := rpcResponse{JSONRPC: rpcVersion, ID: req.ID}
		if rerr != nil {
			resp.Error = rerr
		} else {
			resp.Result = result
		}
		if werr := s.write(resp); werr != nil {
			s.shutdown()
			return werr
		}
	}
	s.shutdown()
	return sc.Err()
}

// shutdown tears the poller down after the host closes stdin.
func (s *Server) shutdown() {
	if err := s.stopPolling(stopWait); err != nil {
		s.logger.Print(err)
	}
}

func (s *Server) handle(ctx context.Context, req *rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "hello":
		if !s.client.configured() {
			return nil, &rpcError{Code: codeNotConfigured, Message: "telegram: TELEGRAM_BOT_TOKEN is not set"}
		}
		return helloResult{Inbound: true, Outbound: true, Platforms: []string{"telegram"}}, nil
	case "start":
		return s.handleStart(req)
	case "send":
		return s.handleSend(ctx, req)
	case "health":
		return s.handleHealth(), nil
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "method not found: " + req.Method}
	}
}

func (s *Server) handleStart(req *rpcRequest) (any, *rpcError) {
	if !s.client.configured() {
		return nil, &rpcError{Code: codeNotConfigured, Message: "telegram: TELEGRAM_BOT_TOKEN is not set"}
	}
	var cfg ports.BindingConfig
	if err := json.Unmarshal(req.Params, &cfg); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid start params: " + err.Error()}
	}
	// plugin-host starts a process plugin with BindingConfig{ChannelID:
	// spec.Key, Config: spec.Config}: there is deliberately no BindingID here.
	// The real binding identity arrives later on Outbound.BindingRef.
	b, err := newBinding(cfg, s.defaultPollTimeout)
	if err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	key := bindingKey(cfg)

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, &rpcError{Code: codeUpstream, Message: "telegram: channel is stopped"}
	}
	if _, exists := s.bindings[key]; !exists {
		s.order = append(s.order, key)
	}
	s.bindings[key] = b
	s.started = true
	s.mu.Unlock()

	if err := s.ensurePoller(b.PollTimeout, b.HTTPTimeout); err != nil {
		return nil, &rpcError{Code: codeUpstream, Message: err.Error()}
	}
	return struct{}{}, nil
}

func (s *Server) handleSend(ctx context.Context, req *rpcRequest) (any, *rpcError) {
	if !s.client.configured() {
		return nil, &rpcError{Code: codeNotConfigured, Message: "telegram: TELEGRAM_BOT_TOKEN is not set"}
	}
	var out ports.Outbound
	if err := json.Unmarshal(req.Params, &out); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "invalid send params: " + err.Error()}
	}
	if strings.TrimSpace(out.Text) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "send requires non-empty Text"}
	}

	b := s.bindingForSend(out.BindingRef)
	chatID := chatIDFromTarget(out.BindingRef.Target)
	if chatID == "" && b != nil {
		chatID = b.ChatID
	}
	if chatID == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "send: no chat id in BindingRef.Target and no chat_id on the binding"}
	}
	// Outbound.BindingRef is the only place a process plugin learns the real
	// binding identity. Remember it per chat so inbound updates can address the
	// host subscription that subscribed to that BindingID.
	s.rememberRef(chatID, out.BindingRef)

	sctx, cancel := context.WithTimeout(ctx, s.sendTimeout)
	defer cancel()
	msg, err := s.sendWithRetry(sctx, chatID, out.Text)
	if err != nil {
		return nil, &rpcError{Code: codeUpstream, Message: "telegram: sendMessage: " + s.client.redact(err.Error())}
	}
	id := strconv.FormatInt(msg.MessageID, 10)
	return sendResult{
		Status:            "sent",
		MessageID:         msg.MessageID,
		ProviderMessageID: id,
		At:                time.Now().UTC(),
	}, nil
}

// sendWithRetry retries 429 and transient network failures. Permanent 4xx
// responses surface immediately so the host can report a configuration error.
func (s *Server) sendWithRetry(ctx context.Context, chatID, text string) (telegramMessage, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		msg, err := s.client.sendMessage(ctx, chatID, text)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		wait := s.retryBase
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			switch {
			case apiErr.Code == 429:
				wait = apiErr.RetryAfter
				if wait <= 0 {
					wait = time.Second
				}
			case apiErr.Code >= 400 && apiErr.Code < 500:
				return telegramMessage{}, lastErr
			}
		}
		if attempt == 2 {
			break
		}
		if !sleepCtx(ctx, wait) {
			return telegramMessage{}, ctx.Err()
		}
	}
	return telegramMessage{}, lastErr
}

func (s *Server) handleHealth() healthResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return healthResult{Status: "failed", Detail: "stopped"}
	}
	if !s.started {
		return healthResult{Status: "degraded", Detail: "not started"}
	}
	if s.pollDone != nil {
		select {
		case <-s.pollDone:
			return healthResult{Status: "failed", Detail: "poller exited"}
		default:
		}
	}
	if s.lastPollErr != "" {
		return healthResult{Status: "degraded", Detail: s.lastPollErr}
	}
	return healthResult{Status: "healthy"}
}

// bindingForSend resolves the start-time configuration for an outbound
// BindingRef. Start carries no BindingID, so matching falls back to ChannelID
// and then to the most recently started binding.
func (s *Server) bindingForSend(ref ports.BindingRef) *binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.order) - 1; i >= 0; i-- {
		b := s.bindings[s.order[i]]
		if b == nil {
			continue
		}
		if ref.BindingID != "" && b.BindingID == ref.BindingID {
			return b
		}
	}
	for i := len(s.order) - 1; i >= 0; i-- {
		b := s.bindings[s.order[i]]
		if b != nil && ref.ChannelID != "" && b.ChannelID == ref.ChannelID {
			return b
		}
	}
	for i := len(s.order) - 1; i >= 0; i-- {
		if b := s.bindings[s.order[i]]; b != nil {
			return b
		}
	}
	return nil
}

// rememberRef records the only binding identity this process form receives.
// It is keyed by chat id so an inbound Telegram message can be addressed to the
// binding the host subscribed to.
func (s *Server) rememberRef(chatID string, ref ports.BindingRef) {
	if chatID == "" {
		return
	}
	stored := ports.BindingRef{
		WorkspaceID:   ref.WorkspaceID,
		EnvironmentID: ref.EnvironmentID,
		ChannelID:     ref.ChannelID,
		BindingID:     ref.BindingID,
	}
	if len(ref.Target) > 0 {
		stored.Target = make(map[string]any, len(ref.Target))
		for k, v := range ref.Target {
			stored.Target[k] = v
		}
	}
	s.mu.Lock()
	s.refs[chatID] = stored
	s.mu.Unlock()
}

func (s *Server) refForChat(chatID string) (ports.BindingRef, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.refs[chatID]
	return ref, ok
}

func (s *Server) bindingForChat(chatID string) *binding {
	s.mu.Lock()
	defer s.mu.Unlock()
	var unaddressed *binding
	for i := len(s.order) - 1; i >= 0; i-- {
		b := s.bindings[s.order[i]]
		if b == nil {
			continue
		}
		if b.ChatID == chatID && chatID != "" {
			return b
		}
		if b.ChatID == "" && unaddressed == nil {
			unaddressed = b
		}
	}
	return unaddressed
}

func (s *Server) ensurePoller(pollTimeout, httpTimeout time.Duration) error {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return errors.New("telegram: channel is stopped")
	}
	if s.pollRunning {
		s.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.pollCancel = cancel
	s.pollDone = done
	s.pollRunning = true
	s.mu.Unlock()

	go func() {
		defer close(done)
		defer func() {
			s.mu.Lock()
			s.pollRunning = false
			s.mu.Unlock()
		}()
		s.pollLoop(ctx, pollTimeout, httpTimeout)
	}()
	return nil
}

func (s *Server) stopPolling(timeout time.Duration) error {
	s.mu.Lock()
	cancel := s.pollCancel
	done := s.pollDone
	s.stopped = true
	s.mu.Unlock()
	if cancel == nil || done == nil {
		return nil
	}
	cancel()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return fmt.Errorf("telegram: poller did not stop within %s", timeout)
	}
}

// pollLoop owns the getUpdates offset. Every update advances the offset, even
// when it is not a text message or is not addressed to a binding.
func (s *Server) pollLoop(ctx context.Context, pollTimeout, httpTimeout time.Duration) {
	offset := int64(0)
	backoff := s.retryBase
	for {
		if ctx.Err() != nil {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, httpTimeout)
		updates, err := s.client.getUpdates(reqCtx, offset, pollTimeout)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.setPollErr(err)
			wait := backoff
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				switch {
				case apiErr.Code == 429:
					wait = apiErr.RetryAfter
					if wait <= 0 {
						wait = time.Second
					}
				case apiErr.Code >= 400 && apiErr.Code < 500:
					// Invalid token / forbidden: retry slowly so a rotated
					// credential can recover without hot-looping.
					if wait < 30*time.Second {
						wait = 30 * time.Second
					}
				}
			}
			s.logger.Printf("getUpdates failed: %v", err)
			if !sleepCtx(ctx, wait) {
				return
			}
			if backoff < maxRetryWait/2 {
				backoff *= 2
			}
			continue
		}
		backoff = s.retryBase
		s.setPollErr(nil)
		for _, u := range updates {
			offset = u.UpdateID + 1
			s.dispatch(u)
		}
		if len(updates) == 0 && pollTimeout < time.Second {
			// Telegram timeout is rounded up to 1s, but a stub vendor may
			// answer immediately; never spin on an empty short poll.
			if !sleepCtx(ctx, s.retryBase) {
				return
			}
		}
	}
}

func (s *Server) dispatch(u telegramUpdate) {
	if u.Message == nil {
		return // non-message update: offset already advanced
	}
	msg := u.Message
	if strings.TrimSpace(msg.Text) == "" {
		return // empty text: offset already advanced
	}
	chatID := strconv.FormatInt(msg.Chat.ID, 10)
	b := s.bindingForChat(chatID)
	ref, hasRef := s.refForChat(chatID)
	if b == nil && !hasRef {
		s.logger.Printf("dropping update %d for unbound chat %s", u.UpdateID, chatID)
		return
	}

	target := make(map[string]any, 4)
	if hasRef && len(ref.Target) > 0 {
		for k, v := range ref.Target {
			target[k] = v
		}
	}
	target["chat_id"] = chatID
	target["message_id"] = msg.MessageID
	meta := map[string]any{
		"chat_id":    chatID,
		"message_id": msg.MessageID,
		"date":       msg.Date,
	}
	if msg.Chat.Type != "" {
		target["chat_type"] = msg.Chat.Type
		meta["chat_type"] = msg.Chat.Type
	}
	if msg.From != nil {
		meta["from_id"] = msg.From.ID
		if msg.From.Username != "" {
			meta["from_username"] = msg.From.Username
		}
		if msg.From.FirstName != "" {
			meta["from_first_name"] = msg.From.FirstName
		}
	}

	bindingID, channelID := "", ""
	if hasRef {
		bindingID = ref.BindingID
		channelID = ref.ChannelID
	}
	if b != nil {
		if bindingID == "" {
			bindingID = b.BindingID
		}
		if channelID == "" {
			channelID = b.ChannelID
		}
	}

	in := ports.Inbound{
		BindingRef: ports.BindingRef{
			BindingID: bindingID,
			ChannelID: channelID,
			Target:    target,
		},
		Kind:              "message",
		Text:              msg.Text,
		PlatformMessageID: strconv.FormatInt(msg.MessageID, 10),
		Meta:              meta,
	}
	if err := s.write(notification{JSONRPC: rpcVersion, Method: "inbound", Params: in}); err != nil {
		s.logger.Printf("write inbound: %v", err)
	}
}

func (s *Server) setPollErr(err error) {
	s.mu.Lock()
	if err == nil {
		s.lastPollErr = ""
	} else {
		s.lastPollErr = err.Error()
	}
	s.mu.Unlock()
}

func (s *Server) write(v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = s.out.Write(line)
	return err
}

func newBinding(cfg ports.BindingConfig, defaultPoll time.Duration) (*binding, error) {
	b := &binding{
		BindingID: strings.TrimSpace(cfg.BindingID),
		ChannelID: cfg.ChannelID,
		ChatID:    scalarString(cfg.Config["chat_id"]),
	}
	pollTimeout := defaultPoll
	if d, ok, err := durationConfig(cfg.Config, "poll_timeout_seconds"); err != nil {
		return nil, err
	} else if ok {
		pollTimeout = d
	}
	if pollTimeout < 0 {
		return nil, errors.New("start: poll_timeout_seconds must not be negative")
	}
	b.PollTimeout = pollTimeout
	httpTimeout := httpTimeoutFor(pollTimeout)
	if d, ok, err := durationConfig(cfg.Config, "http_timeout_seconds"); err != nil {
		return nil, err
	} else if ok {
		if d <= 0 {
			return nil, errors.New("start: http_timeout_seconds must be positive")
		}
		httpTimeout = d
	}
	b.HTTPTimeout = httpTimeout
	return b, nil
}

func httpTimeoutFor(poll time.Duration) time.Duration {
	if poll <= 0 {
		return 5 * time.Second
	}
	return poll + 5*time.Second
}

// bindingKey identifies a start configuration. plugin-host supplies
// ChannelID=spec.Key and no BindingID; direct callers may supply either.
func bindingKey(cfg ports.BindingConfig) string {
	if id := strings.TrimSpace(cfg.BindingID); id != "" {
		return "id:" + id
	}
	if ch := strings.TrimSpace(cfg.ChannelID); ch != "" {
		return "channel:" + ch
	}
	return "channel:default"
}

// durationConfig accepts either a JSON number of seconds or a Go duration
// string (e.g. 250ms) so deployments and tests can both configure timeouts.
func durationConfig(cfg map[string]any, key string) (time.Duration, bool, error) {
	raw, ok := cfg[key]
	if !ok {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case float64:
		return time.Duration(v * float64(time.Second)), true, nil
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return 0, false, fmt.Errorf("start: invalid %s: %w", key, err)
		}
		return time.Duration(f * float64(time.Second)), true, nil
	case string:
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, false, fmt.Errorf("start: invalid %s: %w", key, err)
		}
		return d, true, nil
	default:
		return 0, false, fmt.Errorf("start: %s must be a number of seconds or a duration string", key)
	}
}

func chatIDFromTarget(target map[string]any) string {
	if target == nil {
		return ""
	}
	for _, key := range []string{"chat_id", "chat", "id"} {
		if v, ok := target[key]; ok {
			if id := scalarString(v); id != "" {
				return id
			}
		}
	}
	return ""
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
