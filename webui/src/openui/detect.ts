import { createParser, type Library } from "@openuidev/react-lang";

const FATAL = new Set([
  "no-root",
  "unknown-component",
  "unknown-function",
  "missing-required",
  "null-required",
  "type-mismatch",
  "excess-args",
]);

const FENCE = /```(?:openui|openui-lang)\s*\n([\s\S]*?)```/i;
const ASSIGNMENT = /^[A-Za-z_]\w*\s*=\s*\w+\s*\(/m;
const parsers = new WeakMap<object, ReturnType<typeof createParser>>();

function parserFor(library: Library) {
  let parser = parsers.get(library);
  if (!parser) {
    parser = createParser(library.toJSONSchema(), library.root);
    parsers.set(library, parser);
  }
  return parser;
}

function asString(value: unknown): string | null {
  if (typeof value === "string" && value.trim()) return value.trim();
  if (value && typeof value === "object") {
    const record = value as Record<string, unknown>;
    for (const key of ["openui", "openui_lang", "openuiLang"]) {
      const candidate = record[key];
      if (typeof candidate === "string" && candidate.trim()) return candidate.trim();
    }
    if (record["format"] === "openui" && typeof record["text"] === "string") {
      return record["text"].trim();
    }
  }
  return null;
}

function parses(lang: string, library: Library): boolean {
  if (!ASSIGNMENT.test(lang)) return false;
  const result = parserFor(library).parse(lang);
  if (!result.root) return false;
  const errors = result.meta?.errors ?? [];
  return !errors.some((error) => FATAL.has(error.code));
}

export function detectOpenUI(
  output: unknown,
  library: Library,
): { kind: "openui"; lang: string } | { kind: "markdown"; text: string } {
  const direct = asString(output);
  if (direct) {
    const fenced = direct.match(FENCE);
    const lang = fenced?.[1]?.trim() ?? direct;
    if (parses(lang, library)) return { kind: "openui", lang };
    return { kind: "markdown", text: direct };
  }
  return { kind: "markdown", text: "" };
}
