package api

import (
	"context"
	"log"
	"net/http"
	"strings"

	"acpprod/internal/ports"
)

// SenderAdmin is the structural outbound-message surface (B). The sender
// dispatcher satisfies the CRUD/message methods; the composition root adapts the
// request-shaped send/reply methods to map bodies so api never imports the
// sender implementation.
type SenderAdmin interface {
	UpsertSender(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	GetSender(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListSenders(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	DeleteSender(ctx context.Context, env ports.EnvScope, id string) error
	AddSuppression(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	ListSuppressions(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	AcceptMessage(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	ReplayMessage(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ProcessMessage(ctx context.Context, messageID string) error
	GetMessage(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListMessages(ctx context.Context, env ports.EnvScope, status string, limit int) ([]map[string]any, error)
	MarkDelivered(ctx context.Context, messageID string) error
	MarkBounced(ctx context.Context, messageID, bounceType, eventType string) error
	RouteReply(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
}

// ChannelAdmin is the structural channel/binding surface (B). channel-host
// satisfies it directly. GetBinding scopes a binding lookup to the authenticated
// environment; Ingest/Deliver drive the public channel data plane. Register and
// Unregister let the plugin admin surface attach a process-form module and
// detach it on plugin stop; they are keyed by the module manifest key.
type ChannelAdmin interface {
	CreateChannel(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	GetChannel(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListChannels(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	DeleteChannel(ctx context.Context, env ports.EnvScope, id string) error
	StartChannel(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	StopChannel(ctx context.Context, env ports.EnvScope, id, reason string) (map[string]any, error)
	CreateBinding(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error)
	GetBinding(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error)
	ListBindings(ctx context.Context, env ports.EnvScope, limit int) ([]map[string]any, error)
	DeleteBinding(ctx context.Context, env ports.EnvScope, id string) error
	Ingest(ctx context.Context, in ports.Inbound) error
	Deliver(ctx context.Context, out ports.Outbound) error
	Register(ctx context.Context, m ports.ChannelModule) error
	Unregister(key string)
}

// PluginAdmin is the structural plugin host surface (B). Module returns the
// live module of a started plugin so it can be registered with the channel
// host; the hosted wrapper keeps that identity across a hot upgrade.
type PluginAdmin interface {
	ports.PluginHost
	Get(ctx context.Context, id string) (map[string]any, error)
	List(ctx context.Context, limit int) ([]map[string]any, error)
	Module(id ports.PluginID) (ports.ChannelModule, bool)
}

// NotifierAdmin is the runtime's notifier lifecycle surface. A plugin
// install/start/stop/upgrade mutates the plugin table, so the process-form
// notifier set must be reconciled before the next Send; nil degrades
// gracefully (the plugin operation still succeeds, it just does not refresh).
type NotifierAdmin interface {
	RefreshNotifiers(ctx context.Context) error
}

func (s *Server) routesB() {
	// Senders / messages / suppressions / replies.
	s.mux.HandleFunc("POST /v1/senders", s.handleUpsertSender)
	s.mux.HandleFunc("GET /v1/senders", s.handleListSenders)
	s.mux.HandleFunc("GET /v1/senders/{id}", s.handleGetSender)
	s.mux.HandleFunc("DELETE /v1/senders/{id}", s.handleDeleteSender)
	s.mux.HandleFunc("POST /v1/senders/{id}/messages", s.handleAcceptMessage)
	s.mux.HandleFunc("POST /v1/messages", s.handleAcceptMessage)
	s.mux.HandleFunc("GET /v1/messages", s.handleListMessages)
	s.mux.HandleFunc("GET /v1/messages/{id}", s.handleGetMessage)
	s.mux.HandleFunc("POST /v1/messages/{id}/process", s.handleProcessMessage)
	s.mux.HandleFunc("POST /v1/messages/{id}/replay", s.handleReplayMessage)
	s.mux.HandleFunc("POST /v1/messages/{id}/delivered", s.handleMarkDelivered)
	s.mux.HandleFunc("POST /v1/messages/{id}/bounced", s.handleMarkBounced)
	s.mux.HandleFunc("POST /v1/suppressions", s.handleAddSuppression)
	s.mux.HandleFunc("GET /v1/suppressions", s.handleListSuppressions)
	s.mux.HandleFunc("POST /v1/replies", s.handleRouteReply)

	// Channels / bindings.
	s.mux.HandleFunc("POST /v1/channels", s.handleCreateChannel)
	s.mux.HandleFunc("GET /v1/channels", s.handleListChannels)
	s.mux.HandleFunc("GET /v1/channels/{id}", s.handleGetChannel)
	s.mux.HandleFunc("DELETE /v1/channels/{id}", s.handleDeleteChannel)
	s.mux.HandleFunc("POST /v1/channels/{id}/start", s.handleStartChannel)
	s.mux.HandleFunc("POST /v1/channels/{id}/stop", s.handleStopChannel)
	s.mux.HandleFunc("POST /v1/bindings", s.handleCreateBinding)
	s.mux.HandleFunc("POST /v1/channel-bindings", s.handleCreateBinding)
	s.mux.HandleFunc("GET /v1/bindings", s.handleListBindings)
	s.mux.HandleFunc("DELETE /v1/bindings/{id}", s.handleDeleteBinding)
	// Public channel data plane: one edge for platform inbound, one for outbound
	// delivery through the binding's ordered queue.
	s.mux.HandleFunc("POST /v1/channel-bindings/{id}/inbound", s.handleChannelInbound)
	s.mux.HandleFunc("POST /v1/channel-bindings/{id}/outbound", s.handleChannelOutbound)

	// Plugins (admin-only install/start/stop/upgrade — PL3).
	s.mux.HandleFunc("POST /v1/plugins", s.handleInstallPlugin)
	s.mux.HandleFunc("GET /v1/plugins", s.handleListPlugins)
	s.mux.HandleFunc("GET /v1/plugins/{id}", s.handleGetPlugin)
	s.mux.HandleFunc("POST /v1/plugins/{id}/start", s.handleStartPlugin)
	s.mux.HandleFunc("POST /v1/plugins/{id}/stop", s.handleStopPlugin)
	s.mux.HandleFunc("POST /v1/plugins/{id}/upgrade", s.handleUpgradePlugin)
	s.mux.HandleFunc("GET /v1/plugins/{id}/health", s.handlePluginHealth)
}

// requireScope authorizes an action or writes the problem and returns false.
func (s *Server) requireScope(w http.ResponseWriter, r *http.Request, action, kind string) (ports.Principal, bool) {
	p, _ := principalFrom(r)
	if err := s.authorize(r, action, ports.ResourceRef{
		WorkspaceID: p.WorkspaceID, EnvironmentID: p.EnvironmentID, Kind: kind,
	}); err != nil {
		writeProblem(w, r, err)
		return p, false
	}
	return p, true
}

// requireAdmin additionally requires an admin-level credential (PL3): plugin
// install/argv changes are an administrator-only path.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request, action string) (ports.Principal, bool) {
	p, ok := s.requireScope(w, r, action, "plugin")
	if !ok {
		return p, false
	}
	if !hasAdmin(p.Scopes) {
		writeProblem(w, r, insufficientScope("admin:*"))
		return p, false
	}
	return p, true
}

func readBody(r *http.Request) (map[string]any, error) {
	var body map[string]any
	if r.ContentLength == 0 {
		return map[string]any{}, nil
	}
	if err := decodeJSON(r, &body); err != nil {
		return nil, err
	}
	if body == nil {
		body = map[string]any{}
	}
	return body, nil
}

// --- senders ----------------------------------------------------------------

func (s *Server) handleUpsertSender(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "sender")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.SenderAdmin.UpsertSender(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSenders(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:read", "sender")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.SenderAdmin.ListSenders(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"senders": items})
}

func (s *Server) handleGetSender(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:read", "sender")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.SenderAdmin.GetSender(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteSender(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "sender")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.SenderAdmin.DeleteSender(r.Context(), envScope(p), r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAcceptMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if s, _ := body["sender_id"].(string); s == "" {
		body["sender_id"] = r.PathValue("id")
	}
	out, err := s.deps.SenderAdmin.AcceptMessage(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:read", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.SenderAdmin.ListMessages(r.Context(), envScope(p), strings.TrimSpace(r.URL.Query().Get("status")), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": items})
}

func (s *Server) handleGetMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:read", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.SenderAdmin.GetMessage(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleProcessMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.SenderAdmin.ProcessMessage(r.Context(), r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	out, err := s.deps.SenderAdmin.GetMessage(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	// SND8: an exhausted daily sender quota is a delivery rejection, not a
	// processed message. The row stays failed/quota_exceeded for audit and
	// idempotency, but the HTTP contract surfaces it as a structured 429. Every
	// other terminal state (transport_unavailable, suppressed, ...) keeps the
	// 200 projection so callers see the recorded outcome.
	if out["status"] == "failed" && out["error"] == "quota_exceeded" {
		writeSenderQuotaExceeded(w, r, s.deps.Now())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleReplayMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "messages:write", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.SenderAdmin.ReplayMessage(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleMarkDelivered(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireScope(w, r, "senders:write", "message"); !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.SenderAdmin.MarkDelivered(r.Context(), r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "delivered"})
}

func (s *Server) handleMarkBounced(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireScope(w, r, "senders:write", "message"); !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	bounce, _ := body["bounce_type"].(string)
	if bounce == "" {
		bounce = "hard_bounce"
	}
	if err := s.deps.SenderAdmin.MarkBounced(r.Context(), r.PathValue("id"), bounce, "message.bounced"); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "bounced"})
}

func (s *Server) handleAddSuppression(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "suppression")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.SenderAdmin.AddSuppression(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListSuppressions(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:read", "suppression")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.SenderAdmin.ListSuppressions(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"suppressions": items})
}

func (s *Server) handleRouteReply(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "senders:write", "message")
	if !ok {
		return
	}
	if s.deps.SenderAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.SenderAdmin.RouteReply(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}

// --- channels / bindings ----------------------------------------------------

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.ChannelAdmin.CreateChannel(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:read", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.ChannelAdmin.ListChannels(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": items})
}

func (s *Server) handleGetChannel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:read", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.ChannelAdmin.GetChannel(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.ChannelAdmin.DeleteChannel(r.Context(), envScope(p), r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleStartChannel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.ChannelAdmin.StartChannel(r.Context(), envScope(p), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStopChannel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "channel")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, _ := readBody(r)
	reason, _ := body["reason"].(string)
	out, err := s.deps.ChannelAdmin.StopChannel(r.Context(), envScope(p), r.PathValue("id"), reason)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateBinding(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "binding")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	out, err := s.deps.ChannelAdmin.CreateBinding(r.Context(), envScope(p), body)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListBindings(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:read", "binding")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.ChannelAdmin.ListBindings(r.Context(), envScope(p), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": items})
}

func (s *Server) handleDeleteBinding(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "binding")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	if err := s.deps.ChannelAdmin.DeleteBinding(r.Context(), envScope(p), r.PathValue("id")); err != nil {
		writeProblem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- public channel data plane ----------------------------------------------

// handleChannelInbound serves POST /v1/channel-bindings/{id}/inbound: a
// platform connector hands one inbound message to the binding, which dedups by
// platform_message_id and injects a source=channel turn.
func (s *Server) handleChannelInbound(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "binding")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	id := r.PathValue("id")
	// Resolve the binding in the authenticated scope first: a foreign or
	// unknown id is a 404 and never reaches the channel host.
	binding, err := s.deps.ChannelAdmin.GetBinding(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	text := strVal(body["text"])
	if strings.TrimSpace(text) == "" {
		writeProblem(w, r, validationFailed("text is required", "/text"))
		return
	}
	platformMessageID := strVal(body["platform_message_id"])
	if platformMessageID == "" {
		writeProblem(w, r, validationFailed("platform_message_id is required", "/platform_message_id"))
		return
	}
	meta, _ := body["meta"].(map[string]any)
	if err := s.deps.ChannelAdmin.Ingest(r.Context(), ports.Inbound{
		BindingRef: ports.BindingRef{
			WorkspaceID:   p.WorkspaceID,
			EnvironmentID: p.EnvironmentID,
			ChannelID:     strVal(binding["channel_id"]),
			BindingID:     id,
		},
		Kind:              "message",
		Text:              text,
		PlatformMessageID: platformMessageID,
		Meta:              meta,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	// Ingest is idempotent: a duplicate platform message id is a 202 accepted
	// hit too (no second turn is created).
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "accepted", "binding_id": id})
}

// handleChannelOutbound serves POST /v1/channel-bindings/{id}/outbound: it
// normalizes one of the five ordered kinds and enqueues it on the binding's
// bounded queue. The request path never waits for the platform send.
func (s *Server) handleChannelOutbound(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireScope(w, r, "channels:write", "binding")
	if !ok {
		return
	}
	if s.deps.ChannelAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	id := r.PathValue("id")
	binding, err := s.deps.ChannelAdmin.GetBinding(r.Context(), envScope(p), id)
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	meta, _ := body["meta"].(map[string]any)
	if err := s.deps.ChannelAdmin.Deliver(r.Context(), ports.Outbound{
		BindingRef: ports.BindingRef{
			WorkspaceID:   p.WorkspaceID,
			EnvironmentID: p.EnvironmentID,
			ChannelID:     strVal(binding["channel_id"]),
			BindingID:     id,
		},
		Kind: strVal(body["kind"]),
		Text: strVal(body["text"]),
		Meta: meta,
	}); err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "queued", "binding_id": id})
}

// --- plugins ----------------------------------------------------------------

func (s *Server) handleInstallPlugin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "plugins:write"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	id, err := s.deps.PluginAdmin.Install(r.Context(), pluginSpec(body))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	out := map[string]any{"plugin_id": string(id)}
	addNotifierRefresh(out, s.refreshNotifiers(r.Context()))
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleListPlugins(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireScope(w, r, "plugins:read", "plugin"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	items, err := s.deps.PluginAdmin.List(r.Context(), queryLimit(r))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plugins": items})
}

func (s *Server) handleGetPlugin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireScope(w, r, "plugins:read", "plugin"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	out, err := s.deps.PluginAdmin.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStartPlugin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "plugins:write"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	id := ports.PluginID(r.PathValue("id"))
	row, err := s.deps.PluginAdmin.Get(r.Context(), string(id))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	if err := s.deps.PluginAdmin.Start(r.Context(), id); err != nil {
		writeProblem(w, r, err)
		return
	}
	// A source/process-form plugin is built and started by the plugin host.
	// The channel host only learns the live module, so a channel row whose
	// plugin key matches resolves to it (FR-C8). Builtin modules were already
	// registered at assembly. Registration failure is fail-closed: the plugin
	// is stopped instead of running with no routing.
	if strVal(row["integration"]) != "builtin" {
		if s.deps.ChannelAdmin == nil {
			_ = s.deps.PluginAdmin.Stop(r.Context(), id, "channel_host_unavailable")
			writeProblem(w, r, ports.ErrUnsupported)
			return
		}
		mod, ok := s.deps.PluginAdmin.Module(id)
		if !ok || mod == nil {
			_ = s.deps.PluginAdmin.Stop(r.Context(), id, "module_missing")
			writeProblem(w, r, &ports.Error{Code: "plugin_crashed", Message: "plugin started without a module", HTTPStatus: 502})
			return
		}
		if err := s.deps.ChannelAdmin.Register(r.Context(), mod); err != nil {
			_ = s.deps.PluginAdmin.Stop(r.Context(), id, "registration_failed")
			writeProblem(w, r, err)
			return
		}
	}
	// Refresh now, before the projection read: the plugin mutation has already
	// committed, and a failed Get must not leave the notifier set stale.
	refreshErr := s.refreshNotifiers(r.Context())
	out, err := s.deps.PluginAdmin.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	addNotifierRefresh(out, refreshErr)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleStopPlugin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "plugins:write"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	id := ports.PluginID(r.PathValue("id"))
	row, err := s.deps.PluginAdmin.Get(r.Context(), string(id))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	body, _ := readBody(r)
	reason, _ := body["reason"].(string)
	if err := s.deps.PluginAdmin.Stop(r.Context(), id, reason); err != nil {
		writeProblem(w, r, err)
		return
	}
	// Detach the stopped plugin's module by its plugin row key. Builtin modules
	// stay registered for the process lifetime; source and process modules are
	// owned by their plugin. A channel that still references a detached module
	// fails its next start/send with channel_module_missing instead of crashing
	// the host (FR-C8).
	if strVal(row["integration"]) != "builtin" && s.deps.ChannelAdmin != nil {
		if key := strVal(row["key"]); key != "" {
			s.deps.ChannelAdmin.Unregister(key)
		}
	}
	refreshErr := s.refreshNotifiers(r.Context())
	out, err := s.deps.PluginAdmin.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	addNotifierRefresh(out, refreshErr)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpgradePlugin(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdmin(w, r, "plugins:write"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	body, err := readBody(r)
	if err != nil {
		writeProblem(w, r, invalidRequest("invalid JSON body"))
		return
	}
	if err := s.deps.PluginAdmin.Upgrade(r.Context(), ports.PluginID(r.PathValue("id")), pluginSpec(body)); err != nil {
		writeProblem(w, r, err)
		return
	}
	refreshErr := s.refreshNotifiers(r.Context())
	out, err := s.deps.PluginAdmin.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	addNotifierRefresh(out, refreshErr)
	writeJSON(w, http.StatusOK, out)
}

// refreshNotifiers reconciles the process-form notifier set after a successful
// plugin mutation. It returns the error text for the response body so an
// operator can see a stale notifier set without the plugin operation being
// rolled back: the plugin change already committed.
func (s *Server) refreshNotifiers(ctx context.Context) string {
	if s.deps.NotifierAdmin == nil {
		return ""
	}
	if err := s.deps.NotifierAdmin.RefreshNotifiers(ctx); err != nil {
		log.Printf("api: notifier refresh after plugin admin change: %v", err)
		return err.Error()
	}
	return ""
}

// addNotifierRefresh attaches the refresh outcome only when it failed, keeping
// the plugin response shape unchanged on the normal path.
func addNotifierRefresh(out map[string]any, refreshErr string) {
	if out != nil && refreshErr != "" {
		out["notifier_refresh_error"] = refreshErr
	}
}

func (s *Server) handlePluginHealth(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireScope(w, r, "plugins:read", "plugin"); !ok {
		return
	}
	if s.deps.PluginAdmin == nil {
		writeProblem(w, r, ports.ErrUnsupported)
		return
	}
	h, err := s.deps.PluginAdmin.Health(r.Context(), ports.PluginID(r.PathValue("id")))
	if err != nil {
		writeProblem(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": h.Status, "detail": h.Detail})
}

func pluginSpec(body map[string]any) ports.PluginSpec {
	sp := ports.PluginSpec{
		Key:         strVal(body["key"]),
		Kind:        strVal(body["kind"]),
		Integration: strVal(body["integration"]),
		Version:     strVal(body["version"]),
	}
	if ep, ok := body["entrypoint"].([]any); ok {
		for _, x := range ep {
			if s, ok := x.(string); ok {
				sp.Entrypoint = append(sp.Entrypoint, s)
			}
		}
	}
	if cfg, ok := body["config"].(map[string]any); ok {
		sp.Config = cfg
	}
	return sp
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}
