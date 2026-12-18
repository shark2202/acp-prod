const OPENUI_KINDS: Record<string, { fields: string[]; container?: boolean }> = {
  Card: { fields: ["title"], container: true },
  Text: { fields: ["text"] },
  Badge: { fields: ["text", "tone"] },
  Divider: { fields: [] },
};

export interface OpenUICall {
  name: string;
  args: Record<string, string | number | boolean>;
  children: OpenUICall[];
}

interface Parser {
  src: string;
  pos: number;
}

function skipSpace(p: Parser): void {
  while (p.pos < p.src.length && /\s/.test(p.src[p.pos]!)) p.pos++;
}

function ident(p: Parser): string {
  skipSpace(p);
  const start = p.pos;
  if (!/[A-Za-z]/.test(p.src[p.pos] ?? "")) return "";
  while (p.pos < p.src.length && /[A-Za-z0-9_]/.test(p.src[p.pos]!)) p.pos++;
  return p.src.slice(start, p.pos);
}

function parseValue(p: Parser): string | number | boolean {
  skipSpace(p);
  const ch = p.src[p.pos];
  if (ch === '"') {
    p.pos++;
    let out = "";
    while (p.pos < p.src.length) {
      const c = p.src[p.pos++]!;
      if (c === '"') return out;
      if (c === "\n") throw new Error("unterminated string");
      if (c === "\\") {
        const esc = p.src[p.pos++];
        if (esc === '"' || esc === "\\" || esc === "/") out += esc;
        else if (esc === "n") out += "\n";
        else if (esc === "t") out += "\t";
        else throw new Error("unsupported escape");
      } else out += c;
    }
    throw new Error("unterminated string");
  }
  if (ch === "-" || /[0-9]/.test(ch ?? "")) {
    const start = p.pos;
    p.pos++;
    while (p.pos < p.src.length && /[0-9.]/.test(p.src[p.pos]!)) p.pos++;
    const n = Number(p.src.slice(start, p.pos));
    if (!Number.isFinite(n)) throw new Error("invalid number");
    return n;
  }
  const word = ident(p);
  if (word === "true") return true;
  if (word === "false") return false;
  if (word === "") throw new Error("unexpected character");
  if (word === "Ref") throw new Error("Ref is not supported in browser preview");
  return word;
}

function parseCall(p: Parser, depth: number): OpenUICall {
  if (depth > 8) throw new Error("nesting too deep");
  const name = ident(p);
  const spec = OPENUI_KINDS[name];
  if (!spec) throw new Error(`unknown openui component ${name}`);
  skipSpace(p);
  if (p.src[p.pos] !== "(") throw new Error("expected (");
  p.pos++;
  const args: Record<string, string | number | boolean> = {};
  for (;;) {
    skipSpace(p);
    if (p.pos >= p.src.length) throw new Error("unterminated argument list");
    if (p.src[p.pos] === ")") {
      p.pos++;
      break;
    }
    const key = ident(p);
    if (!spec.fields.includes(key)) throw new Error(`unknown argument ${key}`);
    skipSpace(p);
    if (p.src[p.pos] !== ":") throw new Error("expected :");
    p.pos++;
    args[key] = parseValue(p);
    skipSpace(p);
    if (p.src[p.pos] === ",") {
      p.pos++;
      continue;
    }
    if (p.src[p.pos] === ")") {
      p.pos++;
      break;
    }
    throw new Error("expected , or )");
  }
  for (const f of spec.fields) {
    if (f === "title" && name === "Card" && !(f in args)) throw new Error("missing title");
    if (f === "text" && !(f in args)) throw new Error("missing text");
  }
  const call: OpenUICall = { name, args, children: [] };
  skipSpace(p);
  if (p.src[p.pos] === "{") {
    if (!spec.container) throw new Error(`${name} does not accept children`);
    p.pos++;
    for (;;) {
      skipSpace(p);
      if (p.pos >= p.src.length) throw new Error("unterminated child block");
      if (p.src[p.pos] === "}") {
        p.pos++;
        break;
      }
      call.children.push(parseCall(p, depth + 1));
      skipSpace(p);
      if (p.src[p.pos] === ";") p.pos++;
    }
  }
  return call;
}

/** Restricted OpenUI-subset parser; returns null on unknown or partial input. */
export function parseOpenUI(src: string): OpenUICall[] | null {
  if (src.length > 4096) return null;
  const p: Parser = { src, pos: 0 };
  const out: OpenUICall[] = [];
  try {
    for (;;) {
      skipSpace(p);
      if (p.pos >= src.length) break;
      out.push(parseCall(p, 0));
      skipSpace(p);
      if (p.src[p.pos] === ";") p.pos++;
    }
  } catch {
    return null;
  }
  return out.length ? out : null;
}

/** Flattens a parsed subtree to safe plain text lines. */
export function openUIPlain(calls: OpenUICall[]): string[] {
  const out: string[] = [];
  const walk = (c: OpenUICall, indent: number): void => {
    const pad = "  ".repeat(indent);
    if (c.name === "Card") {
      out.push(`${pad}${String(c.args.title ?? "")}`);
      for (const ch of c.children) walk(ch, indent + 1);
    } else if (c.name === "Text") {
      out.push(`${pad}${String(c.args.text ?? "")}`);
    } else if (c.name === "Badge") {
      out.push(`${pad}[${String(c.args.tone ?? "neutral")}] ${String(c.args.text ?? "")}`);
    } else if (c.name === "Divider") {
      out.push(`${pad}---`);
    }
  };
  for (const c of calls) walk(c, 0);
  return out;
}
