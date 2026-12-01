// Package supervisor implements the ACP Supervisor port
// (detailed-design/supervisor.md).
package supervisor

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"sync"
)

// rpcError is a JSON-RPC error. It structurally satisfies the agent adapter's
// method-not-found probe without the two packages importing each other.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// IsMethodNotFound reports JSON-RPC -32601.
func (e *rpcError) IsMethodNotFound() bool { return e.Code == -32601 }

// RPCErrorCode exposes the numeric code.
func (e *rpcError) RPCErrorCode() int { return e.Code }

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// rpcConn is a newline-delimited JSON-RPC ACP client over a byte stream.
//
// It enforces two protocol invariants from the design: only one writer touches
// the stream at a time, and every inbound request from the agent (fs/*,
// terminal/*, authenticate, or anything else) is rejected with -32601 because
// this client advertises no such capabilities (FR-S9).
type rpcConn struct {
	dec *json.Decoder
	enc *json.Encoder

	wmu sync.Mutex

	pmu     sync.Mutex
	pending map[string]chan rpcMessage
	nextID  int64

	onNotification func(method string, params json.RawMessage)
	// onRequest, when set, may answer an inbound agent request. Returning true
	// means it took ownership of the response (possibly asynchronously via
	// respond/respondError); false falls through to -32601 method-not-found.
	onRequest func(c *rpcConn, id json.RawMessage, method string, params json.RawMessage) bool

	done      chan struct{}
	closeOnce sync.Once
	errMu     sync.Mutex
	readErr   error
}

func newRPCConn(r io.Reader, w io.Writer, onNotification func(string, json.RawMessage)) *rpcConn {
	return &rpcConn{
		dec:            json.NewDecoder(r),
		enc:            json.NewEncoder(w),
		pending:        make(map[string]chan rpcMessage),
		onNotification: onNotification,
		done:           make(chan struct{}),
	}
}

func (c *rpcConn) start() { go c.readLoop() }

// Done is closed when the stream ends (EOF or a read error).
func (c *rpcConn) Done() <-chan struct{} { return c.done }

func (c *rpcConn) readLoop() {
	for {
		var msg rpcMessage
		if err := c.dec.Decode(&msg); err != nil {
			c.fail(err)
			return
		}
		switch {
		case msg.Method != "":
			if isNullID(msg.ID) {
				if c.onNotification != nil {
					c.onNotification(msg.Method, msg.Params)
				}
				continue
			}
			// Inbound request from the agent. A registered handler (e.g.
			// session/request_permission) answers it; anything unhandled is
			// refused with -32601 because this client advertises no capability.
			if c.onRequest != nil && c.onRequest(c, msg.ID, msg.Method, msg.Params) {
				continue
			}
			c.respondError(msg.ID, -32601, "method not found")
		default:
			key := string(msg.ID)
			c.pmu.Lock()
			ch := c.pending[key]
			delete(c.pending, key)
			c.pmu.Unlock()
			if ch != nil {
				select {
				case ch <- msg:
				default:
				}
			}
		}
	}
}

// Call sends a request and waits for its response, honouring ctx and stream EOF.
func (c *rpcConn) Call(ctx context.Context, method string, params any, result any) error {
	id := c.allocID()
	key := strconv.FormatInt(id, 10)
	ch := make(chan rpcMessage, 1)
	c.pmu.Lock()
	c.pending[key] = ch
	c.pmu.Unlock()

	if err := c.write(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
		c.forget(key)
		return err
	}

	select {
	case <-ctx.Done():
		c.forget(key)
		return ctx.Err()
	case <-c.done:
		c.forget(key)
		return c.readError()
	case msg := <-ch:
		if msg.Error != nil {
			return msg.Error
		}
		if result != nil && len(msg.Result) > 0 {
			return json.Unmarshal(msg.Result, result)
		}
		return nil
	}
}

// notify sends a notification (no id).
func (c *rpcConn) notify(method string, params any) error {
	return c.write(rpcNotification{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *rpcConn) respondError(id json.RawMessage, code int, message string) {
	_ = c.write(rpcMessage{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}})
}

// respond writes a JSON-RPC result for an inbound agent request.
func (c *rpcConn) respond(id json.RawMessage, result any) {
	_ = c.write(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{JSONRPC: "2.0", ID: id, Result: result})
}

// setRequestHandler installs the inbound-request handler.
func (c *rpcConn) setRequestHandler(h func(c *rpcConn, id json.RawMessage, method string, params json.RawMessage) bool) {
	c.onRequest = h
}

func (c *rpcConn) write(v any) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return c.enc.Encode(v)
}

func (c *rpcConn) allocID() int64 {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	c.nextID++
	return c.nextID
}

func (c *rpcConn) forget(key string) {
	c.pmu.Lock()
	delete(c.pending, key)
	c.pmu.Unlock()
}

func (c *rpcConn) fail(err error) {
	c.closeOnce.Do(func() {
		c.errMu.Lock()
		c.readErr = err
		c.errMu.Unlock()
		close(c.done)
	})
}

func (c *rpcConn) readError() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.readErr
}

// Close marks the connection dead; it does not close the underlying stream
// (the process owner closes the pipes).
func (c *rpcConn) Close() error {
	c.fail(io.EOF)
	return nil
}

func isNullID(id json.RawMessage) bool {
	if len(id) == 0 {
		return true
	}
	return string(id) == "null"
}
