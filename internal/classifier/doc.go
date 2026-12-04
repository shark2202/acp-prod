// Package classifier implements the optional HTTP adapter behind
// ports.ClassifyFn (FR-SEN4).
//
// The adapter is deliberately small and bounded: one JSON request per park,
// one strict JSON verdict response, a hard per-call deadline, and a bounded
// response body. It never logs, stores, or echoes the API key.
//
// Wire contract (v1):
//
//	POST <ACP_PROD_CLASSIFIER_URL>
//	Content-Type: application/json
//	Authorization: Bearer <resolved ACP_PROD_CLASSIFIER_API_KEY>   (optional)
//
//	{"model":"<ACP_PROD_CLASSIFIER_MODEL>","session_id":"sess_...",
//	 "waiting_seconds":123,"last_report":"..."}
//
//	200 {"kind":"continue"|"needs_human"|"errored","reason":"...","confidence":0.9}
//
// A malformed body, an unknown field, an unknown verdict (including "done"),
// a non-2xx status, a timeout, or a transport failure is returned as an error
// with the fail-safe "errored" verdict. The Sentinel evaluator turns every
// classifier failure into NOOP, never a nudge or escalation (docs/15 §5).
package classifier
