// Package notifier implements the ACP Notifier port.
// Detailed design: detailed-design/notifier.md. Stateless, policy-free,
// fail-safe: each Send dispatches exactly one channel and never touches a
// session or resource table. See notifier.go for the local inbox + callback
// outlets, registry.go for the builtin/source channel registry, process.go for
// the NDJSON JSON-RPC process form, and IngestReply for the inbound ReplySink
// handoff.
package notifier
