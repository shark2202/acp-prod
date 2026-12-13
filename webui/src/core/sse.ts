export interface SseFrame {
  id?: string;
  event?: string;
  data: string;
}

/** Incremental SSE parser: push decoded text chunks, receive complete frames. */
export class SseParser {
  private buffer = "";

  push(chunk: string): SseFrame[] {
    this.buffer += chunk.replace(/\r\n/g, "\n").replace(/\r/g, "\n");
    const frames: SseFrame[] = [];
    let boundary = this.buffer.indexOf("\n\n");
    while (boundary !== -1) {
      const block = this.buffer.slice(0, boundary);
      this.buffer = this.buffer.slice(boundary + 2);
      const frame = parseBlock(block);
      if (frame) frames.push(frame);
      boundary = this.buffer.indexOf("\n\n");
    }
    return frames;
  }
}

export function parseBlock(block: string): SseFrame | null {
  if (!block.trim()) return null;
  let id: string | undefined;
  let event: string | undefined;
  const data: string[] = [];
  for (const line of block.split("\n")) {
    if (!line || line.startsWith(":")) continue;
    const colon = line.indexOf(":");
    const field = colon === -1 ? line : line.slice(0, colon);
    let value = colon === -1 ? "" : line.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    if (field === "id") id = value;
    else if (field === "event") event = value;
    else if (field === "data") data.push(value);
  }
  if (data.length === 0) return null;
  return { id, event: event || "message", data: data.join("\n") };
}

export type RealtimeState =
  | "idle"
  | "connecting"
  | "open"
  | "stale"
  | "reconnecting"
  | "auth_error"
  | "closed";

export interface RealtimeOptions {
  url: string;
  token: string;
  types?: string;
  onFrame: (frame: SseFrame) => void;
  onResync: (payload: unknown) => void;
  onState: (state: RealtimeState, detail?: string) => void;
  fetcher?: typeof fetch;
  staleMs?: number;
  cursor?: number;
}

const MAX_BACKOFF_MS = 30_000;

export class RealtimeConnection {
  private readonly options: RealtimeOptions;
  private readonly fetcher: typeof fetch;
  private controller: AbortController | null = null;
  private stopped = true;
  private generation = 0;
  private attempt = 0;
  private cursor = 0;
  private lastFrameAt = Date.now();
  private staleTimer: ReturnType<typeof setInterval> | null = null;
  private listening = false;

  constructor(options: RealtimeOptions) {
    this.options = options;
    // Keep the global receiver: calling a detached `fetch` throws
    // "Illegal invocation" in browsers.
    this.fetcher = options.fetcher ?? ((input, init) => fetch(input, init));
    this.cursor = options.cursor ?? 0;
  }

  get lastSeq(): number {
    return this.cursor;
  }

  setCursor(seq: number): void {
    if (Number.isFinite(seq) && seq >= 0) this.cursor = seq;
  }

  start(): void {
    if (!this.stopped) return;
    this.stopped = false;
    this.attempt = 0;
    this.listen();
    void this.run(++this.generation);
  }

  stop(): void {
    this.stopped = true;
    this.generation++;
    this.controller?.abort();
    this.controller = null;
    this.clearStale();
    this.unlisten();
    this.options.onState("closed");
  }

  restart(): void {
    if (this.stopped) return;
    this.controller?.abort();
    this.attempt = 0;
    void this.run(++this.generation);
  }

  private listen(): void {
    if (this.listening || typeof document === "undefined") return;
    this.listening = true;
    document.addEventListener("visibilitychange", this.onVisibility);
    if (typeof window !== "undefined") {
      window.addEventListener("online", this.onOnline);
    }
  }

  private unlisten(): void {
    if (!this.listening) return;
    this.listening = false;
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", this.onVisibility);
    }
    if (typeof window !== "undefined") {
      window.removeEventListener("online", this.onOnline);
    }
  }

  private onVisibility = (): void => {
    if (document.visibilityState === "visible") this.restart();
    else this.controller?.abort();
  };

  private onOnline = (): void => {
    this.restart();
  };

  private clearStale(): void {
    if (this.staleTimer) {
      clearInterval(this.staleTimer);
      this.staleTimer = null;
    }
  }

  private beginStaleWatch(): void {
    this.clearStale();
    this.lastFrameAt = Date.now();
    const staleMs = this.options.staleMs ?? 45_000;
    this.staleTimer = setInterval(() => {
      if (Date.now() - this.lastFrameAt > staleMs) {
        this.options.onState("stale", `超过 ${Math.round(staleMs / 1000)}s 未收到事件`);
        this.controller?.abort();
      }
    }, Math.min(5_000, staleMs));
  }

  private async run(generation: number): Promise<void> {
    while (!this.stopped && generation === this.generation) {
      this.options.onState(this.attempt === 0 ? "connecting" : "reconnecting");
      const controller = new AbortController();
      this.controller = controller;
      const params = new URLSearchParams();
      if (this.options.types) params.set("types", this.options.types);
      const url = params.toString() ? `${this.options.url}?${params}` : this.options.url;
      const headers: Record<string, string> = {
        Authorization: `Bearer ${this.options.token}`,
        Accept: "text/event-stream",
      };
      if (this.cursor > 0) headers["Last-Event-ID"] = String(this.cursor);

      try {
        const response = await this.fetcher(url, { headers, signal: controller.signal });
        if (response.status === 401 || response.status === 403) {
          this.options.onState("auth_error", `HTTP ${response.status}`);
          this.stop();
          return;
        }
        if (!response.ok || !response.body) {
          throw new Error(`SSE HTTP ${response.status}`);
        }
        this.attempt = 0;
        this.options.onState("open");
        this.beginStaleWatch();
        const reader = response.body.getReader();
        const decoder = new TextDecoder();
        const parser = new SseParser();
        while (!this.stopped && generation === this.generation) {
          const { done, value } = await reader.read();
          if (done) break;
          this.lastFrameAt = Date.now();
          for (const frame of parser.push(decoder.decode(value, { stream: true }))) {
            this.lastFrameAt = Date.now();
            if (frame.event === "resync") {
              this.options.onResync(safeJson(frame.data));
              continue;
            }
            if (frame.id !== undefined) {
              const seq = Number(frame.id);
              if (Number.isFinite(seq) && seq > this.cursor) this.cursor = seq;
            }
            this.options.onFrame(frame);
          }
        }
      } catch (error) {
        if (this.stopped || generation !== this.generation) return;
        if (controller.signal.aborted && this.stopped) return;
        this.options.onState("reconnecting", error instanceof Error ? error.message : String(error));
      } finally {
        this.clearStale();
        if (this.controller === controller) this.controller = null;
      }

      if (this.stopped || generation !== this.generation) return;
      this.attempt++;
      const base = Math.min(MAX_BACKOFF_MS, 1_000 * 2 ** Math.min(this.attempt, 5));
      const jitter = base * (0.1 + Math.random() * 0.2);
      await sleep(base + jitter);
    }
  }
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
