package api

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"acpprod/internal/ports"
)

const (
	wsProtocol     = "acp.realtime.v1"
	wsGUID         = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	maxWSFrameSize = 4 << 20
)

var (
	errWSFrameTooLarge = errors.New("ws: frame too large")
	errWSFragmented    = errors.New("ws: fragmented frames unsupported")
)

// wsIn / wsOut are the JSON text-frame envelopes (docs/12 §3.2).
type wsIn struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	TS      string          `json:"ts,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type wsOut struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	TS      string `json:"ts,omitempty"`
	Payload any    `json:"payload,omitempty"`
}

// handleWS serves GET /v1/ws: RFC 6455 upgrade, then the acp.realtime.v1 frame
// semantics. Events and resync share Realtime/Session with SSE, so both bindings
// project the same seq cursor.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if s.deps.EventLog == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		writeProblem(w, r, invalidRequest("expected websocket upgrade"))
		return
	}
	if proto := r.Header.Get("Sec-WebSocket-Protocol"); proto != "" && !headerHasToken(proto, wsProtocol) {
		writeProblem(w, r, invalidRequest("subprotocol acp.realtime.v1 required"))
		return
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		writeProblem(w, r, invalidRequest("missing Sec-WebSocket-Key"))
		return
	}
	p, _ := principalFrom(r)
	if err := s.authorize(r, "events:read", ports.ResourceRef{WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID}); err != nil {
		writeProblem(w, r, err)
		return
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		writeProblem(w, r, &ports.Error{Code: "internal_error", Message: "hijack unsupported", HTTPStatus: http.StatusInternalServerError})
		return
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(brw,
		"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
			"Sec-WebSocket-Protocol: %s\r\nSec-WebSocket-Accept: %s\r\n\r\n", wsProtocol, wsAccept(key))
	if err := brw.Flush(); err != nil {
		_ = conn.Close()
		return
	}
	s.serveWS(&wsConn{conn: conn, br: brw.Reader}, p)
}

func (s *Server) serveWS(c *wsConn, p ports.Principal) {
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = c.conn.Close()
	}()

	var resumeDefault uint64
	var resumeSet bool

	for {
		op, payload, err := c.readMessage()
		if err != nil {
			return
		}
		switch op {
		case 0x8: // close
			return
		case 0x9: // ping
			_ = c.writeFrame(0xA, payload)
			continue
		case 0x1: // text
		default:
			continue
		}

		var in wsIn
		if err := json.Unmarshal(payload, &in); err != nil {
			_ = c.writeJSON(wsOut{Type: "error", Payload: map[string]any{"code": "invalid_request", "message": "invalid JSON frame"}})
			continue
		}

		switch in.Type {
		case "hello":
			var hp struct {
				ResumeFrom uint64 `json:"resume_from"`
			}
			_ = json.Unmarshal(in.Payload, &hp)
			resumeDefault, resumeSet = hp.ResumeFrom, true
			_ = c.writeJSON(wsOut{Type: "welcome", Payload: map[string]any{
				"protocol_version":      1,
				"heartbeat_interval_ms": 15000,
				"max_buffer":            s.deps.MaxBacklog,
				"resume_supported":      true,
			}})
		case "subscribe":
			s.wsSubscribe(ctx, c, p, in, resumeDefault, resumeSet)
		case "ping":
			_ = c.writeJSON(wsOut{Type: "pong", TS: in.TS})
		case "close":
			return
		default:
			// ack is advisory and has no stream effect; command frames belong to
			// the command surface (docs/12 §3.7).
			if in.Type != "ack" {
				_ = c.writeJSON(wsOut{Type: "error", ID: in.ID, Payload: map[string]any{
					"code": "invalid_request", "message": "unsupported frame type",
				}})
			}
		}
	}
}

func (s *Server) wsSubscribe(ctx context.Context, c *wsConn, p ports.Principal, in wsIn, resumeDefault uint64, resumeSet bool) {
	var msg struct {
		Subscriptions []struct {
			ID      string `json:"id"`
			FromSeq uint64 `json:"from_seq"`
			Filters struct {
				SessionID string   `json:"session_id"`
				Types     []string `json:"types"`
				Debug     bool     `json:"debug"`
			} `json:"filters"`
		} `json:"subscriptions"`
	}
	if err := json.Unmarshal(in.Payload, &msg); err != nil || len(msg.Subscriptions) == 0 {
		_ = c.writeJSON(wsOut{Type: "error", ID: in.ID, Payload: map[string]any{
			"code": "invalid_request", "message": "subscriptions required",
		}})
		return
	}
	one := msg.Subscriptions[0]
	if one.Filters.Debug && !hasAdmin(p.Scopes) {
		_ = c.writeJSON(wsOut{Type: "error", ID: in.ID, Payload: map[string]any{
			"code": "insufficient_scope", "message": "missing scope admin:*",
		}})
		return
	}

	from := one.FromSeq
	if from == 0 && resumeSet {
		from = resumeDefault
	}
	subID := one.ID
	if subID == "" {
		subID = "sub-main"
	}

	// A rejected cursor is answered with resync before subscribed: the client
	// must pull a snapshot and resubscribe (docs/12 §3.5).
	if from > 0 {
		rs, err := s.cursorResync(context.Background(), from)
		if err != nil {
			_ = c.writeJSON(wsOut{Type: "error", ID: in.ID, Payload: map[string]any{
				"code": "service_unavailable", "message": err.Error(),
			}})
			return
		}
		if rs != nil {
			_ = c.writeJSON(wsOut{Type: "resync", Payload: rs})
			return
		}
	}

	rt := NewRealtime(s.deps.EventLog, WithMaxBacklog(uint64(s.deps.MaxBacklog)))
	sess, err := rt.Open(ctx, Request{
		Filter: ports.Filter{SessionID: one.Filters.SessionID, Debug: one.Filters.Debug},
		From:   from,
		Types:  one.Filters.Types,
	})
	if err != nil {
		_ = c.writeJSON(wsOut{Type: "error", ID: in.ID, Payload: map[string]any{
			"code": "service_unavailable", "message": err.Error(),
		}})
		return
	}
	if err := c.writeJSON(wsOut{Type: "subscribed", Payload: map[string]any{
		"id": subID, "cursor": sess.Cursor(),
	}}); err != nil {
		sess.Close()
		return
	}

	go func() {
		defer sess.Close()
		for {
			it, err := sess.Next(ctx)
			if err != nil {
				return
			}
			switch {
			case it.Resync != nil:
				if err := c.writeJSON(wsOut{Type: "resync", Payload: it.Resync}); err != nil {
					return
				}
			case it.Event != nil:
				if err := c.writeJSON(wsOut{Type: "event", Payload: map[string]any{
					"subscription_id": subID,
					"event":           eventEnvelope(*it.Event),
				}}); err != nil {
					return
				}
			}
		}
	}()
}

// cursorResync mirrors Realtime.Open's window check so the WS binding can emit
// resync before subscribed.
func (s *Server) cursorResync(ctx context.Context, from uint64) (*Resync, error) {
	head, err := s.deps.EventLog.Head(ctx)
	if err != nil {
		return nil, err
	}
	if from > head {
		return &Resync{Reason: ResyncFutureCursor, LastSeq: from}, nil
	}
	if head-from > uint64(s.deps.MaxBacklog) {
		return &Resync{Reason: ResyncGapTooOld, LastSeq: from}, nil
	}
	return nil, nil
}

func headerHasToken(header, want string) bool {
	for _, part := range strings.Split(header, ",") {
		if strings.EqualFold(strings.TrimSpace(part), want) {
			return true
		}
	}
	return false
}

func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// wsConn is a minimal RFC 6455 text-frame connection. mask selects client-style
// masking when writing; reads unmask client frames automatically.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	mask bool

	wmu sync.Mutex
}

func (c *wsConn) writeJSON(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.writeFrame(0x1, body)
}

func (c *wsConn) writeFrame(op byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()

	frame := make([]byte, 0, len(payload)+14)
	frame = append(frame, 0x80|op)

	maskBit := byte(0)
	if c.mask {
		maskBit = 0x80
	}
	switch {
	case len(payload) < 126:
		frame = append(frame, maskBit|byte(len(payload)))
	case len(payload) <= 0xffff:
		frame = append(frame, maskBit|126, byte(len(payload)>>8), byte(len(payload)))
	default:
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(len(payload)))
		frame = append(frame, maskBit|127)
		frame = append(frame, ext[:]...)
	}

	if c.mask {
		var key [4]byte
		if _, err := rand.Read(key[:]); err != nil {
			return err
		}
		frame = append(frame, key[:]...)
		masked := make([]byte, len(payload))
		for i := range payload {
			masked[i] = payload[i] ^ key[i%4]
		}
		payload = masked
	}
	frame = append(frame, payload...)
	_, err := c.conn.Write(frame)
	return err
}

func (c *wsConn) readMessage() (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return 0, nil, err
	}
	fin := hdr[0]&0x80 != 0
	op := hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	n := uint64(hdr[1] & 0x7f)
	switch n {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if !fin {
		return 0, nil, errWSFragmented
	}
	if n > maxWSFrameSize {
		return 0, nil, errWSFrameTooLarge
	}
	var key [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, key[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= key[i%4]
		}
	}
	return op, payload, nil
}
