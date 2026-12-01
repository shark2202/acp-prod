// Package event implements the ACP EventLog, EventBus and Outbox ports over a
// single-writer SQLite database.
//
// Detailed design: detailed-design/event-bus-outbox.md. Events are appended in
// BEGIN IMMEDIATE transactions with a workspace-monotonic seq; readers use a
// committed snapshot under WAL. Live subscribers get a bounded in-process
// buffer so a slow consumer can never block the writer.
package event
