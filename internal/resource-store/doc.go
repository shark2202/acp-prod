// Package resource implements the ACP ResourceStore and IdempotencyStore
// ports over a single-writer SQLite database.
//
// Detailed design: detailed-design/resource-store.md. All writes go through
// BEGIN IMMEDIATE transactions (single writer); reads tolerate concurrent
// committed snapshots under WAL. Resource rows live in the generic
// config_resource table keyed by the double scope (workspace, environment).
package resource
