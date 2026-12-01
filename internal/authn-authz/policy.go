package authn

// Permission policy for agent tool calls (A1-3 / FR-A1–A3).
//
// This is the pure decision function the Supervisor will call when an agent
// issues session/request_permission. Splitting it out keeps the security
// rule testable without a live agent and makes the failure mode explicit:
// unattended or expired requests are denied, never allowed.

// Permission classes an agent tool falls into.
const (
	ClassRead    = "read"
	ClassWrite   = "write"
	ClassExecute = "execute"
)

// Session permission policies (docs/03-domain-model.md §5).
const (
	PolicyApproveAll   = "approve-all"
	PolicyApproveReads = "approve-reads"
	PolicyDenyAll      = "deny-all"
)

// Permission verdicts.
const (
	VerdictAllow   = "allow"
	VerdictDeny    = "deny"
	VerdictPending = "pending" // needs a human/policy decision via ApprovalService
)

// ResolvePermission returns the verdict for one permission request.
//
//   - timedOut: the 5-minute decision window elapsed -> deny (FR-A3).
//   - decided != nil: an explicit human/policy decision wins.
//   - interactive=false: unattended/non-interactive -> deny (fail closed, FR-A2).
//   - otherwise the session policy applies; the default is approve-reads,
//     which auto-approves reads and sends writes/executes to approval.
//
// Unknown policies and classes fail closed (deny).
func ResolvePermission(policy, class string, interactive bool, decided *bool, timedOut bool) string {
	if timedOut {
		return VerdictDeny
	}
	if decided != nil {
		if *decided {
			return VerdictAllow
		}
		return VerdictDeny
	}
	if !interactive {
		return VerdictDeny
	}
	switch policy {
	case "", PolicyApproveReads:
		if class == ClassRead {
			return VerdictAllow
		}
		return VerdictPending
	case PolicyApproveAll:
		return VerdictAllow
	case PolicyDenyAll:
		return VerdictDeny
	default:
		return VerdictDeny
	}
}
