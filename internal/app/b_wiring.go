package app

import (
	"context"

	"acpprod/internal/ports"
	sender "acpprod/internal/sender-transport"
)

// senderAdminAdapter lets the access plane call the sender dispatcher through
// map-shaped bodies without importing the sender implementation (B). The CRUD
// and message projections are promoted from *sender.Dispatcher; only the
// request/reply shapes are translated here.
type senderAdminAdapter struct {
	*sender.Dispatcher
}

func (a *senderAdminAdapter) AcceptMessage(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	req := sender.SendRequest{
		Kind:           bstr(body, "kind"),
		SenderID:       bstr(body, "sender_id"),
		SenderKey:      bstr(body, "sender_key"),
		To:             bstrSlice(body["to"]),
		Subject:        bstr(body, "subject"),
		Body:           bstr(body, "body"),
		Headers:        bstrMap(body["headers"]),
		SessionID:      bstr(body, "session_id"),
		IdempotencyKey: bstr(body, "idempotency_key"),
	}
	return a.Dispatcher.Accept(ctx, env, req)
}

func (a *senderAdminAdapter) ProcessMessage(ctx context.Context, messageID string) error {
	return a.Dispatcher.Process(ctx, messageID)
}

func (a *senderAdminAdapter) ReplayMessage(ctx context.Context, env ports.EnvScope, id string) (map[string]any, error) {
	return a.Dispatcher.Replay(ctx, env, id)
}

func (a *senderAdminAdapter) RouteReply(ctx context.Context, env ports.EnvScope, body map[string]any) (map[string]any, error) {
	return a.Dispatcher.RouteReply(ctx, env, sender.InboundReply{
		ConversationToken: bstr(body, "conversation_token"),
		From:              bstr(body, "from"),
		Text:              bstr(body, "text"),
	})
}

func bstr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func bstrSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func bstrMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		if s, ok := x.(string); ok {
			out[k] = s
		}
	}
	return out
}
