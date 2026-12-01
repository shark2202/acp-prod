// Package app is the composition root (依赖注入组装层) for the single-process
// v1 runtime. Every port implementation is constructed here and injected via
// Components; no other package constructs dependencies directly
// (layering-and-modules.md §2 "由组装层集中注入").
//
// A0 defines this injection surface only; A1+ fills the fields in New. Until
// then all fields are nil and a startup guard rejects incomplete wiring.
package app

import "acpprod/internal/ports"

// Components holds the wired port implementations.
type Components struct {
	ResourceStore  ports.ResourceStore
	Idempotency    ports.IdempotencyStore
	EventLog       ports.EventLog
	EventBus       ports.EventBus
	Outbox         ports.Outbox
	Supervisor     ports.Supervisor
	TurnQueue      ports.TurnQueue
	AgentAdapter   ports.AgentAdapter
	Scheduler      ports.Scheduler
	ConfigProvider ports.ConfigProvider
	SchemaRegistry ports.SchemaRegistry
	SecretResolver ports.SecretResolver
	Authenticator  ports.Authenticator
	Authorizer     ports.Authorizer
	RateLimiter    ports.RateLimiter
	WebhookMatcher ports.WebhookMatcher
	Sender         ports.SenderTransport
	ChannelHost    ports.ChannelHost
	Sentinel       ports.SentinelEvaluator
	Notifier       ports.Notifier
	MCPToolAdapter ports.MCPToolAdapter
	Approval       ports.ApprovalService
	PluginHost     ports.PluginHost
	ObjectStore    ports.ObjectStore
	Observer       ports.Observer
	Health         ports.Health
	CLI            ports.CLI
}

// Required returns the port fields a runnable runtime must have wired. A1+
// grows this set as features land; the order is stable for diagnostics.
func (c Components) Required() map[string]bool {
	return map[string]bool{
		"ResourceStore":  c.ResourceStore != nil,
		"EventLog":       c.EventLog != nil,
		"Supervisor":     c.Supervisor != nil,
		"TurnQueue":      c.TurnQueue != nil,
		"SecretResolver": c.SecretResolver != nil,
	}
}

// Missing returns the names of required components that are nil. A non-empty
// result means the runtime must refuse to start (fail closed).
func (c Components) Missing() []string {
	required := c.Required()
	// Iterate a fixed order so output is deterministic.
	order := []string{"ResourceStore", "EventLog", "Supervisor", "TurnQueue", "SecretResolver"}
	var missing []string
	for _, name := range order {
		if !required[name] {
			missing = append(missing, name)
		}
	}
	return missing
}
