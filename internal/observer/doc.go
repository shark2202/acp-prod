// Package observer implements the ACP Observer and Health ports: a bounded,
// redacted structured log queue with drop counting, span/log/metric emission,
// and healthz/readyz/metrics with write gating.
// Detailed design: detailed-design/observer.md.
package observer
