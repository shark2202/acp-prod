// Package approvalservice implements the ACP ApprovalService port
// (detailed-design/approval-service.md).
//
// It owns the approval request -> decide -> expire state machine. Decisions are
// made only by a human or by policy: agents have no decide path, so a calling
// agent principal is rejected (FR-MCP4). Every transition is a row-status CAS,
// so decide/expire/turn-end-revoke race safely and terminal states revoke
// nothing further.
package approvalservice
