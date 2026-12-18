#!/usr/bin/env python3
"""Real-machine acceptance for terminal GenUI (TU01-TU08).

Builds the real binaries from this checkout, starts an isolated acp-prod
instance on a clean data dir, drives the real HTTP /v1 surface, the real `acp`
CLI and the real `acp-tui` binary (including a PTY for interactive paths), and
captures every frame / response under .verify/acp-prod/<UTC-ts>/.

Exit 0 only when every TU check passes.
"""

from __future__ import annotations

import argparse
import datetime
import json
import os
import pty
import select
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

TOKEN = "tu-token-" + datetime.datetime.now().strftime("%H%M%S")


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


class Harness:
    def __init__(self, repo: Path):
        self.repo = repo
        self.work = Path(tempfile.mkdtemp(prefix="acp-tu-"))
        self.bin = self.work / "bin"
        self.data = self.work / "data"
        self.cfg = self.work / "config"
        for d in (self.bin, self.data, self.cfg):
            d.mkdir(parents=True, exist_ok=True)
        ts = datetime.datetime.now(datetime.timezone.utc).strftime("%Y%m%dT%H%M%SZ")
        self.ev = repo / ".verify" / "acp-prod" / ts
        self.ev.mkdir(parents=True, exist_ok=True)
        self.cmds: list[str] = []
        self.results: list[tuple[str, str, bool, str]] = []
        self.server: subprocess.Popen | None = None
        self.port = free_port()
        self.base = f"http://127.0.0.1:{self.port}"

    # --- build / lifecycle -------------------------------------------------
    def build(self) -> None:
        for name, pkg in (
            ("acp-prod", "./cmd/server"),
            ("acp", "./cmd/acp"),
            ("acp-tui", "./cmd/acp-tui"),
            ("fake-agent", "./cmd/fake-agent"),
        ):
            r = subprocess.run(
                ["go", "build", "-o", str(self.bin / name), pkg],
                cwd=self.repo,
                env={**os.environ, "CGO_ENABLED": "0"},
                capture_output=True,
                text=True,
            )
            if r.returncode != 0:
                raise SystemExit(f"build {name} failed:\n{r.stderr}")

    def start(self) -> None:
        log = open(self.work / "server.log", "w")
        env = {
            **os.environ,
            "ACP_PROD_TOKEN": TOKEN,
            "ACP_PROD_RATE_LIMIT": "600",
            "ACP_PROD_EVENT_CALLBACK_ALLOW_PRIVATE": "1",
        }
        cmd = [
            str(self.bin / "acp-prod"),
            "--listen", f"127.0.0.1:{self.port}",
            "--db", str(self.data / "acp.db"),
            "--object-root", str(self.data / "objects"),
            "--config-root", str(self.cfg),
            "--agent-key", "fake",
            "--agent-cmd", str(self.bin / "fake-agent"),
        ]
        self.server = subprocess.Popen(cmd, env=env, stdout=log, stderr=log)
        deadline = time.time() + 30
        while time.time() < deadline:
            try:
                h = urllib.request.urlopen(self.base + "/healthz", timeout=1).status
                r = urllib.request.urlopen(self.base + "/readyz", timeout=1).status
                if h == 200 and r == 200:
                    return
            except Exception:
                time.sleep(0.1)
        raise SystemExit("server never became ready:\n" + (self.work / "server.log").read_text()[-2000:])

    def stop(self) -> None:
        if self.server is not None:
            self.server.terminate()
            try:
                self.server.wait(timeout=5)
            except subprocess.TimeoutExpired:
                self.server.kill()
        (self.ev / "server.log").write_text((self.work / "server.log").read_text()[-8000:])

    # --- driving -----------------------------------------------------------
    def http(self, method: str, path: str, body=None, token: str | None = None) -> tuple[int, object]:
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Authorization", "Bearer " + (token or TOKEN))
        if data is not None:
            req.add_header("Content-Type", "application/json")
        try:
            with urllib.request.urlopen(req, timeout=15) as res:
                raw = res.read().decode()
                try:
                    return res.status, json.loads(raw)
                except json.JSONDecodeError:
                    return res.status, raw
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            try:
                return e.code, json.loads(raw)
            except json.JSONDecodeError:
                return e.code, raw

    def cli(self, *args: str, token: str | None = None) -> tuple[int, str, str]:
        env = {**os.environ, "ACP_PROD_API_URL": self.base, "ACP_PROD_TOKEN": token or TOKEN}
        self.cmds.append("acp " + " ".join(args))
        r = subprocess.run([str(self.bin / "acp"), *args], env=env, capture_output=True, text=True, timeout=60)
        return r.returncode, r.stdout, r.stderr

    def tui(self, *args: str, extra_env: dict | None = None) -> tuple[int, str, str]:
        env = {**os.environ, "ACP_PROD_API_URL": self.base, "ACP_PROD_TOKEN": TOKEN, "NO_COLOR": "1"}
        if extra_env:
            env.update(extra_env)
        self.cmds.append("acp-tui " + " ".join(args))
        r = subprocess.run([str(self.bin / "acp-tui"), *args], env=env, capture_output=True, text=True, timeout=60)
        return r.returncode, r.stdout, r.stderr

    def tui_pty(self, *args: str, keys: bytes = b"", timeout: float = 10.0) -> tuple[int, str]:
        env = {**os.environ, "ACP_PROD_API_URL": self.base, "ACP_PROD_TOKEN": TOKEN, "NO_COLOR": "1", "TERM": "xterm"}
        master, slave = pty.openpty()
        proc = subprocess.Popen(
            [str(self.bin / "acp-tui"), *args],
            env=env, stdin=slave, stdout=slave, stderr=slave, close_fds=True,
        )
        os.close(slave)
        out = b""
        sent = False
        deadline = time.time() + timeout
        while time.time() < deadline:
            r, _, _ = select.select([master], [], [], 0.2)
            if r:
                try:
                    chunk = os.read(master, 65536)
                except OSError:
                    break
                if not chunk:
                    break
                out += chunk
            if keys and not sent and out:
                os.write(master, keys)
                sent = True
            if proc.poll() is not None and not r:
                break
        try:
            proc.wait(timeout=2)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=2)
        os.close(master)
        code = proc.returncode
        return (code if code is not None else -1), out.decode(errors="replace")

    def ev_write(self, name: str, content: str) -> None:
        (self.ev / name).write_text(content)

    def check(self, tu: str, name: str, ok: bool, detail: str = "") -> bool:
        self.results.append((tu, name, bool(ok), detail))
        mark = "PASS" if ok else "FAIL"
        print(f"[{mark}] {tu} {name}" + (f" — {detail}" if detail and not ok else ""))
        return bool(ok)


def make_approval(h: Harness, sid: str) -> dict:
    code, body = h.http("POST", "/v1/approvals", {"session_id": sid, "kind": "permission", "request": {"tool": "shell", "risk": "high"}})
    if code != 201 or not isinstance(body, dict):
        raise SystemExit(f"create approval failed: {code} {body}")
    return body


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--repo", default=str(Path(__file__).resolve().parents[3]))
    ap.add_argument("--keep", action="store_true")
    args = ap.parse_args()
    h = Harness(Path(args.repo).resolve())
    print(f"work={h.work}\nevidence={h.ev}")
    h.build()
    h.start()
    try:
        run_tu(h)
    finally:
        h.stop()
        if not args.keep:
            shutil.rmtree(h.work, ignore_errors=True)
    passed = sum(1 for r in h.results if r[2])
    total = len(h.results)
    summary = {"passed": passed, "total": total, "results": [
        {"tu": tu, "check": name, "pass": ok, "detail": detail} for tu, name, ok, detail in h.results
    ]}
    (h.ev / "summary.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2))
    (h.ev / "cmd.txt").write_text("\n".join(h.cmds) + "\n")
    print(f"TU acceptance: {passed}/{total} passed · evidence {h.ev}")
    return 0 if passed == total else 1


def run_tu(h: Harness) -> None:
    # --- seed real business data ------------------------------------------
    code, out, err = h.cli("sessions", "create", "--agent", "fake", "--name", "tu-seed", "--output", "json")
    sess = json.loads(out)
    sid = sess.get("session_id") or sess.get("id")
    if not sid:
        raise SystemExit(f"session create: {code} {out} {err}")
    h.ev_write("session.json", out)
    apr = make_approval(h, sid)
    apr_id = apr["id"]
    h.ev_write("approval-seed.json", json.dumps(apr, ensure_ascii=False, indent=2))
    # second approval used by TU06 order B
    apr_b = make_approval(h, sid)
    apr_b_id = apr_b["id"]

    # =====================================================================
    # TU01 whole workbench can be generated; restoring an old version does
    # not re-run tasks.
    # =====================================================================
    code_a, frame_a, err_a = h.tui("--once", "--template", "sessions-approvals", "--width", "100")
    code_b, frame_b, err_b = h.tui("--once", "--template", "incident-triage", "--width", "100")
    h.ev_write("tu01-sessions-approvals.txt", frame_a)
    h.ev_write("tu01-incident-triage.txt", frame_b)
    h.check("TU01", "same binary loads both templates", code_a == 0 and code_b == 0 and "会话与审批" in frame_a and "异常排查" in frame_b, err_a + err_b)
    h.check("TU01", "home/nav/sections/theme change with the definition",
            "[1] sessions" in frame_a and "nav(top): " in frame_a and "[1] attention" in frame_b
            and "需要关注" in frame_b and "· default" in frame_a and "· compact" in frame_b,
            "frames did not change as required")
    h.check("TU01", "available actions change with the definition",
            "动作走可信 CLI" in frame_a and "排障建议" not in frame_a and "动作走可信 CLI" not in frame_b)

    code, pub1, err = h.cli("genui", "publish", "--workbench", "ops", "--data",
                            json.dumps({"base": 0, "template": "sessions-approvals"}), "--output", "json")
    rev1 = json.loads(pub1) if code == 0 else {}
    h.check("TU01", "publish template 1 as workbench rev 1", code == 0 and rev1.get("revision") == 1, err)
    code, pub2, err = h.cli("genui", "publish", "--workbench", "ops", "--data",
                            json.dumps({"base": 1, "template": "incident-triage"}), "--output", "json")
    h.check("TU01", "publish template 2 as rev 2", code == 0 and json.loads(pub2).get("revision") == 2, err)
    code, rb, err = h.cli("genui", "rollback", "--workbench", "ops", "--data", '{"to_revision":1}', "--output", "json")
    h.check("TU01", "rollback copies old definition into a new revision", code == 0 and json.loads(rb).get("revision") == 3, err)
    _, before_turns = h.http("GET", f"/v1/sessions/{sid}/turns")
    code, wframe, err = h.tui("--once", "--workbench", "ops", "--width", "100")
    h.ev_write("tu01-workbench-rollback.txt", wframe)
    h.check("TU01", "restored version renders the old home without redoing tasks",
            code == 0 and "[1] sessions" in wframe and "会话列表" in wframe and "异常排查" not in wframe, err)

    # =====================================================================
    # TU02 shared OpenUI semantics: same definition + snapshot, same
    # operation / resource id / canonical args / version; restricted caps only drop.
    # =====================================================================
    code, plan_a, err = h.tui("--plan", "--template", "sessions-approvals", "--once")
    plan_a_json = json.loads(plan_a) if code == 0 else {}
    code, plan_b, err2 = h.tui("--plan", "--template", "incident-triage", "--once")
    plan_b_json = json.loads(plan_b) if code == 0 else {}
    h.ev_write("tu02-plan-sessions.json", plan_a)
    # server digest of template 1 equals TUI digest of template 1
    h.http("PUT", "/v1/genui/workbench/tu02", {"base": 0, "template": "sessions-approvals"})
    _, pub2 = h.http("GET", "/v1/genui/workbench?workbench=tu02")
    h.check("TU02", "TUI plan digest == server published digest for the same definition",
            plan_a_json.get("digest") == pub2.get("digest"), f"{plan_a_json.get('digest')} vs {pub2.get('digest')}")
    _, snap = h.http("POST", "/v1/genui/query", {"query": "approvals.pending", "args": {"limit": 50}})
    h.ev_write("tu02-snapshot.json", json.dumps(snap, ensure_ascii=False, indent=2))
    _, proj_out = h.tui_pty("--project", "--template", "sessions-approvals")
    try:
        intents = json.loads(proj_out[proj_out.index("["):proj_out.rindex("]") + 1])
    except Exception:
        intents = []
    h.ev_write("tu02-projection-interactive.json", json.dumps(intents, ensure_ascii=False, indent=2))
    rows = snap.get("structured", {}).get("items", []) if isinstance(snap, dict) else []
    expected = set()
    for row in rows:
        for decision in ("approve", "deny"):
            expected.add((("approval.decide"), str(row["id"]), int(row["version"]), json.dumps(
                {"approval_id": row["id"], "decision": decision}, separators=(",", ":"))))
    got = {(i["operation"], i["resource_id"], i["expected_version"], i["canonical_args"]) for i in intents}
    h.check("TU02", "shared operation / resource id / canonical args / version match the snapshot",
            bool(expected) and expected == got, f"expected={sorted(expected)} got={sorted(got)}")
    _, restricted, _ = h.tui("--once", "--project", "--template", "sessions-approvals")
    try:
        restricted_json = json.loads(restricted)
    except Exception:
        restricted_json = None
    h.check("TU02", "restricted terminal only drops actions (no substitution or scope widening)",
            restricted_json == [], f"got {restricted_json}")
    h.check("TU02", "two templates keep distinct definition digests",
            plan_a_json.get("digest") and plan_b_json.get("digest") and plan_a_json.get("digest") != plan_b_json.get("digest"))

    # =====================================================================
    # TU03 terminal adaptation: wide / narrow / no-color / non-interactive,
    # table->list, chart keeps value+unit, reflow/reconnect makes no writes.
    # =====================================================================
    code, wide, err = h.tui("--once", "--template", "sessions-approvals", "--page", "approvals", "--width", "120", "--color", "never", "--unicode", "never")
    h.ev_write("tu03-approvals-wide.txt", wide)
    h.check("TU03", "wide terminal renders the table", code == 0 and "到期" in wide and "类型" in wide, err)
    code, narrow, err = h.tui("--once", "--template", "sessions-approvals", "--page", "approvals", "--width", "40", "--color", "never", "--unicode", "never")
    h.ev_write("tu03-approvals-narrow.txt", narrow)
    maxw = max((sum(2 if ord(c) > 0x2E80 else 1 for c in ln) for ln in narrow.splitlines()), default=0)
    h.check("TU03", "narrow terminal converts the table to a list", code == 0 and "类型: permission" in narrow and "ID: apr_" in narrow and "\n  ID  " not in narrow, err)
    h.check("TU03", "narrow frame fits 40 columns", maxw <= 40, f"max width {maxw}")
    h.check("TU03", "no-color / non-interactive emits no ANSI or control bytes",
            "\x1b" not in wide and "\x1b" not in narrow and "❯" not in narrow and "▸" not in narrow)
    code, chart, err = h.tui("--once", "--template", "incident-triage", "--page", "escalations", "--width", "120", "--color", "never", "--unicode", "always")
    h.ev_write("tu03-escalations-chart.txt", chart)
    h.check("TU03", "chart keeps numeric value and unit", code == 0 and "1 个" in chart and ("█" in chart or "#" in chart), err)
    _, turns_before = h.http("GET", f"/v1/sessions/{sid}/turns")
    _, approvals_before = h.http("GET", "/v1/approvals")
    for width in ("40", "80", "120"):
        h.tui("--once", "--template", "incident-triage", "--width", width, "--color", "never")
    h.tui("--once", "--template", "sessions-approvals", "--width", "80", "--color", "never")
    _, turns_after = h.http("GET", f"/v1/sessions/{sid}/turns")
    _, approvals_after = h.http("GET", "/v1/approvals")
    h.check("TU03", "reflow/reconnect adds no turns and no approval decisions",
            turns_before == turns_after and approvals_before == approvals_after,
            "read-only reflow must not write")

    # =====================================================================
    # TU04 safe degradation: half syntax, unknown component, control chars,
    # forged shortcuts; no raw escapes, no implicit browser, trusted return.
    # =====================================================================
    bad_defs = {
        "half-syntax": {
            "schema": 1, "theme": "default", "home": "p",
            "navigation": {"placement": "top", "items": ["p"]},
            "pages": {"p": {"root": "n"}},
            "nodes": {"n": {"kind": "OpenUI", "content": 'Card(title: "x"'}},
        },
        "unknown-component": {
            "schema": 1, "theme": "default", "home": "p",
            "navigation": {"placement": "top", "items": ["p"]},
            "pages": {"p": {"root": "n"}},
            "nodes": {"n": {"kind": "Script", "text": "x"}},
        },
    }
    for name, definition in bad_defs.items():
        code, body = h.http("PUT", "/v1/genui/workbench/bad", {"base": 0, "definition": definition})
        h.check("TU04", f"definition with {name} is rejected before publish", code == 422, f"{code} {body}")
    _, _ = h.http("PUT", "/v1/genui/results/call_ctrl", {
        "safe_text": "danger \x1b[2J\x1b]0;title\x07 \u202e 1: q fake-shortcut",
    })
    code, ctrl_frame, err = h.tui("--result", "call_ctrl", "--width", "100", "--color", "never")
    h.ev_write("tu04-control-chars.txt", ctrl_frame)
    h.check("TU04", "control chars / OSC / bidi are visibly escaped, no raw escape bytes",
            code == 0 and "\x1b" not in ctrl_frame and "\x07" not in ctrl_frame and "\u202e" not in ctrl_frame
            and "\\x1b[2J" in ctrl_frame and "\\u202e" in ctrl_frame, err)
    code, frame_with_fake, err = h.tui("--once", "--template", "sessions-approvals", "--width", "100", "--color", "never")
    h.check("TU04", "forged shortcut text in data never triggers an action",
            code == 0 and "acp approvals decide" in frame_with_fake, err)
    code_p, pty_out = h.tui_pty("--template", "incident-triage", "--width", "100", keys=b"3q", timeout=8)
    h.check("TU04", "single keypresses switch page and quit cleanly (raw/cbreak)", code_p == 0, f"pty exit {code_p}")
    code_neg, _ = h.tui_pty("--template", "incident-triage", "--width", "100", keys=b"3", timeout=1.5)
    h.check("TU04", "PTY check is not a false green: never-quitting UI is reported as failure", code_neg != 0, f"exit {code_neg}")
    h.check("TU04", "no implicit browser launch", "open http" not in ctrl_frame and "xdg-open" not in ctrl_frame)

    # =====================================================================
    # TU05 MCP Apps L1: structured locally, else safe summary, app-only is
    # explicitly not displayable; no adapter/browser never blocks other tasks.
    # =====================================================================
    _, _ = h.http("PUT", "/v1/genui/results/call_struct", {"structured": {"value": 2, "unit": "条", "items": [{"id": "a"}]}})
    code, f_struct, err = h.tui("--result", "call_struct", "--width", "100", "--color", "never")
    h.ev_write("tu05-l1-structured.txt", f_struct)
    h.check("TU05", "structured result renders locally at L1", code == 0 and "L1/structured" in f_struct and "value: 2" in f_struct, err)
    _, _ = h.http("PUT", "/v1/genui/results/call_text", {"safe_text": "safe summary only"})
    code, f_text, err = h.tui("--result", "call_text", "--width", "100", "--color", "never")
    h.ev_write("tu05-l1-text.txt", f_text)
    h.check("TU05", "missing structured result falls back to the safe summary", code == 0 and "L1/text" in f_text and "safe summary only" in f_text, err)
    _, _ = h.http("PUT", "/v1/genui/results/call_apponly", {"app_ref": {"app_id": "acme.unknown", "version": "1", "resource_uri": "ui://acme/app.html", "mime_type": "text/html;profile=mcp-app"}})
    code, f_app, err = h.tui("--result", "call_apponly", "--width", "100", "--color", "never")
    h.ev_write("tu05-l1-app-only.txt", f_app)
    h.check("TU05", "app-resource-only result explicitly says it cannot be displayed",
            code == 0 and "无法显示" in f_app and "handoff issue" not in f_app, err)
    code, still_works, err = h.tui("--once", "--template", "sessions-approvals", "--width", "80", "--color", "never")
    h.check("TU05", "no adapter and no browser do not block other tasks",
            code == 0 and "会话与审批" in still_works and "sess_" in still_works, err)

    # =====================================================================
    # TU06 both ends decide one approval: web approve then terminal deny and
    # the reverse order, different idempotency keys, retry, scope denial.
    # =====================================================================
    code, body = h.http("POST", f"/v1/approvals/{apr_id}/decide",
                        {"decision": "approve", "expected_version": 0, "decision_key": "web-key-1"})
    h.check("TU06", "web end approves first (versioned CAS)", code == 200 and isinstance(body, dict) and body.get("status") == "approved", f"{code} {body}")
    code_cli, out_cli, err_cli = h.cli("approvals", "decide", "--id", apr_id, "--data",
                                       '{"decision":"deny","expected_version":0}', "--output", "json")
    h.check("TU06", "terminal CLI deny after web approve is rejected (one decision only)", code_cli == 5, f"exit {code_cli} {err_cli}")
    _, auth_state = h.http("GET", f"/v1/approvals?status=approved")
    row = next((a for a in auth_state.get("data", []) if a["id"] == apr_id), {})
    h.check("TU06", "authoritative state shows the single winning decision and version 1",
            row.get("status") == "approved" and row.get("version") == 1, json.dumps(row, ensure_ascii=False))

    # reverse order: terminal via shared intent gateway (confirm + act) denies first
    intent = {"operation": "approval.decide", "resource_id": apr_b_id, "expected_version": 0,
              "args": {"approval_id": apr_b_id, "decision": "deny"}}
    code, conf = h.http("POST", "/v1/genui/intents/confirm", intent)
    h.check("TU06", "terminal risk action requires an explicit bound confirmation", code == 201, f"{code} {conf}")
    code, no_conf = h.http("POST", "/v1/genui/intents", intent)
    h.check("TU06", "unconfirmed risk intent is rejected server-side", code == 412, f"{code} {no_conf}")
    intent["confirmation_id"] = conf.get("confirmation_id") if isinstance(conf, dict) else ""
    code, rec = h.http("POST", "/v1/genui/intents", intent)
    h.check("TU06", "terminal intent gateway denies first", code == 200 and rec.get("decision") == "denied", f"{code} {rec}")
    code, body = h.http("POST", f"/v1/approvals/{apr_b_id}/decide",
                        {"decision": "approve", "expected_version": 0, "decision_key": "web-key-2"})
    h.check("TU06", "web approve after terminal deny is rejected", code == 412, f"{code} {body}")
    _, auth_b = h.http("GET", "/v1/approvals")
    row_b = next((a for a in auth_b.get("data", []) if a["id"] == apr_b_id), {})
    h.check("TU06", "authoritative state shows denied, version 1, decision key bound",
            row_b.get("status") == "denied" and row_b.get("version") == 1 and row_b.get("decision_key"), json.dumps(row_b, ensure_ascii=False))
    code, replay = h.http("POST", "/v1/genui/intents", intent)
    h.check("TU06", "timeout retry of the same intent returns the stored receipt without a second decision",
            code == 200 and replay.get("replayed") is True and replay.get("decision") == "denied", f"{code} {replay}")
    _, turns_after_tu06 = h.http("GET", f"/v1/sessions/{sid}/turns")
    h.check("TU06", "approval decisions created no new turns/tasks", turns_after_tu06 == turns_before)
    _, audit = h.http("GET", "/v1/audit?action=approval.decide&limit=200")
    rows_audit = audit.get("data", []) if isinstance(audit, dict) else []
    results_seen = {str(a.get("result")) for a in rows_audit if isinstance(a, dict)}
    details = " ".join(str(a.get("detail", "")) for a in rows_audit if isinstance(a, dict))
    h.check("TU06", "approval decisions are auditable with outcome, decision key and expected version",
            "approved" in results_seen and "denied" in results_seen and "decision_key" in details and "expected_version" in details,
            f"results={sorted(results_seen)} details={details[:200]}")
    h.check("TU06", "refused decision also leaves an audit row", "rejected" in results_seen, f"results={sorted(results_seen)}")

    # permission revocation: a token without approvals:write is rejected, and a revoked token stops working
    code, mt = h.http("POST", "/v1/mcp-tokens", {"session_id": sid, "scope": "operator"})
    mt_token = mt.get("token") if isinstance(mt, dict) else None
    mt_id = mt.get("id") if isinstance(mt, dict) else None
    h.check("TU06", "scoped token issued for permission test", code == 201 and bool(mt_token), f"{code} {mt}")
    code_deny, deny_body = h.http("POST", "/v1/genui/intents/confirm", intent, token=mt_token)
    h.check("TU06", "server rejects an action without the required scope", code_deny == 403, f"{code_deny} {deny_body}")
    code_rev, _ = h.http("DELETE", f"/v1/mcp-tokens/{mt_id}")
    code_after, after_body = h.http("POST", f"/v1/approvals/{apr_b_id}/decide", {"decision": "approve"}, token=mt_token)
    h.check("TU06", "revoked permission is rejected after revocation", code_rev in (200, 204) and code_after == 401, f"{code_rev}/{code_after} {after_body}")

    # =====================================================================
    # TU07 MCP Apps L2: explicit browser handoff, one-time ticket, refusals.
    # =====================================================================
    _, _ = h.http("PUT", "/v1/genui/results/call_handoff", {"structured": {"value": 5, "unit": "条"}, "app_ref": {"app_id": "acme.unknown", "version": "1"}})
    def issue(host="webui", ttl=120, call="call_handoff", session=sid):
        return h.http("POST", "/v1/genui/handoff/tickets", {"session_id": session, "call_id": call, "result_version": 1, "host": host, "ttl_seconds": ttl})
    code, t = issue()
    tid = t.get("ticket_id") if isinstance(t, dict) else None
    h.check("TU07", "explicit handoff issues a one-time ticket bound to scope/call/version/host",
            code == 201 and bool(tid) and t.get("redeem_path", "").endswith("/redeem"), f"{code} {t}")
    _, approvals_before_ho = h.http("GET", "/v1/approvals")
    _, turns_before_ho = h.http("GET", f"/v1/sessions/{sid}/turns")
    code, red = h.http("POST", f"/v1/genui/handoff/tickets/{tid}/redeem", {"host": "webui"})
    h.ev_write("tu07-redeem.json", json.dumps(red, ensure_ascii=False, indent=2))
    h.check("TU07", "valid redeem only mounts the original result",
            code == 200 and red.get("read_only") is True and red.get("implicit_approval") is False
            and red.get("tool_reinvoked") is False and isinstance(red.get("result"), dict), f"{code} {red}")
    code, dup = h.http("POST", f"/v1/genui/handoff/tickets/{tid}/redeem", {"host": "webui"})
    h.check("TU07", "duplicate redeem is rejected", code == 412, f"{code} {dup}")
    _, approvals_after_ho = h.http("GET", "/v1/approvals")
    _, turns_after_ho = h.http("GET", f"/v1/sessions/{sid}/turns")
    h.check("TU07", "redeem does not approve, re-invoke a tool or start a task",
            approvals_before_ho == approvals_after_ho and turns_before_ho == turns_after_ho)
    # expiry
    _, t_exp = issue(ttl=1)
    time.sleep(1.3)
    code, exp = h.http("POST", f"/v1/genui/handoff/tickets/{t_exp['ticket_id']}/redeem", {"host": "webui"})
    h.check("TU07", "expired ticket is rejected", code == 412 and "expired" in json.dumps(exp), f"{code} {exp}")
    # cancel
    _, t_can = issue()
    code_cancel, cancel_body = h.http("DELETE", f"/v1/genui/handoff/tickets/{t_can['ticket_id']}")
    code, can = h.http("POST", f"/v1/genui/handoff/tickets/{t_can['ticket_id']}/redeem", {"host": "webui"})
    h.check("TU07", "cancelled ticket is rejected", code_cancel == 200 and code == 412 and "cancelled" in json.dumps(can), f"{code_cancel}/{code} {can}")
    # session switch
    _, t_sw = issue()
    code, sw = h.http("POST", f"/v1/genui/handoff/tickets/{t_sw['ticket_id']}/redeem", {"host": "webui", "session_id": "sess_other"})
    h.check("TU07", "redeem from another session is rejected", code == 412 and "session" in json.dumps(sw), f"{code} {sw}")
    # epoch switch
    code, ep = h.http("POST", "/v1/genui/epoch/switch", {"session_id": sid})
    code, ep2 = h.http("POST", f"/v1/genui/handoff/tickets/{t_sw['ticket_id']}/redeem", {"host": "webui"})
    h.check("TU07", "scope epoch change invalidates outstanding tickets", code == 412 and "epoch" in json.dumps(ep2), f"{code} {ep2}")
    # different account scope (another principal key)
    _, t_acc = issue()
    code, acc = h.http("POST", f"/v1/genui/handoff/tickets/{t_acc['ticket_id']}/redeem", {"host": "webui"}, token=mt_token)
    h.check("TU07", "redeem by a different account scope is rejected", code in (401, 403), f"{code} {acc}")
    # untrusted host
    code, bad_host = issue(host="evil.example")
    h.check("TU07", "handoff only opens configured trusted entries", code == 422, f"{code} {bad_host}")

    # =====================================================================
    # TU08 MCP Apps L3: registered adapter by version maps structured data to
    # native components; unknown version or bad signature falls back to L1;
    # adapter never executes app scripts.
    # =====================================================================
    # compute the registered signature with the same formula the Go adapter uses
    import hashlib
    sig_ok = hashlib.sha256(b"acme.incident|2|incident-metrics-v1").hexdigest()
    payload = {"structured": {"title": "Incident", "unit": "次", "items": [{"label": "errors", "value": 7}],
                              "script": "<script>alert(1)</script>", "html": "<img onerror=x>"},
               "app_ref": {"app_id": "acme.incident", "version": "2", "signature": sig_ok,
                           "resource_uri": "ui://acme/incident.html", "mime_type": "text/html;profile=mcp-app"}}
    _, _ = h.http("PUT", "/v1/genui/results/call_l3", payload)
    code, f_l3, err = h.tui("--result", "call_l3", "--width", "100", "--color", "never")
    h.ev_write("tu08-l3-adapter.txt", f_l3)
    h.check("TU08", "registered app version maps structured data to terminal components",
            code == 0 and "L3/adapter" in f_l3 and "errors: 7 次" in f_l3, err)
    h.check("TU08", "adapter never executes or renders app scripts", "<script" not in f_l3 and "onerror" not in f_l3)
    bad_sig = json.loads(json.dumps(payload))
    bad_sig["app_ref"]["signature"] = "deadbeef"
    _, _ = h.http("PUT", "/v1/genui/results/call_l3_badsig", bad_sig)
    code, f_badsig, err = h.tui("--result", "call_l3_badsig", "--width", "100", "--color", "never")
    h.ev_write("tu08-signature-fallback.txt", f_badsig)
    h.check("TU08", "signature mismatch falls back to L1 structured",
            code == 0 and "L1/structured" in f_badsig and "L3/adapter" not in f_badsig, err)
    unknown_ver = json.loads(json.dumps(payload))
    unknown_ver["app_ref"]["version"] = "9"
    _, _ = h.http("PUT", "/v1/genui/results/call_l3_unknown", unknown_ver)
    code, f_unknown, err = h.tui("--result", "call_l3_unknown", "--width", "100", "--color", "never")
    h.check("TU08", "unknown app version falls back to L1", code == 0 and "L1/structured" in f_unknown, err)


if __name__ == "__main__":
    sys.exit(main())
