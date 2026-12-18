import { sha256Hex } from "./sha256";
import type { GenUICaps, GenUIIntent, GenUIPlan, GenUISnapshot } from "./types";

function sortValue(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(sortValue);
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const key of Object.keys(value as Record<string, unknown>).sort()) {
      out[key] = sortValue((value as Record<string, unknown>)[key]);
    }
    return out;
  }
  return value;
}

/** Canonical JSON with sorted object keys, matching the shared Go contract. */
export function canonicalArgs(args: Record<string, unknown>): string {
  return JSON.stringify(sortValue(args));
}

/** Shared intent identity, identical to Go genui.IntentID. */
export function intentId(
  scopeKey: string,
  operation: string,
  resourceId: string,
  expectedVersion: number,
  canonical: string,
): string {
  const material = [scopeKey, operation, resourceId, String(expectedVersion), canonical].map((p) => p + "\0").join("");
  return "int_" + sha256Hex(material).slice(0, 32);
}

function rowsFor(snapshots: Record<string, GenUISnapshot | undefined>, plan: GenUIPlan, registered: string) {
  for (const binding of Object.keys(plan.queries).sort()) {
    if (plan.queries[binding] !== registered) continue;
    const snap = snapshots[binding];
    const structured = snap?.structured as { items?: unknown } | undefined;
    if (!structured || !Array.isArray(structured.items)) continue;
    return structured.items as Array<Record<string, unknown>>;
  }
  return [];
}

/**
 * Mirrors Go genui.ProjectIntents: same operation, resource id, canonical args
 * and expected version. Restricted caps can only drop intents, never replace
 * an operation or widen a scope.
 */
export function projectIntents(
  plan: GenUIPlan,
  snapshots: Record<string, GenUISnapshot | undefined>,
  caps: GenUICaps,
  scopeKey = "client",
): GenUIIntent[] {
  if (!caps.interactive) return [];
  const out: GenUIIntent[] = [];
  for (const name of Object.keys(plan.actions).sort()) {
    const def = plan.actions[name];
    if (!def || def.kind !== "approval.decide") continue;
    if (!caps.availableCommands.includes(def.kind)) continue;
    const decision = String(def.params?.decision ?? "");
    for (const row of rowsFor(snapshots, plan, "approvals.pending")) {
      const id = String(row.id ?? "");
      if (!id) continue;
      const version = Number(row.version ?? 0);
      const args = { approval_id: id, decision };
      const canonical = canonicalArgs(args);
      out.push({
        operation: def.kind,
        resource_id: id,
        expected_version: version,
        canonical_args: canonical,
        intent_id: intentId(scopeKey, def.kind, id, version, canonical),
        risky: true,
        scope: "approvals.write",
        args,
      });
    }
  }
  return out;
}
