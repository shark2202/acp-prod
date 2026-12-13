---
name: verify-acp-prod
description: Drive the real acp-prod server (Go, HTTP /v1 control plane + CLI + MCP) from a clean data dir and capture proof. Use when asked to verify a feature end to end, reproduce a bug against the running product, or produce acceptance evidence for this repo.
---

# Verify acp-prod

acp-prod is a **server + thin CLI**, not a web UI. The user-facing surface is the HTTP `/v1` control
plane (plus `acp-prod` CLI and the MCP tool surface). Everything below drives the real binary built
from this checkout; nothing uses test-only endpoints.

Two instances can run side by side: each run gets its own temp `work root` (bin/data/config), its own
free port and its own bearer token. `scripts/up.sh` does that. **Never drive a server you did not
start** — check `DOCTOR` output for the base URL you expect.

## Launch

```bash
bash .agents/skills/verify-acp-prod/scripts/up.sh          # builds 4 binaries, starts server, waits ready
# → prints BASE_URL / TOKEN / WORK_DIR, and writes $WORK_DIR/env.sh
```

What it does (do not reimplement):

- builds `acp-prod`, `fake-agent`, `acp-mcp`, `acp` into `$WORK/bin` with `CGO_ENABLED=0`;
- creates `$WORK/{data,config}`, picks a free port, and starts:

  ```
  acp-prod --listen 127.0.0.1:$PORT --db $WORK/data/acp.db --object-root $WORK/data/objects \
           --config-root $WORK/config --agent-key fake --agent-cmd $WORK/bin/fake-agent
  ```

  with `ACP_PROD_TOKEN`, `ACP_PROD_RATE_LIMIT=600`, `ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE=1`;
- readiness = `GET /healthz` **and** `GET /readyz` both 200 (a process answering is not "usable");
- `fake` is pre-registered by `--agent-key fake`, so tests never seed agents by hand.

Teardown: `bash .agents/skills/verify-acp-prod/scripts/down.sh` (SIGTERM the pid in `$WORK/pid`,
wait, then delete the work root). Evidence lives outside the work root and survives.

## Doctor

```bash
bash .agents/skills/verify-acp-prod/scripts/doctor.sh      # reads $WORK_DIR/env.sh
```

Answers "is this instance worth driving?" — process alive, `healthz`/`readyz` 200, and
`GET /v1/whoami` with the bearer token returns the deployment identity. If `whoami` 401s, the token
or the base URL belongs to another instance: stop and relaunch, do not keep driving.

## Drive

`curl` against `$BASE_URL` with `Authorization: Bearer $TOKEN` and `Content-Type: application/json`.
Stable handles are the route paths, not screenshots:

| Step | Call | Expect |
|---|---|---|
| create session | `POST /v1/sessions` `{"agent":"fake","name":"verify"}` | 201 `{session_id}` |
| read session | `GET /v1/sessions/{id}` | 200, `status` ∈ idle/provisioning/running/waiting |
| inject turn | `POST /v1/sessions/{id}/turns` `{"text":"..."}` | 202 `{turn_id}` |
| poll turn | `GET /v1/turns/{turn_id}` | 200 until `status` ∈ succeeded/failed/cancelled |
| list turns | `GET /v1/sessions/{id}/turns?limit=20` | 200, array contains `turn_id` |
| close | `DELETE /v1/sessions/{id}` | 204; then `GET` shows `status: closed`; unknown id → 404 |

`POST /v1/sessions/{id}/turns` is the **single execution primitive**: triggers, channel inbound,
approval replies and supervision nudges all land there. If a mechanism looks broken, first prove
whether the turn itself arrived (existence of `turn_id` + `turn.queued`).

## Evidence

Write to `.verify/acp-prod/<UTC-ts>/` in the repo (git-ignored), one file per proof:

- `cmd.txt` — the exact curl commands with the token redacted;
- `response-*.json` — raw bodies, unformatted;
- `turns.json`, `session.json` — the state you read after the action;
- `server.log` — tail from `$WORK/server.log` (copy, do not symlink: cleanup deletes `$WORK`);
- `proof.md` — one paragraph: action, expected, observed, PASS/FAIL.

Proof standards: exercise the user path above, capture **action + resulting state** (not just the
last response), and verify the side effect separately — `GET /v1/sessions/{id}/turns` must contain
the turn that `POST` returned, and the turn's `output` must be the agent's reply text. A 202 alone
proves only that the request was accepted.

Known gap to record honestly: `make a0` is **flaky**, not stably red. Two tests fail depending on
machine load — `TestRuntimeSSEResumeLargeBacklogNoLoss` (SSE backlog: 1492/1500 seqs within 20 s) and
`TestReadSurfacesTurnsAgentsTriggerRuns` (passed once, failed on `-count=5`). The public API does return
`output` (verified `"output": "fake reply"`), so a turn-text journey should assert on the API; do not
report a flaky unit test as a product defect, and do not report it as green either.

## Cleanup

```bash
bash .agents/skills/verify-acp-prod/scripts/down.sh
ls .verify/acp-prod/            # must still contain the proof
```

`down.sh` kills only the pid it recorded. Never `pkill acp-prod` — that kills the user's own dev
server. Never delete `.verify/`.

## Baseline

`baseline.md` is the acceptance baseline: gate thresholds (layer 1), product metrics (layer 2 — **not
measured today**, do not report them as met), and the evidence contract (layer 3).

```bash
bash .agents/skills/verify-acp-prod/scripts/baseline.sh                  # G2–G7, ~10 s
BASELINE_A0=1 BASELINE_ACCEPTANCE=1 bash .agents/skills/verify-acp-prod/scripts/baseline.sh
```

Exit 0 only when every gate passes; `SKIP` is printed as SKIP and never counted as a pass.

## Helpers

| Script | Invocation | Purpose |
|---|---|---|
| `scripts/up.sh` | `bash .agents/skills/verify-acp-prod/scripts/up.sh` | build + start + write `$WORK_DIR/env.sh` |
| `scripts/doctor.sh` | `bash .agents/skills/verify-acp-prod/scripts/doctor.sh` | read-only health/auth verdict |
| `scripts/down.sh` | `bash .agents/skills/verify-acp-prod/scripts/down.sh` | stop the instance we started |
| `scripts/baseline.sh` | `bash .agents/skills/verify-acp-prod/scripts/baseline.sh` | run the gate baseline and record it under `.verify/` |

## Feature map

`.agents/skills/verify-acp-prod/features/README.md` indexes the journeys. Drive the one you are
verifying; a proof that only exercises `POST /v1/sessions` is not a proof of the feature.
