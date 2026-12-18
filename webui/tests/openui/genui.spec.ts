import { describe, expect, it } from "vitest";
import { canonicalArgs, projectIntents } from "../../src/genui/projection";
import { openUIPlain, parseOpenUI } from "../../src/genui/openui";
import type { GenUICaps, GenUIPlan, GenUISnapshot } from "../../src/genui/types";

function plan(overrides: Partial<GenUIPlan> = {}): GenUIPlan {
  return {
    schema: 1,
    theme: "default",
    home: "approvals",
    navigation: { placement: "top", items: ["approvals"] },
    pages: { approvals: { root: "p" } },
    nodes: { p: { kind: "Section", title: "x", children: [] } },
    queries: { pendingApprovals: "approvals.pending" },
    actions: {
      approve: { kind: "approval.decide", params: { decision: "approve" } },
      deny: { kind: "approval.decide", params: { decision: "deny" } },
      showSessions: { kind: "navigate", page: "approvals" },
    },
    generation: 1,
    digest: "d",
    ...overrides,
  };
}

function snapshots(): Record<string, GenUISnapshot | undefined> {
  return {
    pendingApprovals: {
      query: "approvals.pending",
      result_version: 7,
      cursor: 7,
      structured: {
        items: [
          { id: "apr_1", version: 2, status: "pending" },
          { id: "apr_2", version: 0, status: "pending" },
        ],
      },
    },
  };
}

function caps(overrides: Partial<GenUICaps> = {}): GenUICaps {
  return {
    width: 1280,
    height: 800,
    interactive: true,
    color: true,
    unicode: true,
    availableCommands: ["approval.decide"],
    trustedBridge: true,
    ...overrides,
  };
}

describe("GenUI shared projection (TU02)", () => {
  it("canonicalizes argument order like the Go contract", () => {
    expect(canonicalArgs({ decision: "approve", approval_id: "apr_1" })).toBe(
      '{"approval_id":"apr_1","decision":"approve"}',
    );
    expect(canonicalArgs({ b: { z: 1, a: 2 }, a: 1 })).toBe('{"a":1,"b":{"a":2,"z":1}}');
  });

  it("derives the same operation, resource id, canonical args and version", () => {
    const got = projectIntents(plan(), snapshots(), caps());
    expect(got).toHaveLength(4);
    const approve = got.find((i) => i.resource_id === "apr_1" && i.canonical_args.includes("approve"));
    expect(approve).toMatchObject({
      operation: "approval.decide",
      resource_id: "apr_1",
      expected_version: 2,
      canonical_args: '{"approval_id":"apr_1","decision":"approve"}',
      intent_id: "int_b0c2ce66d837920d6ed92b18cd924cac",
      risky: true,
    });
    expect(got.find((i) => i.resource_id === "apr_1" && i.canonical_args.includes("deny"))?.intent_id).toBe(
      "int_ba3a033479f3fd0d180dde94f02e33c5",
    );
    expect(got.find((i) => i.resource_id === "apr_2" && i.canonical_args.includes("deny"))?.expected_version).toBe(0);
    expect(got.some((i) => i.operation === "navigate")).toBe(false);
  });

  it("restricted caps only drop intents, never substitute or widen", () => {
    expect(projectIntents(plan(), snapshots(), caps({ availableCommands: [] }))).toEqual([]);
    expect(projectIntents(plan(), snapshots(), caps({ interactive: false }))).toEqual([]);
  });
});

describe("GenUI restricted OpenUI-subset parser", () => {
  it("parses whitelisted calls and flattens them to plain lines", () => {
    const calls = parseOpenUI('Card(title: "排障建议") { Text(text: "先看 error 字段"); Badge(text: "3", tone: warning) }');
    expect(calls).not.toBeNull();
    expect(openUIPlain(calls!)).toEqual(["排障建议", "  先看 error 字段", "  [warning] 3"]);
  });

  it("rejects unknown components, unknown args and half syntax", () => {
    expect(parseOpenUI('Card(title: "x") { Script(src: "x") }')).toBeNull();
    expect(parseOpenUI('Card(title: "x") { Text(text: "unterminated')).toBeNull();
    expect(parseOpenUI('Card(nope: "x")')).toBeNull();
    expect(parseOpenUI('Card(title: "x"')).toBeNull();
  });
});
