package mcptransport

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// HTTPHandler serves the MCP Streamable HTTP transport at /mcp. POST carries
// one JSON-RPC message (notifications return 202); GET is an SSE keepalive
// stream for server-initiated messages (none in v1); DELETE terminates the
// stateless session. The same Server/catalog and caller bridge are reused, so
// authz/validation/audit stay in the API.
type HTTPHandler struct {
	srv   *Server
	token string
}

func NewHTTPHandler(srv *Server, token string) http.Handler {
	return &HTTPHandler{srv: srv, token: token}
}

func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="acp-mcp"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodPost:
		h.post(w, r)
	case http.MethodGet:
		h.stream(w, r)
	case http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *HTTPHandler) authorized(r *http.Request) bool {
	if h.token == "" {
		return false
	}
	got := r.Header.Get("Authorization")
	want := "Bearer " + h.token
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (h *HTTPHandler) post(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxLineBytes+1))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(raw) > maxLineBytes {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		http.Error(w, "empty body", http.StatusBadRequest)
		return
	}
	if raw[0] == '[' {
		http.Error(w, "batch requests are not supported", http.StatusBadRequest)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	sid := r.Header.Get("Mcp-Session-Id")
	if req.Method == "initialize" || sid == "" {
		sid = newSessionID()
	}
	w.Header().Set("Mcp-Session-Id", sid)
	w.Header().Set("Cache-Control", "no-store")
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(h.srv.handle(r.Context(), req))
}

func (h *HTTPHandler) stream(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	fl, ok := w.(http.Flusher)
	if !ok {
		return
	}
	_, _ = io.WriteString(w, ": keepalive\n\n")
	fl.Flush()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "mcp_session"
	}
	return "mcp_" + hex.EncodeToString(b[:])
}
