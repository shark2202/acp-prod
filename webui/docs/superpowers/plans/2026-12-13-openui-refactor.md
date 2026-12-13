# ACP Prod WebUI React + OpenUI Refactor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the Vue 3 WebUI with a React 19 + OpenUI chat-first three-pane workbench that preserves ACP Prod P0 behavior.

**Architecture:** React 19 + Vite + React Router + Zustand; OpenUI `Renderer` renders agent-produced OpenUI Lang with Markdown fallback; ACP `/v1` REST + fetch-SSE remain the only data sources; a temporary dual-stack keeps the Vue app runnable until the React entry is switched.

**Tech Stack:** React 19, TypeScript, Vite 6, React Router 7, Zustand 4.5, Zod 4, `@openuidev/react-lang@1.3.0`, `@openuidev/react-ui@0.20.3`, `@openuidev/react-headless@0.20.3`, Vitest, Testing Library, Playwright.

## Global Constraints

- Do **not** commit or push unless the user explicitly authorizes it. Commit steps below run only with that authorization.
- Do **not** add new code comments. Document rationale in the spec or ADRs.
- Do **not** modify the Go runtime, `/v1` contract, `app/webui/handler.go`, or `deploy/nginx.conf`.
- Every UI string goes through `t(key)`; both `zh-CN` and `en-US` dictionaries must contain the key.
- Exact OpenUI versions: `@openuidev/react-lang@1.3.0`, `@openuidev/react-ui@0.20.3`, `@openuidev/react-headless@0.20.3`.
- Token storage: memory by default; optional `sessionStorage`; never `localStorage`, URL, or logs.
- No raw HTML rendering. Markdown uses `MarkDownRenderer`; custom generated components use React text only.
- Destructive actions (park/complete/delete/cancel) never appear in generated UI; they use native controls plus a confirmation dialog.
- Keep tests' `FR-UI-*` identifiers in test titles. Every task must pass `npx vitest run` before moving on.
- Source files target ≤400 lines. Split by responsibility when a file grows.
- The spec is `webui/docs/superpowers/specs/2026-12-13-openui-refactor-design.md`; read it before starting.

---

## File Map

```text
webui/
  package.json                         dependencies and scripts
  vite.config.ts                       dual plugin until cutover
  vite.react.config.ts                 temporary React-only build
  vitest.config.ts                     Vitest include list
  tsconfig.json                        jsx: react-jsx
  index.html                           switched to React at Task 17
  react.html                           temporary React entry until Task 17
  src/
    core/                              framework-agnostic port of lib + types
      api.ts sse.ts reducer.ts format.ts storage.ts
      capabilities.ts errors.ts id.ts types.ts
    i18n/
      dictionaries.ts index.ts useI18n.ts
    state/
      auth.ts ui.ts connection.ts events.ts dispatch.ts
      sessions.ts turns.ts approvals.ts escalations.ts agents.ts
    openui/
      acpContext.tsx detect.ts prompt.ts actions.ts
      acpLibrary.tsx RendererBoundary.tsx theme.ts
    app/
      main.tsx App.tsx router.tsx AppShell.tsx Providers.tsx useBootstrap.ts
      views/ConnectView.tsx HomeView.tsx SessionView.tsx
      views/ApprovalsView.tsx EscalationsView.tsx AgentsView.tsx
      views/EventsView.tsx SettingsView.tsx NotFoundView.tsx
      features/chat/*.tsx
      features/sessions/*.tsx
      features/inbox/*.tsx
      features/inspector/*.tsx
      features/events/*.tsx
      features/agents/*.tsx
    styles/index.css
  tests/
    core/ i18n/ openui/ state/ component/ contract/ e2e/
```

---

### Task 1: Dependencies and Dual Toolchain

**Files:**
- Modify: `webui/package.json`
- Modify: `webui/tsconfig.json`
- Modify: `webui/vite.config.ts`
- Modify: `webui/vitest.config.ts`
- Create: `webui/vite.react.config.ts`
- Create: `webui/react.html`
- Create: `webui/tests/setup.react.ts`

**Interfaces:**
- Consumes: existing Vue app.
- Produces: React + OpenUI dependencies installed; React entry can build at `react.html`; Vue entry still builds at `index.html`.

- [ ] **Step 1: Record the baseline**

Run:

```bash
cd webui
npm test > /tmp/webui-baseline-unit.log 2>&1
npm run build > /tmp/webui-baseline-build.log 2>&1
npx playwright test > /tmp/webui-baseline-e2e.log 2>&1
```

Expected: all three exit 0. Keep the logs for comparison.

- [ ] **Step 2: Add dependencies**

Modify `package.json`:

```json
{
  "dependencies": {
    "@openuidev/react-headless": "0.20.3",
    "@openuidev/react-lang": "1.3.0",
    "@openuidev/react-ui": "0.20.3",
    "dompurify": "^3.2.7",
    "lucide-react": "^0.562.0",
    "marked": "^17.0.1",
    "pinia": "^3.0.4",
    "react": "^19.2.0",
    "react-dom": "^19.2.0",
    "react-router-dom": "^7.9.6",
    "vue": "^3.5.13",
    "vue-router": "^4.5.0",
    "zod": "^4.1.12",
    "zustand": "^4.5.7"
  },
  "devDependencies": {
    "@playwright/test": "^1.49.1",
    "@testing-library/jest-dom": "^6.9.1",
    "@testing-library/react": "^16.3.0",
    "@testing-library/user-event": "^14.6.1",
    "@types/node": "^22.10.2",
    "@types/react": "^19.2.5",
    "@types/react-dom": "^19.2.3",
    "@vitejs/plugin-react": "^5.0.4",
    "@vitejs/plugin-vue": "^5.2.1",
    "@vue/test-utils": "^2.4.6",
    "axe-core": "^4.10.3",
    "jsdom": "^25.0.1",
    "typescript": "~5.6.2",
    "vite": "^6.0.3",
    "vitest": "^2.1.8",
    "vue-tsc": "^2.1.10"
  }
}
```

Install:

```bash
npm install
npm ls react @openuidev/react-ui @openuidev/react-lang @openuidev/react-headless zustand zod --depth=0
```

Expected: all OpenUI packages resolve to the exact versions above; no peer dependency errors.

- [ ] **Step 3: Configure JSX and React build**

`tsconfig.json`:

```json
{
  "compilerOptions": {
    "target": "ES2022",
    "useDefineForClassFields": true,
    "module": "ESNext",
    "moduleResolution": "Bundler",
    "strict": true,
    "noUncheckedIndexedAccess": true,
    "noImplicitOverride": true,
    "jsx": "react-jsx",
    "resolveJsonModule": true,
    "isolatedModules": true,
    "esModuleInterop": true,
    "lib": ["ES2022", "DOM", "DOM.Iterable"],
    "skipLibCheck": true,
    "noEmit": true,
    "types": ["vite/client", "vitest/globals", "@testing-library/jest-dom"]
  },
  "include": ["src/**/*.ts", "src/**/*.tsx", "src/**/*.vue", "tests/**/*.ts", "tests/**/*.tsx"],
  "references": [{ "path": "./tsconfig.node.json" }]
}
```

`vite.config.ts`:

```ts
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [vue(), react()],
  base: "/",
  define: {
    __APP_VERSION__: JSON.stringify("1.0.0"),
  },
  server: {
    port: 5173,
    proxy: {
      "/v1": {
        target: process.env.ACP_PROD_DEV_URL || "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist",
    sourcemap: true,
  },
});
```

`vite.react.config.ts`:

```ts
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  base: "/",
  define: {
    __APP_VERSION__: JSON.stringify("1.0.0"),
  },
  server: {
    port: 5174,
    proxy: {
      "/v1": {
        target: process.env.ACP_PROD_DEV_URL || "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist-react",
    sourcemap: true,
    rollupOptions: {
      input: "react.html",
    },
  },
});
```

`react.html`:

```html
<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <meta name="referrer" content="no-referrer" />
    <title>ACP Prod WebUI</title>
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/app/main.tsx"></script>
  </body>
</html>
```

`vitest.config.ts`:

```ts
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import vue from "@vitejs/plugin-vue";

export default defineConfig({
  plugins: [react(), vue()],
  define: {
    __APP_VERSION__: JSON.stringify("test"),
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "tests/unit/**/*.spec.ts",
      "tests/component/**/*.spec.ts",
      "tests/core/**/*.spec.ts",
      "tests/i18n/**/*.spec.ts",
      "tests/openui/**/*.spec.ts",
      "tests/state/**/*.spec.ts",
      "tests/component/**/*.spec.tsx",
      "tests/contract/**/*.spec.ts",
    ],
    setupFiles: ["tests/setup.ts", "tests/setup.react.ts"],
    restoreMocks: true,
  },
});
```

`tests/setup.react.ts`:

```ts
import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

afterEach(() => {
  cleanup();
});
```

- [ ] **Step 4: Verify the dual toolchain**

Run:

```bash
npm run typecheck
npm test
npm run build
npx vite build --config vite.react.config.ts
```

Expected: typecheck and existing Vue tests pass; both builds exit 0. The React build may fail because `src/app/main.tsx` does not exist yet; create a temporary file:

```tsx
import { createRoot } from "react-dom/client";

createRoot(document.getElementById("root")!).render(<main>ACP Prod WebUI</main>);
```

Re-run the React build. Expected: PASS.

- [ ] **Step 5: Commit checkpoint**

Only if the user authorized commits:

```bash
git add webui/package.json webui/package-lock.json webui/tsconfig.json webui/vite.config.ts webui/vite.react.config.ts webui/react.html webui/vitest.config.ts webui/tests/setup.react.ts
git commit -m "build(webui): add React and OpenUI toolchain alongside Vue"
```

---

### Task 2: Port Framework-Agnostic Core

**Files:**
- Create: `webui/src/core/types.ts`
- Create: `webui/src/core/api.ts`
- Create: `webui/src/core/sse.ts`
- Create: `webui/src/core/reducer.ts`
- Create: `webui/src/core/format.ts`
- Create: `webui/src/core/storage.ts`
- Create: `webui/src/core/capabilities.ts`
- Create: `webui/src/core/errors.ts`
- Create: `webui/src/core/id.ts`
- Create: `webui/tests/core/*.spec.ts` (copied from `tests/unit/*.spec.ts`)

**Interfaces:**
- Consumes: existing `src/lib/*` and `src/types.ts`.
- Produces: `ApiClient`, `ApiError`, `isApiError`, `normalizeBaseUrl`, `setApiLogSink`, `setUnauthorizedHandler`; `SseParser`, `RealtimeConnection`; reducer functions; format helpers; storage helpers; capability helpers; `friendlyError`.

- [ ] **Step 1: Copy the pure modules**

Run:

```bash
cd webui
mkdir -p src/core tests/core
cp src/types.ts src/core/types.ts
cp src/lib/api.ts src/core/api.ts
cp src/lib/sse.ts src/core/sse.ts
cp src/lib/reducer.ts src/core/reducer.ts
cp src/lib/format.ts src/core/format.ts
cp src/lib/storage.ts src/core/storage.ts
cp src/lib/capabilities.ts src/core/capabilities.ts
cp src/lib/errors.ts src/core/errors.ts
cp src/lib/id.ts src/core/id.ts
sed -i '' 's#"../types"#"./types"#g' src/core/api.ts src/core/reducer.ts src/core/format.ts src/core/capabilities.ts
sed -i '' 's#"../lib/#"./#g' src/core/api.ts src/core/errors.ts
```

Expected: `src/core` contains only framework-agnostic TypeScript; no Vue imports.

- [ ] **Step 2: Copy and retarget the unit tests**

Run:

```bash
cp tests/unit/api.spec.ts tests/core/api.spec.ts
cp tests/unit/capabilities.spec.ts tests/core/capabilities.spec.ts
cp tests/unit/errors.spec.ts tests/core/errors.spec.ts
cp tests/unit/format.spec.ts tests/core/format.spec.ts
cp tests/unit/reducer.spec.ts tests/core/reducer.spec.ts
cp tests/unit/sse.spec.ts tests/core/sse.spec.ts
cp tests/unit/storage.spec.ts tests/core/storage.spec.ts
cp tests/contract/api.contract.spec.ts tests/core/contract.spec.ts
sed -i '' 's#"../../src/lib/#"../../src/core/#g' tests/core/*.spec.ts
sed -i '' 's#"../../src/types"#"../../src/core/types"#g' tests/core/*.spec.ts
npx vitest run tests/core
```

Expected: all copied tests pass unchanged. If a test imports a deleted helper, copy that helper into `src/core` rather than editing behavior.

Then modify `src/core/reducer.ts` `outputText` to preserve structured OpenUI output:

```ts
export function outputText(output: unknown): string {
  if (typeof output === "string") return output;
  if (output && typeof output === "object") {
    const obj = output as Raw;
    const openui = obj["openui"] ?? obj["openui_lang"] ?? obj["openuiLang"];
    if (typeof openui === "string") return openui;
    const text = obj["text"] ?? obj["Text"] ?? obj["output_summary"] ?? obj["OutputSummary"];
    if (typeof text === "string") return text;
    if (Object.keys(obj).length === 0) return "";
  }
  return "";
}
```

Add to `tests/core/normalize-event.spec.ts` (created in Step 3):

```ts
import { outputText } from "../../src/core/reducer";

it("preserves structured openui output", () => {
  expect(outputText({ openui: 'root = Card([])' })).toBe('root = Card([])');
});
```

- [ ] **Step 3: Add a normalization test for uppercase event envelopes**

Create `tests/core/normalize-event.spec.ts`:

```ts
import { describe, expect, it } from "vitest";
import { normalizeEvent } from "../../src/core/reducer";

describe("normalizeEvent", () => {
  it("normalizes the Go uppercase envelope", () => {
    const event = normalizeEvent({
      ID: "evt_1",
      Seq: 7,
      SessionID: "sess_1",
      TurnID: "turn_1",
      Type: "turn.completed",
      OccurredAt: "2026-12-13T00:00:00Z",
      Data: { stop_reason: "end_turn" },
    });
    expect(event).toMatchObject({
      id: "evt_1",
      seq: 7,
      session_id: "sess_1",
      turn_id: "turn_1",
      type: "turn.completed",
    });
  });

  it("returns null for a frame without an id", () => {
    expect(normalizeEvent({ Type: "turn.completed", Seq: 1 })).toBeNull();
  });
});
```

Run:

```bash
npx vitest run tests/core/normalize-event.spec.ts
```

Expected: PASS.

- [ ] **Step 4: Commit checkpoint**

Only if authorized:

```bash
git add webui/src/core webui/tests/core
git commit -m "refactor(webui): port framework-agnostic core modules"
```

---

### Task 3: i18n Foundation

**Files:**
- Create: `webui/src/i18n/dictionaries.ts`
- Create: `webui/src/i18n/index.ts`
- Create: `webui/src/i18n/useI18n.ts`
- Create: `webui/src/i18n/context.tsx`
- Create: `webui/tests/i18n/i18n.spec.ts`

**Interfaces:**
- Consumes: nothing.
- Produces: `type Locale = "zh-CN" | "en-US"`; `t(key: string, params?: Record<string, string | number>, locale?: Locale): string`; `useI18n(): { locale, setLocale, t, formatDate }`; `localeStorageKey`.

- [ ] **Step 1: Write the failing test**

Create `tests/i18n/i18n.spec.ts`:

```ts
import { describe, expect, it } from "vitest";
import { dictionaries, interpolate, t } from "../../src/i18n";

describe("i18n", () => {
  it("keeps both dictionaries in sync", () => {
    expect(Object.keys(dictionaries["zh-CN"]).sort()).toEqual(
      Object.keys(dictionaries["en-US"]).sort(),
    );
  });

  it("interpolates named params", () => {
    expect(interpolate("hello {name}", { name: "Ada" })).toBe("hello Ada");
  });

  it("falls back to zh-CN for a missing English key", () => {
    expect(t("common.refresh", {}, "en-US")).toBe("Refresh");
    expect(t("common.refresh", {}, "zh-CN")).toBe("刷新");
  });

  it("returns the key when both dictionaries miss it", () => {
    expect(t("missing.key", {}, "zh-CN")).toBe("missing.key");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

Run:

```bash
npx vitest run tests/i18n/i18n.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/i18n'".

- [ ] **Step 3: Implement the dictionaries**

Create `src/i18n/dictionaries.ts`:

```ts
import type { Locale } from "./index";

export const dictionaries: Record<Locale, Record<string, string>> = {
  "zh-CN": {
    "common.refresh": "刷新",
    "common.cancel": "取消",
    "common.confirm": "确认",
    "common.close": "关闭",
    "common.copy": "复制",
    "common.retry": "重试",
    "common.loading": "加载中…",
    "common.loadMore": "加载更多",
    "common.empty": "暂无数据",
    "common.unknown": "未知",
    "common.notAvailable": "不可用",
    "common.logout": "退出",
    "common.open": "打开",
    "common.notFound": "页面不存在",
    "common.backOverview": "返回总览",
    "common.language": "语言",
    "common.theme": "主题",
    "connection.open": "实时已连接",
    "connection.connecting": "正在连接",
    "connection.reconnecting": "正在重连",
    "connection.stale": "事件流停滞",
    "connection.authError": "实时鉴权失败",
    "connection.closed": "实时已关闭",
    "connection.idle": "实时未连接",
    "nav.overview": "总览",
    "nav.sessions": "会话",
    "nav.approvals": "审批",
    "nav.escalations": "升级",
    "nav.agents": "Agents",
    "nav.events": "事件",
    "nav.settings": "设置",
    "nav.inbox": "收件箱",
    "status.provisioning": "准备中",
    "status.idle": "空闲",
    "status.running": "运行中",
    "status.waiting": "等待",
    "status.suspended": "已挂起",
    "status.failed": "失败",
    "status.closed": "已关闭",
    "status.queued": "排队中",
    "status.succeeded": "已结束",
    "status.cancelled": "已取消",
    "status.sending": "发送中",
    "status.pending": "待处理",
    "status.approved": "已批准",
    "status.denied": "已拒绝",
    "status.expired": "已过期",
    "status.open": "开放",
    "status.awaiting_reply": "等待回复",
    "status.notifying": "通知中",
    "status.nudged": "已催办",
    "status.resolved": "已解决",
    "wait.ask_user": "等待用户",
    "wait.permission": "等待审批",
    "wait.channel_reply": "等待通道回复",
    "wait.supervision": "监督中",
    "wait.error": "错误",
    "wait.blocker": "硬阻塞",
    "wait.empty": "空闲",
    "connect.title": "连接 ACP Prod",
    "connect.baseUrl": "Base URL",
    "connect.token": "Bearer token",
    "connect.remember": "在此标签页记住 token",
    "connect.submit": "连接",
    "connect.connecting": "正在验证…",
    "connect.identity": "身份",
    "connect.workspace": "Workspace",
    "connect.environment": "Environment",
    "connect.scopes": "Scopes",
    "connect.logout": "断开连接",
    "connect.networkHint": "请确认同源反代或 CORS 配置。",
    "home.title": "总览",
    "home.waiting": "等待中的会话",
    "home.approvals": "待处理审批",
    "home.escalations": "开放升级",
    "home.health": "实时连接",
    "home.recent": "最近会话",
    "session.new": "新建会话",
    "session.title": "会话",
    "session.status": "状态",
    "session.agent": "Agent",
    "session.workdir": "工作目录",
    "session.permission": "权限策略",
    "session.supervision": "监督",
    "session.usage": "用量",
    "session.open": "打开会话",
    "usage.input": "输入",
    "usage.output": "输出",
    "usage.cost": "成本",
    "usage.minutes": "分钟",
    "session.actions": "操作",
    "session.suspend": "挂起",
    "session.resume": "恢复",
    "session.park": "置为等待",
    "session.complete": "声明完成",
    "session.delete": "删除会话",
    "session.refresh": "刷新会话",
    "session.empty": "选择一个会话开始",
    "session.create.title": "新建会话",
    "session.create.agent": "Agent",
    "session.create.name": "名称",
    "session.create.workdir": "工作目录",
    "session.create.permission": "权限策略",
    "session.create.submit": "创建",
    "session.filterStatus": "按状态过滤",
    "session.filterAgent": "按 Agent 过滤",
    "turn.send": "发送",
    "turn.cancel": "取消回合",
    "turn.running": "回合运行中…",
    "turn.thinking": "思考",
    "turn.emptyOutput": "运行时未返回输出（G-02）",
    "turn.queueFull": "会话队列已满，请在 {seconds} 秒后重试",
    "turn.stopped": "已停止",
    "turn.generative": "生成式 UI",
    "turn.generativeOn": "生成式 UI 已启用",
    "turn.generativeOff": "生成式 UI 已关闭",
    "turn.generativeHint": "开启后会向 agent 注入 OpenUI 指令；展示时自动剥离。",
    "turn.fallback": "生成式视图不可用，已回退 Markdown",
    "turn.unsupportedAction": "不支持的动作",
    "approval.title": "审批",
    "approval.pending": "待审批",
    "approval.approve": "批准",
    "approval.deny": "拒绝",
    "approval.expires": "过期时间",
    "approval.risk": "风险",
    "approval.decided": "已处理",
    "escalation.title": "升级",
    "escalation.reply": "回复",
    "escalation.replyPlaceholder": "输入回复…",
    "escalation.question": "问题",
    "escalation.reason": "原因",
    "escalation.notifications": "通知记录",
    "events.title": "事件检查器",
    "events.pause": "暂停",
    "events.resume": "继续",
    "events.clear": "清空",
    "events.filter": "按类型过滤",
    "events.deadLetters": "死信",
    "events.httpLog": "HTTP 日志",
    "settings.title": "设置",
    "settings.connection": "连接",
    "settings.generativeDefault": "新会话默认启用生成式 UI",
    "settings.about": "关于",
    "settings.version": "版本",
    "error.network": "无法连接服务",
    "error.unauthorized": "凭据无效或已过期",
    "error.forbidden": "操作被策略拒绝",
    "error.notFound": "资源不存在或无权访问",
    "error.conflict": "状态冲突，请刷新后重试",
    "error.queueFull": "会话队列已满",
    "error.approvalExpired": "审批已过期",
    "error.approvalNotPending": "审批已被处理",
    "error.turnNotCancellable": "回合已结束，无法取消",
    "error.sessionBusy": "会话正在切换，请稍后重试",
    "error.escalationReplyFailed": "回复未能唤醒会话",
  },
  "en-US": {
    "common.refresh": "Refresh",
    "common.cancel": "Cancel",
    "common.confirm": "Confirm",
    "common.close": "Close",
    "common.copy": "Copy",
    "common.retry": "Retry",
    "common.loading": "Loading…",
    "common.loadMore": "Load more",
    "common.empty": "No data",
    "common.unknown": "Unknown",
    "common.notAvailable": "Unavailable",
    "common.logout": "Sign out",
    "common.open": "Open",
    "common.notFound": "Page not found",
    "common.backOverview": "Back to overview",
    "common.language": "Language",
    "common.theme": "Theme",
    "connection.open": "Realtime connected",
    "connection.connecting": "Connecting",
    "connection.reconnecting": "Reconnecting",
    "connection.stale": "Event stream stalled",
    "connection.authError": "Realtime authentication failed",
    "connection.closed": "Realtime closed",
    "connection.idle": "Realtime disconnected",
    "nav.overview": "Overview",
    "nav.sessions": "Sessions",
    "nav.approvals": "Approvals",
    "nav.escalations": "Escalations",
    "nav.agents": "Agents",
    "nav.events": "Events",
    "nav.settings": "Settings",
    "nav.inbox": "Inbox",
    "status.provisioning": "Provisioning",
    "status.idle": "Idle",
    "status.running": "Running",
    "status.waiting": "Waiting",
    "status.suspended": "Suspended",
    "status.failed": "Failed",
    "status.closed": "Closed",
    "status.queued": "Queued",
    "status.succeeded": "Succeeded",
    "status.cancelled": "Cancelled",
    "status.sending": "Sending",
    "status.pending": "Pending",
    "status.approved": "Approved",
    "status.denied": "Denied",
    "status.expired": "Expired",
    "status.open": "Open",
    "status.awaiting_reply": "Awaiting reply",
    "status.notifying": "Notifying",
    "status.nudged": "Nudged",
    "status.resolved": "Resolved",
    "wait.ask_user": "Waiting for user",
    "wait.permission": "Waiting for approval",
    "wait.channel_reply": "Waiting for channel reply",
    "wait.supervision": "Under supervision",
    "wait.error": "Error",
    "wait.blocker": "Blocked",
    "wait.empty": "Idle",
    "connect.title": "Connect to ACP Prod",
    "connect.baseUrl": "Base URL",
    "connect.token": "Bearer token",
    "connect.remember": "Remember token in this tab",
    "connect.submit": "Connect",
    "connect.connecting": "Validating…",
    "connect.identity": "Identity",
    "connect.workspace": "Workspace",
    "connect.environment": "Environment",
    "connect.scopes": "Scopes",
    "connect.logout": "Disconnect",
    "connect.networkHint": "Check the same-origin reverse proxy or CORS configuration.",
    "home.title": "Overview",
    "home.waiting": "Waiting sessions",
    "home.approvals": "Pending approvals",
    "home.escalations": "Open escalations",
    "home.health": "Realtime connection",
    "home.recent": "Recent sessions",
    "session.new": "New session",
    "session.title": "Session",
    "session.status": "Status",
    "session.agent": "Agent",
    "session.workdir": "Working directory",
    "session.permission": "Permission policy",
    "session.supervision": "Supervision",
    "session.usage": "Usage",
    "session.open": "Open session",
    "usage.input": "Input",
    "usage.output": "Output",
    "usage.cost": "Cost",
    "usage.minutes": "Minutes",
    "session.actions": "Actions",
    "session.suspend": "Suspend",
    "session.resume": "Resume",
    "session.park": "Park",
    "session.complete": "Mark complete",
    "session.delete": "Delete session",
    "session.refresh": "Refresh session",
    "session.empty": "Select a session to start",
    "session.create.title": "New session",
    "session.create.agent": "Agent",
    "session.create.name": "Name",
    "session.create.workdir": "Working directory",
    "session.create.permission": "Permission policy",
    "session.create.submit": "Create",
    "session.filterStatus": "Filter by status",
    "session.filterAgent": "Filter by agent",
    "turn.send": "Send",
    "turn.cancel": "Cancel turn",
    "turn.running": "Turn running…",
    "turn.thinking": "Thinking",
    "turn.emptyOutput": "The runtime returned no output (G-02)",
    "turn.queueFull": "The session queue is full; retry in {seconds}s",
    "turn.stopped": "Stopped",
    "turn.generative": "Generative UI",
    "turn.generativeOn": "Generative UI enabled",
    "turn.generativeOff": "Generative UI disabled",
    "turn.generativeHint": "Enabling injects OpenUI instructions into the agent turn; they are stripped from the transcript.",
    "turn.fallback": "Generative view unavailable; fell back to Markdown",
    "turn.unsupportedAction": "Unsupported action",
    "approval.title": "Approvals",
    "approval.pending": "Pending",
    "approval.approve": "Approve",
    "approval.deny": "Deny",
    "approval.expires": "Expires",
    "approval.risk": "Risk",
    "approval.decided": "Decided",
    "escalation.title": "Escalations",
    "escalation.reply": "Reply",
    "escalation.replyPlaceholder": "Type a reply…",
    "escalation.question": "Question",
    "escalation.reason": "Reason",
    "escalation.notifications": "Notifications",
    "events.title": "Event inspector",
    "events.pause": "Pause",
    "events.resume": "Resume",
    "events.clear": "Clear",
    "events.filter": "Filter by type",
    "events.deadLetters": "Dead letters",
    "events.httpLog": "HTTP log",
    "settings.title": "Settings",
    "settings.connection": "Connection",
    "settings.generativeDefault": "Enable generative UI for new sessions",
    "settings.about": "About",
    "settings.version": "Version",
    "error.network": "Cannot reach the service",
    "error.unauthorized": "Invalid or expired credentials",
    "error.forbidden": "The operation was denied by policy",
    "error.notFound": "Resource not found or not accessible",
    "error.conflict": "State conflict; refresh and retry",
    "error.queueFull": "The session queue is full",
    "error.approvalExpired": "The approval expired",
    "error.approvalNotPending": "The approval was already decided",
    "error.turnNotCancellable": "The turn is already terminal",
    "error.sessionBusy": "The session is switching; retry shortly",
    "error.escalationReplyFailed": "The reply did not wake the session",
  },
};
```

Create `src/i18n/index.ts`:

```ts
export type Locale = "zh-CN" | "en-US";

export const locales: Locale[] = ["zh-CN", "en-US"];
export const defaultLocale: Locale = "zh-CN";
export const localeStorageKey = "acpweb.locale";

import { dictionaries } from "./dictionaries";

export { dictionaries };

export function interpolate(template: string, params: Record<string, string | number> = {}): string {
  return template.replace(/\{(\w+)\}/g, (match, key: string) => {
    const value = params[key];
    return value === undefined ? match : String(value);
  });
}

export function t(
  key: string,
  params: Record<string, string | number> = {},
  locale: Locale = defaultLocale,
): string {
  const template = dictionaries[locale][key] ?? dictionaries[defaultLocale][key] ?? key;
  return interpolate(template, params);
}

export function isLocale(value: string | null): value is Locale {
  return value === "zh-CN" || value === "en-US";
}
```

Create `src/i18n/useI18n.ts`:

```ts
import { useCallback, useMemo } from "react";
import { isLocale, localeStorageKey, t as translate, type Locale } from "./index";

export function useI18n(locale: Locale, setLocale: (next: Locale) => void) {
  const t = useCallback(
    (key: string, params: Record<string, string | number> = {}) => translate(key, params, locale),
    [locale],
  );

  const formatDate = useCallback(
    (iso: string | undefined, utc = false) => {
      if (!iso) return t("common.unknown");
      const ms = Date.parse(iso);
      if (!Number.isFinite(ms)) return iso;
      return new Intl.DateTimeFormat(locale, {
        dateStyle: "medium",
        timeStyle: "medium",
        timeZone: utc ? "UTC" : undefined,
      }).format(new Date(ms));
    },
    [locale, t],
  );

  const change = useCallback(
    (next: Locale) => {
      setLocale(next);
      try {
        localStorage.setItem(localeStorageKey, next);
      } catch {
        return;
      }
    },
    [setLocale],
  );

  return useMemo(
    () => ({ locale, setLocale: change, t, formatDate }),
    [change, formatDate, locale, t],
  );
}

export function loadLocale(): Locale {
  try {
    const saved = localStorage.getItem(localeStorageKey);
    return isLocale(saved) ? saved : "zh-CN";
  } catch {
    return "zh-CN";
  }
}
```

Create `src/i18n/context.tsx`:

```tsx
import { createContext, useContext, type ReactNode } from "react";
import { useI18n } from "./useI18n";
import type { Locale } from "./index";

export interface I18nValue {
  locale: Locale;
  setLocale: (next: Locale) => void;
  t: (key: string, params?: Record<string, string | number>) => string;
  formatDate: (iso: string | undefined, utc?: boolean) => string;
}

const I18nContext = createContext<I18nValue | null>(null);

export function I18nProvider({
  locale,
  setLocale,
  children,
}: {
  locale: Locale;
  setLocale: (next: Locale) => void;
  children: ReactNode;
}) {
  const value = useI18n(locale, setLocale);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18nText(): I18nValue {
  const value = useContext(I18nContext);
  if (!value) throw new Error("I18nProvider is missing");
  return value;
}
```

- [ ] **Step 4: Run the test to verify it passes**

Run:

```bash
npx vitest run tests/i18n/i18n.spec.ts
npm run typecheck
```

Expected: PASS.

- [ ] **Step 5: Commit checkpoint**

Only if authorized:

```bash
git add webui/src/i18n webui/tests/i18n
git commit -m "feat(webui): add zh-CN and en-US i18n foundation"
```

---

### Task 4: Auth and UI Stores

**Files:**
- Create: `webui/src/state/auth.ts`
- Create: `webui/src/state/ui.ts`
- Create: `webui/tests/state/auth.spec.ts`
- Create: `webui/tests/state/ui.spec.ts`

**Interfaces:**
- Consumes: `ApiClient`, `normalizeBaseUrl`, `Principal`, `hasScope`, storage helpers, `newId`, `friendlyError`.
- Produces: `useAuthStore` with `{ baseUrl, token, principal, phase, error, connected, scopes, workspace, environment, can(scope), client(), connect(input), restore(), handleUnauthorized(), logout(), clearError() }`; `useUiStore` with `{ theme, resolvedTheme, locale, sidebarOpen, inspectorOpen, toasts, setTheme, setLocale, toggleSidebar, toggleInspector, toast, dismiss }`.

- [ ] **Step 1: Write the failing auth test**

Create `tests/state/auth.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";

const principal = {
  workspace_id: "ws",
  environment_id: "env",
  scopes: ["sessions:read", "approvals:*"],
  kind: "api_key",
};

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("auth store", () => {
  beforeEach(() => {
    useAuthStore.getState().logout();
    vi.restoreAllMocks();
    sessionStorage.clear();
  });

  it("connects after whoami succeeds", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "tok" });
    const state = useAuthStore.getState();
    expect(state.connected).toBe(true);
    expect(state.workspace).toBe("ws");
    expect(state.can("sessions:read")).toBe(true);
    expect(state.can("approvals:write")).toBe(true);
    expect(state.can("turns:write")).toBe(false);
  });

  it("clears credentials on 401", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse(
          { title: "unauthorized", status: 401, code: "unauthorized" },
          401,
        ),
      ),
    );
    await expect(
      useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "bad" }),
    ).rejects.toBeTruthy();
    expect(useAuthStore.getState().connected).toBe(false);
    expect(useAuthStore.getState().phase).toBe("reauth");
    expect(useAuthStore.getState().token).toBe("");
  });

  it("never writes the token to localStorage", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({ baseUrl: "http://127.0.0.1:8080", token: "tok" });
    expect(localStorage.getItem("acpweb.token")).toBeNull();
    expect(sessionStorage.getItem("acpweb.token")).toBeNull();
  });

  it("stores the token in sessionStorage when remember is true", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse(principal)));
    await useAuthStore.getState().connect({
      baseUrl: "http://127.0.0.1:8080",
      token: "tok",
      remember: true,
    });
    expect(sessionStorage.getItem("acpweb.token")).toBe("tok");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

Run:

```bash
npx vitest run tests/state/auth.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/state/auth'".

- [ ] **Step 3: Implement the auth store**

Create `src/state/auth.ts`:

```ts
import { create } from "zustand";
import { ApiClient, normalizeBaseUrl } from "../core/api";
import { hasScope } from "../core/capabilities";
import { friendlyError, type FriendlyError } from "../core/errors";
import {
  clearSessionToken,
  loadBaseUrl,
  loadRemember,
  loadSessionToken,
  saveBaseUrl,
  saveSessionToken,
} from "../core/storage";
import type { Principal } from "../core/types";

export type AuthPhase = "disconnected" | "validating" | "connected" | "reauth";

interface ConnectInput {
  baseUrl: string;
  token: string;
  remember?: boolean;
}

interface AuthState {
  baseUrl: string;
  token: string;
  remember: boolean;
  principal: Principal | null;
  phase: AuthPhase;
  error: FriendlyError | null;
  connected: boolean;
  scopes: string[];
  workspace: string;
  environment: string;
  can: (scope: string) => boolean;
  client: () => ApiClient;
  connect: (input: ConnectInput) => Promise<void>;
  restore: () => Promise<boolean>;
  handleUnauthorized: () => void;
  logout: () => void;
  clearError: () => void;
}

export const useAuthStore = create<AuthState>((set, get) => ({
  baseUrl: loadBaseUrl(),
  token: "",
  remember: loadRemember(),
  principal: null,
  phase: "disconnected",
  error: null,
  connected: false,
  scopes: [],
  workspace: "",
  environment: "",

  can: (scope) => hasScope(get().scopes, scope),

  client: () => {
    const { baseUrl, token } = get();
    if (!token) throw new Error("Not connected: missing token");
    return new ApiClient(baseUrl, token);
  },

  connect: async (input) => {
    const nextBase = normalizeBaseUrl(input.baseUrl);
    const nextToken = input.token.trim();
    if (!nextToken) throw new Error("Token must not be empty");
    set({ phase: "validating", error: null });
    try {
      const probe = new ApiClient(nextBase, nextToken);
      const who = await probe.whoami();
      saveBaseUrl(nextBase);
      saveSessionToken(nextToken, input.remember ?? false);
      set({
        baseUrl: nextBase,
        token: nextToken,
        remember: input.remember ?? false,
        principal: who,
        phase: "connected",
        connected: true,
        error: null,
        scopes: who.scopes ?? [],
        workspace: who.workspace_id ?? "",
        environment: who.environment_id ?? "",
      });
    } catch (error) {
      const friendly = friendlyError(error);
      set({
        token: "",
        principal: null,
        phase: friendly.status === 401 ? "reauth" : "disconnected",
        connected: false,
        error: friendly,
        scopes: [],
        workspace: "",
        environment: "",
      });
      throw error;
    }
  },

  restore: async () => {
    const saved = loadSessionToken();
    if (!saved) return false;
    try {
      await get().connect({
        baseUrl: get().baseUrl || globalThis.location?.origin || "",
        token: saved,
        remember: true,
      });
      return true;
    } catch {
      clearSessionToken();
      return false;
    }
  },

  handleUnauthorized: () => {
    clearSessionToken();
    set({
      token: "",
      principal: null,
      phase: "reauth",
      connected: false,
      scopes: [],
      workspace: "",
      environment: "",
      error: {
        title: "Credentials expired",
        detail: "The server returned 401. Enter a token again.",
        code: "unauthorized",
        status: 401,
      },
    });
  },

  logout: () => {
    clearSessionToken();
    set({
      token: "",
      principal: null,
      phase: "disconnected",
      connected: false,
      error: null,
      scopes: [],
      workspace: "",
      environment: "",
    });
  },

  clearError: () => set({ error: null }),
}));
```

- [ ] **Step 4: Write the failing UI test**

Create `tests/state/ui.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useUiStore } from "../../src/state/ui";

describe("ui store", () => {
  beforeEach(() => {
    localStorage.clear();
    useUiStore.setState({
      theme: "system",
      locale: "zh-CN",
      sidebarOpen: false,
      inspectorOpen: true,
      toasts: [],
    });
  });

  it("persists theme and resolves system", () => {
    vi.stubGlobal("matchMedia", vi.fn().mockReturnValue({ matches: true }));
    useUiStore.getState().setTheme("system");
    expect(useUiStore.getState().resolvedTheme()).toBe("dark");
    expect(localStorage.getItem("acpweb.theme")).toBe("system");
  });

  it("adds and dismisses a toast", () => {
    const id = useUiStore.getState().toast("Saved", "success");
    expect(useUiStore.getState().toasts).toHaveLength(1);
    useUiStore.getState().dismiss(id);
    expect(useUiStore.getState().toasts).toHaveLength(0);
  });

  it("toggles the sidebar and inspector", () => {
    useUiStore.getState().toggleSidebar();
    useUiStore.getState().toggleInspector();
    expect(useUiStore.getState().sidebarOpen).toBe(true);
    expect(useUiStore.getState().inspectorOpen).toBe(false);
  });
});
```

Run:

```bash
npx vitest run tests/state/ui.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/state/ui'".

- [ ] **Step 5: Implement the UI store**

Create `src/state/ui.ts`:

```ts
import { create } from "zustand";
import { loadTheme, saveTheme } from "../core/storage";
import { loadLocale, type Locale } from "../i18n";
import { localeStorageKey } from "../i18n";

export type ToastTone = "info" | "success" | "warning" | "danger";

export interface Toast {
  id: string;
  tone: ToastTone;
  message: string;
  detail?: string;
}

export type ThemePreference = "light" | "dark" | "system";

let counter = 0;

interface UiState {
  theme: ThemePreference;
  locale: Locale;
  sidebarOpen: boolean;
  inspectorOpen: boolean;
  toasts: Toast[];
  resolvedTheme: () => "light" | "dark";
  setTheme: (next: ThemePreference) => void;
  setLocale: (next: Locale) => void;
  toggleSidebar: (force?: boolean) => void;
  toggleInspector: (force?: boolean) => void;
  toast: (message: string, tone?: ToastTone, detail?: string) => string;
  dismiss: (id: string) => void;
}

function resolveTheme(theme: ThemePreference): "light" | "dark" {
  if (theme !== "system") return theme;
  if (typeof matchMedia === "function" && matchMedia("(prefers-color-scheme: dark)").matches) {
    return "dark";
  }
  return "light";
}

export const useUiStore = create<UiState>((set, get) => ({
  theme: loadTheme(),
  locale: loadLocale(),
  sidebarOpen: false,
  inspectorOpen: true,
  toasts: [],

  resolvedTheme: () => resolveTheme(get().theme),

  setTheme: (next) => {
    saveTheme(next);
    set({ theme: next });
    if (typeof document !== "undefined") {
      document.documentElement.dataset.theme = resolveTheme(next);
    }
  },

  setLocale: (next) => {
    set({ locale: next });
    try {
      localStorage.setItem(localeStorageKey, next);
    } catch {
      return;
    }
  },

  toggleSidebar: (force) => set((state) => ({ sidebarOpen: force ?? !state.sidebarOpen })),
  toggleInspector: (force) => set((state) => ({ inspectorOpen: force ?? !state.inspectorOpen })),

  toast: (message, tone = "info", detail) => {
    const id = `toast_${++counter}`;
    set((state) => ({ toasts: [...state.toasts, { id, tone, message, detail }] }));
    const timeout = tone === "danger" ? 8000 : 4500;
    setTimeout(() => get().dismiss(id), timeout);
    return id;
  },

  dismiss: (id) => set((state) => ({ toasts: state.toasts.filter((item) => item.id !== id) })),
}));
```

- [ ] **Step 6: Run both tests and typecheck**

Run:

```bash
npx vitest run tests/state/auth.spec.ts tests/state/ui.spec.ts
npm run typecheck
```

Expected: PASS.

- [ ] **Step 7: Commit checkpoint**

Only if authorized:

```bash
git add webui/src/state/auth.ts webui/src/state/ui.ts webui/tests/state/auth.spec.ts webui/tests/state/ui.spec.ts
git commit -m "feat(webui): add auth and UI Zustand stores"
```

---

### Task 5: Realtime, Events, and Dispatch

**Files:**
- Create: `webui/src/state/events.ts`
- Create: `webui/src/state/connection.ts`
- Create: `webui/src/state/dispatch.ts`
- Create: `webui/tests/state/events.spec.ts`
- Create: `webui/tests/state/connection.spec.ts`

**Interfaces:**
- Consumes: `RealtimeConnection`, `SseFrame`, `normalizeEvent`, `normalizeResync`, `setApiLogSink`, `EventEnvelope`, `HttpLogEntry`.
- Produces: `useEventsStore` with `{ buffer, visible, httpLog, deadLetters, paused, dedupDropped, bufferDropped, unknownCount, cursor, resyncToken, lastResync, ingest(frame), noteResync(payload), clearBuffer(), togglePause() }`; `useConnectionStore` with `{ state, detail, lastEventAt, reconnects, start(), stop(), restart(), statusText() }`; `dispatchEvent(event)`, `refreshAfterResync()`.

- [ ] **Step 1: Write the failing events test**

Create `tests/state/events.spec.ts`:

```ts
import { beforeEach, describe, expect, it } from "vitest";
import { useEventsStore } from "../../src/state/events";

function frame(seq: number, type = "turn.completed") {
  return {
    id: String(seq),
    event: type,
    data: JSON.stringify({
      ID: `evt_${seq}`,
      Seq: seq,
      SessionID: "sess_1",
      TurnID: "turn_1",
      Type: type,
      OccurredAt: "2026-12-13T00:00:00Z",
      Data: {},
    }),
  };
}

describe("events store", () => {
  beforeEach(() => {
    useEventsStore.getState().clearBuffer();
    useEventsStore.setState({ paused: false, cursor: 0, resyncToken: 0, lastResync: null });
  });

  it("deduplicates by event id and keeps the max cursor", () => {
    useEventsStore.getState().ingest(frame(1));
    useEventsStore.getState().ingest(frame(1));
    useEventsStore.getState().ingest(frame(2));
    expect(useEventsStore.getState().buffer).toHaveLength(2);
    expect(useEventsStore.getState().dedupDropped).toBe(1);
    expect(useEventsStore.getState().cursor).toBe(2);
  });

  it("records malformed frames as dead letters", () => {
    useEventsStore.getState().ingest({ data: "not-json" });
    expect(useEventsStore.getState().deadLetters).toHaveLength(1);
  });

  it("increments resyncToken on resync", () => {
    useEventsStore.getState().noteResync({ reason: "gap_too_old", last_seq: 9 });
    expect(useEventsStore.getState().resyncToken).toBe(1);
    expect(useEventsStore.getState().lastResync?.reason).toBe("gap_too_old");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

Run:

```bash
npx vitest run tests/state/events.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/state/events'".

- [ ] **Step 3: Implement the events store**

Create `src/state/events.ts`:

```ts
import { create } from "zustand";
import { setApiLogSink } from "../core/api";
import { normalizeEvent, normalizeResync } from "../core/reducer";
import type { SseFrame } from "../core/sse";
import type { EventEnvelope, HttpLogEntry } from "../core/types";
import { dispatchEvent, refreshAfterResync } from "./dispatch";

const MAX_EVENTS = 5000;
const MAX_HTTP = 200;
const MAX_DEAD = 20;

const KNOWN_PREFIXES = [
  "session.",
  "turn.",
  "trigger.",
  "webhook.",
  "message.",
  "email.",
  "channel.",
  "supervision.",
  "anomaly.",
  "escalation.",
  "approval.",
  "callback.",
  "config.",
  "mcp.",
];

function safeParse(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

interface EventsState {
  buffer: EventEnvelope[];
  visible: EventEnvelope[];
  httpLog: HttpLogEntry[];
  deadLetters: Array<{ at: string; raw: unknown }>;
  paused: boolean;
  dedupDropped: number;
  bufferDropped: number;
  unknownCount: number;
  cursor: number;
  resyncToken: number;
  lastResync: { reason: string; lastSeq?: number; at: string } | null;
  initialized: boolean;
  init: () => void;
  ingest: (frame: SseFrame) => void;
  noteResync: (payload: unknown) => void;
  clearBuffer: () => void;
  togglePause: () => void;
}

const seen = new Set<string>();

export const useEventsStore = create<EventsState>((set, get) => ({
  buffer: [],
  visible: [],
  httpLog: [],
  deadLetters: [],
  paused: false,
  dedupDropped: 0,
  bufferDropped: 0,
  unknownCount: 0,
  cursor: 0,
  resyncToken: 0,
  lastResync: null,
  initialized: false,

  init: () => {
    if (get().initialized) return;
    set({ initialized: true });
    setApiLogSink((entry) => {
      set((state) => ({ httpLog: [entry, ...state.httpLog].slice(0, MAX_HTTP) }));
    });
  },

  ingest: (frame) => {
    const event = normalizeEvent(safeParse(frame.data), { id: frame.id, event: frame.event });
    if (!event) {
      set((state) => ({
        deadLetters: [{ at: new Date().toISOString(), raw: frame }, ...state.deadLetters].slice(0, MAX_DEAD),
      }));
      return;
    }
    if (!Number.isFinite(event.seq) || !event.id) return;
    if (seen.has(event.id)) {
      set((state) => ({ dedupDropped: state.dedupDropped + 1 }));
      return;
    }
    seen.add(event.id);
    const state = get();
    const nextBuffer = [event, ...state.buffer].slice(0, MAX_EVENTS);
    const isKnown = KNOWN_PREFIXES.some((prefix) => event.type.startsWith(prefix));
    set({
      buffer: nextBuffer,
      visible: state.paused ? [] : nextBuffer,
      cursor: Math.max(state.cursor, event.seq),
      bufferDropped: state.buffer.length >= MAX_EVENTS ? state.bufferDropped + 1 : state.bufferDropped,
      unknownCount: isKnown ? state.unknownCount : state.unknownCount + 1,
    });
    if (seen.size > MAX_EVENTS * 2) {
      seen.clear();
      for (const item of nextBuffer) seen.add(item.id);
    }
    dispatchEvent(event);
  },

  noteResync: (payload) => {
    const info = normalizeResync(payload);
    set((state) => ({
      lastResync: { ...info, at: new Date().toISOString() },
      resyncToken: state.resyncToken + 1,
    }));
    refreshAfterResync();
  },

  clearBuffer: () => {
    seen.clear();
    set({
      buffer: [],
      visible: [],
      deadLetters: [],
      dedupDropped: 0,
      bufferDropped: 0,
      unknownCount: 0,
    });
  },

  togglePause: () => {
    set((state) => ({ paused: !state.paused, visible: state.paused ? state.buffer : [] }));
  },
}));
```

- [ ] **Step 4: Write the failing connection test**

Create `tests/state/connection.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useConnectionStore } from "../../src/state/connection";

describe("connection store", () => {
  beforeEach(() => {
    useConnectionStore.getState().stop();
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
    });
  });

  it("reports a readable status", () => {
    useConnectionStore.setState({ state: "stale" });
    expect(useConnectionStore.getState().statusText()).toBe("connection.stale");
  });

  it("stops without throwing when never started", () => {
    expect(() => useConnectionStore.getState().stop()).not.toThrow();
  });

  it("does not start without a token", () => {
    useAuthStore.setState({ token: "" });
    useConnectionStore.getState().start();
    expect(useConnectionStore.getState().state).toBe("idle");
  });
});
```

Run:

```bash
npx vitest run tests/state/connection.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/state/connection'".

- [ ] **Step 5: Implement the connection store**

Create `src/state/connection.ts`:

```ts
import { create } from "zustand";
import { RealtimeConnection, type RealtimeState } from "../core/sse";
import { useAuthStore } from "./auth";
import { useEventsStore } from "./events";

const TYPES = [
  "session.*",
  "turn.*",
  "approval.*",
  "escalation.*",
  "anomaly.*",
  "supervision.*",
  "trigger.*",
  "webhook.*",
  "message.*",
  "email.*",
  "channel.*",
  "callback.*",
  "config.*",
  "mcp.*",
].join(",");

interface ConnectionState {
  state: RealtimeState;
  detail: string;
  lastEventAt: string | null;
  reconnects: number;
  startedAt: string | null;
  start: () => void;
  stop: () => void;
  restart: () => void;
  statusText: () => string;
}

let connection: RealtimeConnection | null = null;

export const useConnectionStore = create<ConnectionState>((set, get) => ({
  state: "idle",
  detail: "",
  lastEventAt: null,
  reconnects: 0,
  startedAt: null,

  start: () => {
    const auth = useAuthStore.getState();
    if (!auth.connected || !auth.token) return;
    const events = useEventsStore.getState();
    events.init();
    get().stop();
    const base = auth.baseUrl.replace(/\/+$/, "");
    connection = new RealtimeConnection({
      url: `${base}/v1/events`,
      token: auth.token,
      types: TYPES,
      cursor: events.cursor,
      onFrame: (frame) => {
        set({ lastEventAt: new Date().toISOString() });
        useEventsStore.getState().ingest(frame);
      },
      onResync: (payload) => {
        set({ lastEventAt: new Date().toISOString() });
        useEventsStore.getState().noteResync(payload);
      },
      onState: (next, why) => {
        const previous = get().state;
        set({
          state: next,
          detail: why ?? "",
          reconnects: next === "reconnecting" && previous !== "reconnecting"
            ? get().reconnects + 1
            : get().reconnects,
          startedAt: next === "open" ? new Date().toISOString() : get().startedAt,
          lastEventAt: next === "open" ? new Date().toISOString() : get().lastEventAt,
        });
      },
    });
    connection.start();
  },

  stop: () => {
    connection?.stop();
    connection = null;
    set({ state: "idle", detail: "" });
  },

  restart: () => {
    if (connection) connection.restart();
    else get().start();
  },

  statusText: () => {
    switch (get().state) {
      case "open":
        return "connection.open";
      case "connecting":
        return "connection.connecting";
      case "reconnecting":
        return "connection.reconnecting";
      case "stale":
        return "connection.stale";
      case "auth_error":
        return "connection.authError";
      case "closed":
        return "connection.closed";
      default:
        return "connection.idle";
    }
  },
}));
```

- [ ] **Step 6: Implement injectable dispatch**

Create `src/state/dispatch.ts`:

```ts
import type { EventEnvelope } from "../core/types";

type EventHandler = (event: EventEnvelope) => void;

let onEvent: EventHandler = () => undefined;
let onResync = () => undefined;

export function setEventDispatcher(handler: EventHandler): void {
  onEvent = handler;
}

export function setResyncHandler(handler: () => void): void {
  onResync = handler;
}

export function dispatchEvent(event: EventEnvelope): void {
  onEvent(event);
}

export function refreshAfterResync(): void {
  onResync();
}
```

Task 6 replaces the default handlers with the domain stores.

- [ ] **Step 7: Run tests and typecheck**

```bash
npx vitest run tests/state/events.spec.ts tests/state/connection.spec.ts
npm run typecheck
```

Expected: PASS.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 6: Domain Stores

**Files:**
- Create: `webui/src/state/sessions.ts`
- Create: `webui/src/state/turns.ts`
- Create: `webui/src/state/approvals.ts`
- Create: `webui/src/state/escalations.ts`
- Create: `webui/src/state/agents.ts`
- Modify: `webui/src/state/dispatch.ts` (register handlers)
- Create: `webui/tests/state/sessions.spec.ts`
- Create: `webui/tests/state/turns.spec.ts`
- Create: `webui/tests/state/inbox.spec.ts`

**Interfaces:**
- Consumes: core modules, `useAuthStore`, `useUiStore`, `dispatch` registration.
- Produces: the five domain stores and the real event dispatch.

- [ ] **Step 1: Write the failing sessions test**

Create `tests/state/sessions.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useSessionsStore } from "../../src/state/sessions";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("sessions store", () => {
  beforeEach(() => {
    useSessionsStore.setState({
      items: [],
      current: null,
      nextCursor: "",
      hasMore: false,
      loading: false,
      loaded: false,
      error: null,
      filter: { status: "", agent_id: "" },
    });
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
    });
  });

  it("loads and merges sessions", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        jsonResponse({
          data: [{ id: "s1", agent_id: "a1", status: "idle" }],
          next_cursor: "",
          has_more: false,
        }),
      ),
    );
    await useSessionsStore.getState().load(true);
    expect(useSessionsStore.getState().items).toHaveLength(1);
    expect(useSessionsStore.getState().loaded).toBe(true);
  });

  it("applies a session event to the list", () => {
    useSessionsStore.setState({
      items: [{ id: "s1", agent_id: "a1", status: "idle" }],
    });
    useSessionsStore.getState().applyEvent({
      id: "evt_1",
      seq: 1,
      session_id: "s1",
      type: "session.parked",
      occurred_at: "2026-12-13T00:00:00Z",
      data: { wait_reason: "supervision" },
    });
    expect(useSessionsStore.getState().items[0]?.status).toBe("waiting");
    expect(useSessionsStore.getState().items[0]?.wait_reason).toBe("supervision");
  });

  it("creates a session and applies name via PATCH", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(jsonResponse({ session_id: "s2", status: "idle" }, 201))
      .mockResolvedValueOnce(jsonResponse({ id: "s2", agent_id: "a1", status: "idle", name: "Session 2" }))
      .mockResolvedValueOnce(jsonResponse({ id: "s2", agent_id: "a1", status: "idle", name: "Renamed" }));
    vi.stubGlobal("fetch", fetchMock);
    const session = await useSessionsStore.getState().create({ agent: "fake", name: "Renamed" });
    expect(session.name).toBe("Renamed");
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/state/sessions.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/state/sessions'".

- [ ] **Step 3: Implement the sessions store**

Create `src/state/sessions.ts`:

```ts
import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import { newId } from "../core/id";
import { applySessionEvent } from "../core/reducer";
import type { EventEnvelope, Session } from "../core/types";
import { useAuthStore } from "./auth";

export interface SessionFilter {
  status: string;
  agent_id: string;
}

interface CreateSessionInput {
  agent: string;
  name?: string;
  workdir?: string;
  permission_policy?: string;
  supervision_enabled?: boolean;
}

interface SessionsState {
  items: Session[];
  nextCursor: string;
  hasMore: boolean;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  filter: SessionFilter;
  current: Session | null;
  currentLoading: boolean;
  currentError: FriendlyError | null;
  load: (reset?: boolean) => Promise<void>;
  loadMore: () => Promise<void>;
  open: (id: string) => Promise<Session | null>;
  loadOne: (id: string) => Promise<void>;
  create: (body: CreateSessionInput) => Promise<Session>;
  suspend: (id: string) => Promise<void>;
  resume: (id: string) => Promise<void>;
  park: (id: string) => Promise<void>;
  complete: (id: string, summary?: string) => Promise<void>;
  remove: (id: string) => Promise<void>;
  setFilter: (next: Partial<SessionFilter>) => void;
  applyEvent: (event: EventEnvelope) => void;
  refresh: () => Promise<void>;
  clear: () => void;
}

const inFlight = new Set<string>();

function upsert(items: Session[], session: Session): Session[] {
  const index = items.findIndex((item) => item.id === session.id);
  if (index === -1) return [session, ...items];
  const next = items.slice();
  next[index] = { ...items[index], ...session };
  return next;
}

export const useSessionsStore = create<SessionsState>((set, get) => ({
  items: [],
  nextCursor: "",
  hasMore: false,
  loading: false,
  loaded: false,
  error: null,
  filter: { status: "", agent_id: "" },
  current: null,
  currentLoading: false,
  currentError: null,

  load: async (reset = true) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    if (reset) set({ items: [], nextCursor: "", hasMore: false, loaded: false });
    try {
      const client = useAuthStore.getState().client();
      const filter = get().filter;
      const page = await client.listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        limit: 50,
      });
      set({
        items: reset ? page.data ?? [] : mergeItems(get().items, page.data ?? []),
        nextCursor: page.next_cursor ?? "",
        hasMore: !!page.has_more,
        loaded: true,
      });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  loadMore: async () => {
    const state = get();
    if (!state.hasMore || !state.nextCursor || state.loading) return;
    set({ loading: true });
    try {
      const client = useAuthStore.getState().client();
      const filter = state.filter;
      const page = await client.listSessions({
        status: filter.status || undefined,
        agent_id: filter.agent_id || undefined,
        after: state.nextCursor,
        limit: 50,
      });
      set({
        items: mergeItems(get().items, page.data ?? []),
        nextCursor: page.next_cursor ?? "",
        hasMore: !!page.has_more,
      });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  open: async (id) => {
    set({ currentLoading: true, currentError: null });
    try {
      const session = await useAuthStore.getState().client().getSession(id);
      set({ current: session, items: upsert(get().items, session) });
      return session;
    } catch (error) {
      set({ currentError: friendlyError(error), current: null });
      return null;
    } finally {
      set({ currentLoading: false });
    }
  },

  loadOne: async (id) => {
    if (inFlight.has(id)) return;
    inFlight.add(id);
    try {
      const session = await useAuthStore.getState().client().getSession(id);
      set({
        items: upsert(get().items, session),
        current: get().current?.id === id ? session : get().current,
      });
    } catch (error) {
      if (get().current?.id === id) set({ currentError: friendlyError(error) });
    } finally {
      inFlight.delete(id);
    }
  },

  create: async (body) => {
    const client = useAuthStore.getState().client();
    const created = await client.createSession(body, newId("idem"));
    let session = await client.getSession(created.session_id);
    if (body.name && session.name !== body.name) {
      try {
        session = await client.patchSession(created.session_id, { name: body.name });
      } catch {
        set({ current: session });
      }
    }
    set({ items: upsert(get().items, session), current: session });
    return session;
  },

  suspend: async (id) => {
    await useAuthStore.getState().client().suspendSession(id);
    await get().loadOne(id);
  },

  resume: async (id) => {
    await useAuthStore.getState().client().resumeSession(id);
    await get().loadOne(id);
  },

  park: async (id) => {
    await useAuthStore.getState().client().parkSession(id);
    await get().loadOne(id);
  },

  complete: async (id, summary) => {
    await useAuthStore.getState().client().completeSession(id, {
      summary,
      idempotency_key: newId("idem"),
    });
    await get().loadOne(id);
  },

  remove: async (id) => {
    await useAuthStore.getState().client().deleteSession(id);
    set((state) => ({
      items: state.items.filter((item) => item.id !== id),
      current: state.current?.id === id ? null : state.current,
    }));
  },

  setFilter: (next) => set((state) => ({ filter: { ...state.filter, ...next } })),

  applyEvent: (event) => {
    const id = event.session_id;
    if (!id) return;
    const state = get();
    const existing = state.items.find((item) => item.id === id);
    if (existing) {
      const next = applySessionEvent(existing, event);
      if (next) set({ items: upsert(state.items, next) });
      return;
    }
    if (state.current?.id === id) {
      const next = applySessionEvent(state.current, event);
      if (next) set({ current: next });
      return;
    }
    if (
      event.type === "session.created" ||
      event.type === "session.ready" ||
      event.type === "session.resumed"
    ) {
      void get().loadOne(id);
    }
  },

  refresh: async () => {
    await get().load(true);
    if (get().current?.id) await get().open(get().current!.id);
  },

  clear: () => set({
    items: [],
    current: null,
    currentError: null,
    nextCursor: "",
    hasMore: false,
    loaded: false,
  }),
}));

function mergeItems(current: Session[], incoming: Session[]): Session[] {
  const map = new Map(current.map((item) => [item.id, item]));
  for (const session of incoming) {
    const existing = map.get(session.id);
    map.set(session.id, existing ? { ...existing, ...session } : session);
  }
  return Array.from(map.values());
}
```

- [ ] **Step 4: Implement turns store**

Create `src/state/turns.ts`:

```ts
import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import { newId } from "../core/id";
import { applyTurnEvent, emptyTurnView, turnFromApi } from "../core/reducer";
import type { EventEnvelope, Turn, TurnView } from "../core/types";
import { useAuthStore } from "./auth";

interface TurnListState {
  loading: boolean;
  loaded: boolean;
  nextCursor: string;
  hasMore: boolean;
  error: FriendlyError | null;
}

interface TurnsState {
  bySession: Record<string, TurnView[]>;
  stateBySession: Record<string, TurnListState>;
  sending: Record<string, number>;
  state: (sessionId: string) => TurnListState;
  turnsFor: (sessionId: string) => TurnView[];
  load: (sessionId: string, reset?: boolean) => Promise<void>;
  ensure: (sessionId: string) => Promise<void>;
  send: (sessionId: string, text: string, idempotencyKey?: string) => Promise<TurnView>;
  cancel: (turnId: string) => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: (sessionId?: string) => void;
}

function emptyState(): TurnListState {
  return { loading: false, loaded: false, nextCursor: "", hasMore: false, error: null };
}

function isTerminal(status: string): boolean {
  return status === "succeeded" || status === "failed" || status === "cancelled";
}

function mergeView(loaded: TurnView, existing: TurnView | undefined): TurnView {
  if (!existing) return loaded;
  return {
    ...loaded,
    inputText: existing.inputText || loaded.inputText,
    output: existing.output || loaded.output,
    thinking: existing.thinking || loaded.thinking,
    tools: existing.tools.length ? existing.tools : loaded.tools,
    plan: existing.plan.length ? existing.plan : loaded.plan,
    usage: existing.usage ?? loaded.usage,
    stopReason: existing.stopReason ?? loaded.stopReason,
    error: existing.error ?? loaded.error,
    status: isTerminal(existing.status) && !isTerminal(loaded.status) ? existing.status : loaded.status,
    degraded:
      isTerminal(loaded.status) &&
      !(existing.output || loaded.output) &&
      !(existing.thinking || loaded.thinking) &&
      !(existing.tools.length || loaded.tools.length),
  };
}

const verifying = new Set<string>();

export const useTurnsStore = create<TurnsState>((set, get) => ({
  bySession: {},
  stateBySession: {},
  sending: {},

  state: (sessionId) => get().stateBySession[sessionId] ?? emptyState(),

  turnsFor: (sessionId) => get().bySession[sessionId] ?? [],

  load: async (sessionId, reset = true) => {
    const current = get().state(sessionId);
    if (current.loading) return;
    set((state) => ({
      stateBySession: {
        ...state.stateBySession,
        [sessionId]: { ...current, loading: true, error: null },
      },
      bySession: reset && !current.loaded ? { ...state.bySession, [sessionId]: [] } : state.bySession,
    }));
    try {
      const page = await useAuthStore.getState().client().listTurns(sessionId, { limit: 100 });
      const loaded = (page.data ?? []).map(turnFromApi).reverse();
      const existing = get().bySession[sessionId] ?? [];
      const existingById = new Map(existing.map((turn) => [turn.id, turn]));
      const merged = loaded.map((turn) => mergeView(turn, existingById.get(turn.id)));
      const optimistic = existing.filter((turn) => turn.status === "sending");
      set((state) => ({
        bySession: { ...state.bySession, [sessionId]: [...merged, ...optimistic] },
        stateBySession: {
          ...state.stateBySession,
          [sessionId]: {
            ...state.stateBySession[sessionId]!,
            loading: false,
            loaded: true,
            nextCursor: page.next_cursor ?? "",
            hasMore: !!page.has_more,
            error: null,
          },
        },
      }));
    } catch (error) {
      set((state) => ({
        stateBySession: {
          ...state.stateBySession,
          [sessionId]: { ...state.stateBySession[sessionId]!, loading: false, error: friendlyError(error) },
        },
      }));
    }
  },

  ensure: async (sessionId) => {
    const current = get().state(sessionId);
    if (current.loaded || current.loading) return;
    await get().load(sessionId, true);
  },

  send: async (sessionId, text, idempotencyKey = newId("idem")) => {
    const trimmed = text.trim();
    if (!trimmed) throw new Error("Message must not be empty");
    const localId = newId("client");
    const optimistic: TurnView = {
      ...emptyTurnView(sessionId, localId, "sending"),
      inputText: trimmed,
    };
    set((state) => ({
      bySession: { ...state.bySession, [sessionId]: [...get().turnsFor(sessionId), optimistic] },
      sending: { ...state.sending, [sessionId]: (state.sending[sessionId] ?? 0) + 1 },
    }));
    try {
      const response = await useAuthStore.getState().client().createTurn(sessionId, trimmed, idempotencyKey);
      const current = get().turnsFor(sessionId);
      const optimisticEntry = current.find((turn) => turn.id === localId);
      const eventBacked = current.find((turn) => turn.id === response.turn_id);
      if (eventBacked) {
        const merged = optimisticEntry ? mergeView(eventBacked, optimisticEntry) : eventBacked;
        set((state) => ({
          bySession: {
            ...state.bySession,
            [sessionId]: current
              .filter((turn) => turn.id !== localId)
              .map((turn) => (turn.id === response.turn_id ? merged : turn)),
          },
        }));
        return merged;
      }
      const next = current.map((turn) =>
        turn.id === localId
          ? { ...turn, id: response.turn_id, status: "queued" as const, queuedAt: new Date().toISOString() }
          : turn,
      );
      set((state) => ({ bySession: { ...state.bySession, [sessionId]: next } }));
      return next.find((turn) => turn.id === response.turn_id)!;
    } catch (error) {
      set((state) => ({
        bySession: {
          ...state.bySession,
          [sessionId]: get().turnsFor(sessionId).filter((turn) => turn.id !== localId),
        },
      }));
      throw error;
    } finally {
      set((state) => ({
        sending: { ...state.sending, [sessionId]: Math.max(0, (state.sending[sessionId] ?? 0) - 1) },
      }));
    }
  },

  cancel: async (turnId) => {
    await useAuthStore.getState().client().cancelTurn(turnId);
    set((state) => {
      const bySession = Object.fromEntries(
        Object.entries(state.bySession).map(([sessionId, turns]) => [
          sessionId,
          turns.map((turn) => (turn.id === turnId ? { ...turn, status: "cancelled" as const } : turn)),
        ]),
      );
      return { bySession };
    });
  },

  applyEvent: (event) => {
    const sessionId = event.session_id;
    const turnId = event.turn_id;
    if (!sessionId || !turnId) return;
    const state = get();
    const list = state.turnsFor(sessionId);
    const index = list.findIndex((turn) => turn.id === turnId);
    if (index === -1) {
      if (event.type === "turn.queued" || event.type === "turn.started") {
        void get().load(sessionId, true);
      }
      return;
    }
    const view = list[index]!;
    const next = applyTurnEvent(view, event);
    if (!next) return;
    const copy = list.slice();
    copy[index] = next;
    set((store) => ({ bySession: { ...store.bySession, [sessionId]: copy } }));
    if (event.type === "turn.completed" && !verifying.has(turnId)) {
      verifying.add(turnId);
      void useAuthStore
        .getState()
        .client()
        .getTurn(turnId)
        .then((turn) => {
          const current = get().turnsFor(sessionId);
          const currentIndex = current.findIndex((item) => item.id === turnId);
          if (currentIndex === -1) return;
          const merged = mergeView(turnFromApi(turn as Turn), current[currentIndex]);
          const nextList = current.slice();
          nextList[currentIndex] = merged;
          set((store) => ({ bySession: { ...store.bySession, [sessionId]: nextList } }));
        })
        .catch(() => undefined)
        .finally(() => verifying.delete(turnId));
    }
  },

  clear: (sessionId) => {
    if (!sessionId) {
      set({ bySession: {}, stateBySession: {}, sending: {} });
      return;
    }
    set((state) => ({
      bySession: { ...state.bySession, [sessionId]: [] },
      stateBySession: { ...state.stateBySession, [sessionId]: emptyState() },
    }));
  },
}));
```

- [ ] **Step 5: Implement inbox and agents stores**

Create `src/state/approvals.ts`:

```ts
import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Approval, EventEnvelope } from "../core/types";
import { useAuthStore } from "./auth";

interface ApprovalsState {
  items: Approval[];
  filterStatus: string;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  deciding: string[];
  load: (status?: string) => Promise<void>;
  loadForSession: (sessionId: string) => Promise<void>;
  decide: (id: string, decision: "approve" | "deny") => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: () => void;
}

const pending = (status: string) => status === "pending";

export const useApprovalsStore = create<ApprovalsState>((set, get) => ({
  items: [],
  filterStatus: "pending",
  loading: false,
  loaded: false,
  error: null,
  deciding: [],

  load: async (status = get().filterStatus) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listApprovals({
        status: status || undefined,
        limit: 100,
      });
      set({ items: page.data ?? [], loaded: true, filterStatus: status });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  loadForSession: async (sessionId) => {
    try {
      const page = await useAuthStore.getState().client().listApprovals({ session_id: sessionId, limit: 100 });
      const map = new Map(get().items.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      set({ items: Array.from(map.values()) });
    } catch (error) {
      set({ error: friendlyError(error) });
    }
  },

  decide: async (id, decision) => {
    if (!useAuthStore.getState().can("approvals:write")) {
      throw new Error("Missing approvals:write scope");
    }
    if (get().deciding.includes(id)) return;
    set((state) => ({ deciding: [...state.deciding, id] }));
    try {
      await useAuthStore.getState().client().decideApproval(id, decision);
      const updated = get().items.map((item) =>
        item.id === id
          ? {
              ...item,
              status: decision === "approve" ? "approved" : "denied",
              decided_at: new Date().toISOString(),
              decided_by: "human",
            }
          : item,
      );
      set({
        items: get().filterStatus === "pending" ? updated.filter((item) => pending(item.status)) : updated,
      });
    } catch (error) {
      await get().load();
      throw error;
    } finally {
      set((state) => ({ deciding: state.deciding.filter((item) => item !== id) }));
    }
  },

  applyEvent: (event) => {
    if (!event.type.startsWith("approval.")) return;
    const id = typeof event.data?.["approval_id"] === "string" ? event.data["approval_id"] : "";
    if (!id) {
      if (event.type === "approval.requested") void get().load();
      return;
    }
    const index = get().items.findIndex((item) => item.id === id);
    if (event.type === "approval.requested") {
      if (index === -1) void get().load();
      return;
    }
    if (index === -1) return;
    let status = get().items[index]!.status;
    if (event.type === "approval.expired") status = "expired";
    if (event.type === "approval.decided") {
      const decision = event.data?.["decision"];
      status =
        decision === "approve" || decision === "approved"
          ? "approved"
          : decision === "deny" || decision === "denied"
            ? "denied"
            : "approved";
    }
    const next = get().items.slice();
    next[index] = { ...next[index]!, status };
    set({ items: get().filterStatus === "pending" ? next.filter((item) => pending(item.status)) : next });
  },

  clear: () => set({ items: [], loaded: false, error: null, deciding: [] }),
}));
```

Create `src/state/escalations.ts`:

```ts
import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Escalation, EventEnvelope } from "../core/types";
import { useAuthStore } from "./auth";

const OPEN = new Set(["open", "awaiting_reply", "notifying", "nudged"]);

interface EscalationsState {
  items: Escalation[];
  filterStatus: string;
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  replying: string[];
  openCount: () => number;
  openSessionIds: () => Set<string>;
  load: (status?: string) => Promise<void>;
  loadForSession: (sessionId: string) => Promise<void>;
  reply: (id: string, text: string) => Promise<void>;
  applyEvent: (event: EventEnvelope) => void;
  clear: () => void;
}

export const useEscalationsStore = create<EscalationsState>((set, get) => ({
  items: [],
  filterStatus: "open",
  loading: false,
  loaded: false,
  error: null,
  replying: [],

  openCount: () => get().items.filter((item) => OPEN.has(item.status)).length,

  openSessionIds: () => {
    const ids = new Set<string>();
    for (const item of get().items) if (OPEN.has(item.status)) ids.add(item.session_id);
    return ids;
  },

  load: async (status = get().filterStatus) => {
    if (get().loading) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listEscalations({
        status: status || undefined,
        limit: 100,
      });
      set({ items: page.data ?? [], loaded: true, filterStatus: status });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  loadForSession: async (sessionId) => {
    try {
      const page = await useAuthStore.getState().client().listEscalations({ session_id: sessionId, limit: 100 });
      const map = new Map(get().items.map((item) => [item.id, item]));
      for (const item of page.data ?? []) map.set(item.id, item);
      set({ items: Array.from(map.values()) });
    } catch (error) {
      set({ error: friendlyError(error) });
    }
  },

  reply: async (id, text) => {
    if (!useAuthStore.getState().can("supervision:write")) {
      throw new Error("Missing supervision:write scope");
    }
    if (get().replying.includes(id)) return;
    set((state) => ({ replying: [...state.replying, id] }));
    try {
      await useAuthStore.getState().client().replyEscalation(id, text);
      set((state) => ({
        items: state.items.map((item) => (item.id === id ? { ...item, reply: text } : item)),
      }));
    } finally {
      set((state) => ({ replying: state.replying.filter((item) => item !== id) }));
    }
  },

  applyEvent: (event) => {
    if (!event.type.startsWith("escalation.")) return;
    const id = typeof event.data?.["escalation_id"] === "string" ? event.data["escalation_id"] : "";
    if (!id) {
      if (event.type === "escalation.opened") void get().load();
      return;
    }
    const index = get().items.findIndex((item) => item.id === id);
    if (event.type === "escalation.opened") {
      if (index === -1) void get().load();
      return;
    }
    if (index === -1) return;
    let status = get().items[index]!.status;
    if (event.type === "escalation.resolved") status = "resolved";
    if (event.type === "escalation.expired") status = "expired";
    if (event.type === "escalation.replied") status = "awaiting_reply";
    const next = get().items.slice();
    next[index] = { ...next[index]!, status };
    set({
      items: get().filterStatus === "open" ? next.filter((item) => OPEN.has(item.status)) : next,
    });
  },

  clear: () => set({ items: [], loaded: false, error: null, replying: [] }),
}));
```

Create `src/state/agents.ts`:

```ts
import { create } from "zustand";
import { friendlyError, type FriendlyError } from "../core/errors";
import type { Agent } from "../core/types";
import { useAuthStore } from "./auth";

interface AgentsState {
  items: Agent[];
  loading: boolean;
  loaded: boolean;
  error: FriendlyError | null;
  load: (force?: boolean) => Promise<void>;
  upsert: (agent: Agent) => void;
  byId: () => Record<string, Agent>;
  nameFor: (id: string | undefined) => string;
}

export const useAgentsStore = create<AgentsState>((set, get) => ({
  items: [],
  loading: false,
  loaded: false,
  error: null,

  load: async (force = false) => {
    if (get().loading) return;
    if (get().loaded && !force) return;
    set({ loading: true, error: null });
    try {
      const page = await useAuthStore.getState().client().listAgents({ limit: 100 });
      set({ items: page.data ?? [], loaded: true });
    } catch (error) {
      set({ error: friendlyError(error) });
    } finally {
      set({ loading: false });
    }
  },

  upsert: (agent) => {
    const index = get().items.findIndex((item) => item.id === agent.id);
    if (index === -1) {
      set((state) => ({ items: [...state.items, agent] }));
      return;
    }
    const next = get().items.slice();
    next[index] = { ...next[index], ...agent };
    set({ items: next });
  },

  byId: () => {
    const map: Record<string, Agent> = {};
    for (const agent of get().items) map[agent.id] = agent;
    return map;
  },

  nameFor: (id) => {
    if (!id) return "—";
    const agent = get().byId()[id];
    return agent?.name || agent?.key || id;
  },
}));
```

- [ ] **Step 6: Register dispatch handlers**

Modify `src/state/dispatch.ts`:

```ts
import type { EventEnvelope } from "../core/types";
import { useAgentsStore } from "./agents";
import { useApprovalsStore } from "./approvals";
import { useAuthStore } from "./auth";
import { useEscalationsStore } from "./escalations";
import { useSessionsStore } from "./sessions";
import { useTurnsStore } from "./turns";

type EventHandler = (event: EventEnvelope) => void;

let onEvent: EventHandler = () => undefined;
let onResync = () => undefined;

export function setEventDispatcher(handler: EventHandler): void {
  onEvent = handler;
}

export function setResyncHandler(handler: () => void): void {
  onResync = handler;
}

export function dispatchEvent(event: EventEnvelope): void {
  onEvent(event);
}

export function refreshAfterResync(): void {
  onResync();
}

setEventDispatcher((event) => {
  useSessionsStore.getState().applyEvent(event);
  useTurnsStore.getState().applyEvent(event);
  useApprovalsStore.getState().applyEvent(event);
  useEscalationsStore.getState().applyEvent(event);
});

setResyncHandler(() => {
  const auth = useAuthStore.getState();
  if (!auth.connected) return;
  void useSessionsStore.getState().load(true);
  void useApprovalsStore.getState().load();
  void useEscalationsStore.getState().load();
  void useAgentsStore.getState().load(true);
  const currentId = useSessionsStore.getState().current?.id;
  if (currentId) void useTurnsStore.getState().load(currentId, true);
});
```

- [ ] **Step 7: Add turns and inbox tests**

Create `tests/state/turns.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useAuthStore } from "../../src/state/auth";
import { useTurnsStore } from "../../src/state/turns";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("turns store", () => {
  beforeEach(() => {
    useTurnsStore.getState().clear();
    useAuthStore.setState({ connected: true, token: "tok", baseUrl: "http://127.0.0.1:8080" });
  });

  it("creates an optimistic sending turn and merges the 202 response", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ turn_id: "t1" }, 202)));
    const promise = useTurnsStore.getState().send("s1", "hello");
    expect(useTurnsStore.getState().turnsFor("s1")[0]?.status).toBe("sending");
    const turn = await promise;
    expect(turn.id).toBe("t1");
    expect(turn.status).toBe("queued");
  });

  it("applies a completed event and keeps output", () => {
    useTurnsStore.setState({
      bySession: { s1: [{ id: "t1", sessionId: "s1", status: "running", inputText: "hi", output: "", thinking: "", tools: [], plan: [] }] },
    });
    useTurnsStore.getState().applyEvent({
      id: "e1",
      seq: 1,
      session_id: "s1",
      turn_id: "t1",
      type: "turn.completed",
      occurred_at: "2026-12-13T00:00:00Z",
      data: { stop_reason: "end_turn" },
    });
    expect(useTurnsStore.getState().turnsFor("s1")[0]?.status).toBe("succeeded");
  });
});
```

Create `tests/state/inbox.spec.ts`:

```ts
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useApprovalsStore } from "../../src/state/approvals";
import { useEscalationsStore } from "../../src/state/escalations";
import { useAuthStore } from "../../src/state/auth";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

describe("inbox stores", () => {
  beforeEach(() => {
    useApprovalsStore.getState().clear();
    useEscalationsStore.getState().clear();
    useAuthStore.setState({
      connected: true,
      token: "tok",
      baseUrl: "http://127.0.0.1:8080",
      scopes: ["admin:*"],
    });
  });

  it("loads pending approvals and removes a decided item", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn()
        .mockResolvedValueOnce(jsonResponse({ data: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending" }] }))
        .mockResolvedValueOnce(jsonResponse({ id: "a1", status: "approved" })),
    );
    await useApprovalsStore.getState().load("pending");
    expect(useApprovalsStore.getState().items).toHaveLength(1);
    await useApprovalsStore.getState().decide("a1", "approve");
    expect(useApprovalsStore.getState().items).toHaveLength(0);
  });

  it("counts open escalations", () => {
    useEscalationsStore.setState({
      items: [
        { id: "e1", session_id: "s1", kind: "ask", status: "open" },
        { id: "e2", session_id: "s1", kind: "ask", status: "resolved" },
      ],
    });
    expect(useEscalationsStore.getState().openCount()).toBe(1);
  });
});
```

- [ ] **Step 8: Run all state tests and typecheck**

```bash
npx vitest run tests/state
npm run typecheck
```

Expected: PASS.

- [ ] **Step 9: Commit checkpoint**

Only if authorized.

### Task 7: OpenUI Detection and Prompt Injection

**Files:**
- Create: `webui/src/openui/detect.ts`
- Create: `webui/src/openui/prompt.ts`
- Create: `webui/tests/openui/detect.spec.ts`
- Create: `webui/tests/openui/prompt.spec.ts`

**Interfaces:**
- Consumes: `createParser`, `Library` from `@openuidev/react-lang`.
- Produces: `detectOpenUI(output: unknown, library: Library): { kind: "openui"; lang: string } | { kind: "markdown"; text: string }`; `openUIStateKey(sessionId)`, `shouldInjectFullPrompt(sessionId)`, `markFullPromptInjected(sessionId)`, `wrapOpenUIPrompt(prompt, text)`, `stripOpenUIPrompt(text)`, `hasOpenUIPrompt(text)`, `buildOpenUIInstructions(library, locale)`.

- [ ] **Step 1: Write the failing detection test**

Create `tests/openui/detect.spec.ts`:

```ts
import { describe, expect, it } from "vitest";
import { createLibrary, defineComponent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import { detectOpenUI } from "../../src/openui/detect";

const Text = defineComponent({
  name: "Text",
  description: "A paragraph",
  props: z.object({ value: z.string() }),
  component: () => null,
});

const Stack = defineComponent({
  name: "Stack",
  description: "A vertical stack",
  props: z.object({ children: z.array(z.unknown()) }),
  component: () => null,
});

const library = createLibrary({ root: "Stack", components: [Stack, Text] });

describe("detectOpenUI", () => {
  it("detects a bare OpenUI program", () => {
    expect(detectOpenUI('root = Stack([Text("hello")])', library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hello")])',
    });
  });

  it("extracts a fenced openui block", () => {
    expect(detectOpenUI('before\n```openui\nroot = Stack([Text("hi")])\n```\nafter', library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hi")])',
    });
  });

  it("reads an object output field", () => {
    expect(detectOpenUI({ openui: 'root = Stack([Text("hi")])' }, library)).toEqual({
      kind: "openui",
      lang: 'root = Stack([Text("hi")])',
    });
  });

  it("falls back to markdown for prose", () => {
    expect(detectOpenUI("Hello **world**", library)).toEqual({
      kind: "markdown",
      text: "Hello **world**",
    });
  });

  it("falls back when the program has no root", () => {
    expect(detectOpenUI('x = Text("hi")', library).kind).toBe("markdown");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/openui/detect.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/openui/detect'".

- [ ] **Step 3: Implement detection**

Create `src/openui/detect.ts`:

```ts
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
```

- [ ] **Step 4: Write the failing prompt test**

Create `tests/openui/prompt.spec.ts`:

```ts
import { beforeEach, describe, expect, it } from "vitest";
import { createLibrary, defineComponent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import {
  buildOpenUIInstructions,
  hasOpenUIPrompt,
  markFullPromptInjected,
  shouldInjectFullPrompt,
  stripOpenUIPrompt,
  wrapOpenUIPrompt,
} from "../../src/openui/prompt";

const Text = defineComponent({
  name: "Text",
  description: "A paragraph",
  props: z.object({ value: z.string() }),
  component: () => null,
});

const Stack = defineComponent({
  name: "Stack",
  description: "A vertical stack",
  props: z.object({ children: z.array(z.unknown()) }),
  component: () => null,
});

const library = createLibrary({ root: "Stack", components: [Stack, Text] });

describe("openui prompt", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("builds instructions containing the library components", () => {
    const prompt = buildOpenUIInstructions(library, "zh-CN");
    expect(prompt).toContain("Stack");
    expect(prompt).toContain("Text");
    expect(prompt.length).toBeGreaterThan(100);
  });

  it("FR-UI-GEN3 wraps and strips the injected block", () => {
    const wrapped = wrapOpenUIPrompt("PROMPT", "用户原文");
    expect(hasOpenUIPrompt(wrapped)).toBe(true);
    expect(stripOpenUIPrompt(wrapped)).toBe("用户原文");
  });

  it("FR-UI-GEN3 tracks the first full injection per session", () => {
    expect(shouldInjectFullPrompt("s1")).toBe(true);
    markFullPromptInjected("s1");
    expect(shouldInjectFullPrompt("s1")).toBe(false);
    expect(shouldInjectFullPrompt("s2")).toBe(true);
  });
});
```

Run:

```bash
npx vitest run tests/openui/prompt.spec.ts
```

Expected: FAIL with "Cannot find module '../../src/openui/prompt'".

- [ ] **Step 5: Implement prompt helpers**

Create `src/openui/prompt.ts`:

```ts
import type { Library } from "@openuidev/react-lang";
import type { Locale } from "../i18n";

export const OPENUI_START = "⟦acp:openui⟧";
export const OPENUI_END = "⟦/acp:openui⟧";

const FULL_PROMPT_PREFIX = "acpweb.openui.full.";

export function openUIStateKey(sessionId: string): string {
  return `acpweb.openui.${sessionId}`;
}

export function shouldInjectFullPrompt(sessionId: string): boolean {
  try {
    return localStorage.getItem(FULL_PROMPT_PREFIX + sessionId) !== "1";
  } catch {
    return true;
  }
}

export function markFullPromptInjected(sessionId: string): void {
  try {
    localStorage.setItem(FULL_PROMPT_PREFIX + sessionId, "1");
  } catch {
    return;
  }
}

export function wrapOpenUIPrompt(prompt: string, text: string): string {
  return `${OPENUI_START}\n${prompt.trim()}\n${OPENUI_END}\n\n${text}`;
}

export function stripOpenUIPrompt(text: string): string {
  const start = text.indexOf(OPENUI_START);
  if (start === -1) return text;
  const end = text.indexOf(OPENUI_END, start);
  if (end === -1) return text;
  return text.slice(end + OPENUI_END.length).replace(/^\s*\n/, "").trimStart();
}

export function hasOpenUIPrompt(text: string): boolean {
  return text.includes(OPENUI_START) && text.includes(OPENUI_END);
}

export function buildOpenUIInstructions(library: Library, locale: Locale): string {
  const language = locale === "en-US" ? "English" : "中文";
  const base = library.prompt({
    preamble: [
      "You are the ACP Prod operations assistant.",
      "Respond with an OpenUI Lang program, not free-form prose.",
      `Write user-facing text in ${language}.`,
    ].join(" "),
    additionalRules: [
      "The program must start with a root statement that calls a component.",
      "Use Markdown or Text for prose and the provided components for ACP data.",
      "Only use the components and actions listed in this library.",
      "Never invent session, approval, or escalation identifiers; use supplied values or write Unknown.",
      "Never output tokens, secrets, passwords, or raw event payloads.",
      "Do not generate park, complete, delete, or cancel actions.",
      "When data is missing, render Unknown instead of guessing.",
    ],
    examples: [
      'root = Card([Text("ACP Prod"), MarkDownRenderer("**2 approvals** are waiting.")])',
    ],
    tools: ["approval_decide", "escalation_reply", "session_suspend", "session_resume"],
    toolCalls: true,
  });
  return base;
}

export function buildOpenUIReminder(locale: Locale): string {
  const language = locale === "en-US" ? "English" : "中文";
  return [
    "Continue using OpenUI Lang for this reply.",
    "Start with a root component call.",
    "Use only the ACP components from the system instructions.",
    `Write user-facing text in ${language}.`,
    "Never invent identifiers or secrets.",
  ].join(" ");
}
```

- [ ] **Step 6: Run both tests**

```bash
npx vitest run tests/openui/detect.spec.ts tests/openui/prompt.spec.ts
npm run typecheck
```

Expected: PASS. If the parser API names differ, inspect `@openuidev/react-lang` types and adjust only the parser call.

- [ ] **Step 7: Commit checkpoint**

Only if authorized.

---

### Task 8: OpenUI Library, Context, and Actions

**Files:**
- Create: `webui/src/openui/acpContext.tsx`
- Create: `webui/src/openui/acpLibrary.tsx`
- Create: `webui/src/openui/actions.ts`
- Create: `webui/src/openui/RendererBoundary.tsx`
- Create: `webui/tests/openui/library.spec.tsx`
- Create: `webui/tests/openui/actions.spec.ts`

**Interfaces:**
- Consumes: `defineComponent`, `defineAction`, `createLibrary`, `Renderer`, `openuiChatLibrary`, `Card`, `Button`; core types; stores.
- Produces: `AcpUiProvider`, `useAcpUi`; `ApprovalCardView`, `EscalationCardView`, `SessionStatusView`, `TurnUsageView`, `ToolCallView`, `PlanStepsView`, `EventListView`; `acpLibrary`; `createToolProvider`; `handleGeneratedAction`; `OpenUIMessage`.

- [ ] **Step 1: Write the failing context/component test**

Create `tests/openui/library.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AcpUiProvider } from "../../src/openui/acpContext";
import { I18nProvider } from "../../src/i18n/context";
import { ApprovalCardView, EscalationCardView } from "../../src/openui/acpLibrary";

function wrap(node: React.ReactNode, overrides = {}) {
  const actions = {
    decideApproval: vi.fn().mockResolvedValue(undefined),
    replyEscalation: vi.fn().mockResolvedValue(undefined),
    openSession: vi.fn(),
    openInspector: vi.fn(),
    sendMessage: vi.fn(),
    toast: vi.fn(),
    ...overrides,
  };
  render(
    <I18nProvider locale="zh-CN" setLocale={() => undefined}>
      <AcpUiProvider actions={actions}>{node}</AcpUiProvider>
    </I18nProvider>,
  );
  return actions;
}

describe("ACP OpenUI components", () => {
  it("approves an approval through the context", async () => {
    const actions = wrap(
      <ApprovalCardView
        props={{
          approvalId: "a1",
          kind: "tool",
          tool: "write_file",
          summary: "Write src/app.ts",
          risk: "medium",
        }}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(actions.decideApproval).toHaveBeenCalledWith("a1", "approve");
  });

  it("replies to an escalation through the context", async () => {
    const actions = wrap(
      <EscalationCardView props={{ escalationId: "e1", kind: "ask", status: "open", question: "Continue?" }} />,
    );
    await userEvent.type(screen.getByPlaceholderText("输入回复…"), "yes");
    await userEvent.click(screen.getByRole("button", { name: "回复" }));
    expect(actions.replyEscalation).toHaveBeenCalledWith("e1", "yes");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/openui/library.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/openui/acpContext'".

- [ ] **Step 3: Implement the ACP context**

Create `src/openui/acpContext.tsx`:

```tsx
import { createContext, useContext, type ReactNode } from "react";

export interface AcpUiActions {
  decideApproval: (id: string, decision: "approve" | "deny") => Promise<void>;
  replyEscalation: (id: string, text: string) => Promise<void>;
  openSession: (id: string) => void;
  openInspector: (tab: "details" | "approvals" | "escalations" | "events" | "usage") => void;
  sendMessage: (text: string) => void;
  toast: (message: string, tone?: "info" | "success" | "warning" | "danger", detail?: string) => void;
}

const AcpUiContext = createContext<AcpUiActions | null>(null);

export function AcpUiProvider({ actions, children }: { actions: AcpUiActions; children: ReactNode }) {
  return <AcpUiContext.Provider value={actions}>{children}</AcpUiContext.Provider>;
}

export function useAcpUi(): AcpUiActions {
  const value = useContext(AcpUiContext);
  if (!value) throw new Error("AcpUiProvider is missing");
  return value;
}
```

- [ ] **Step 4: Implement the OpenUI library**

Create `src/openui/acpLibrary.tsx`:

```tsx
import { Button, Card } from "@openuidev/react-ui";
import { createLibrary, defineAction, defineComponent } from "@openuidev/react-lang";
import { useState } from "react";
import { z } from "zod/v4";
import { useAcpUi } from "./acpContext";
import { useI18nText } from "../i18n/context";

const approvalProps = z.object({
  approvalId: z.string(),
  kind: z.string(),
  tool: z.string().optional(),
  summary: z.string().optional(),
  risk: z.enum(["low", "medium", "high"]).optional(),
  expiresAt: z.string().optional(),
});

export function ApprovalCardView({ props }: { props: z.infer<typeof approvalProps> }) {
  const acp = useAcpUi();
  const { t, formatDate } = useI18nText();
  const [busy, setBusy] = useState<"approve" | "deny" | null>(null);
  async function decide(decision: "approve" | "deny") {
    setBusy(decision);
    try {
      await acp.decideApproval(props.approvalId, decision);
    } catch (error) {
      acp.toast(error instanceof Error ? error.message : "Decision failed", "danger");
    } finally {
      setBusy(null);
    }
  }
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.tool ?? props.kind}</strong>
          <span className="acp-genui-meta">{props.kind}</span>
        </div>
        {props.summary ? <p>{props.summary}</p> : null}
        {props.risk ? <span className="acp-genui-tag">{t("approval.risk")}: {props.risk}</span> : null}
        {props.expiresAt ? <span className="acp-genui-meta">{t("approval.expires")}: {formatDate(props.expiresAt)}</span> : null}
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => void decide("approve")} disabled={busy !== null}>
            {t("approval.approve")}
          </Button>
          <Button size="small" variant="secondary" onClick={() => void decide("deny")} disabled={busy !== null}>
            {t("approval.deny")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const escalationProps = z.object({
  escalationId: z.string(),
  kind: z.string(),
  status: z.string(),
  question: z.string().optional(),
  reason: z.string().optional(),
});

export function EscalationCardView({ props }: { props: z.infer<typeof escalationProps> }) {
  const acp = useAcpUi();
  const { t } = useI18nText();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  async function reply() {
    if (!text.trim()) return;
    setBusy(true);
    try {
      await acp.replyEscalation(props.escalationId, text.trim());
      setText("");
    } catch (error) {
      acp.toast(error instanceof Error ? error.message : "Reply failed", "danger");
    } finally {
      setBusy(false);
    }
  }
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.kind}</strong>
          <span className="acp-genui-meta">{props.status}</span>
        </div>
        {props.question ? <p>{props.question}</p> : null}
        {props.reason ? <p className="acp-genui-meta">{props.reason}</p> : null}
        <textarea
          value={text}
          onChange={(event) => setText(event.target.value)}
          placeholder={t("escalation.replyPlaceholder")}
          aria-label={t("escalation.reply")}
          rows={3}
        />
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => void reply()} disabled={busy || !text.trim()}>
            {t("escalation.reply")}
          </Button>
          <Button size="small" variant="secondary" onClick={() => acp.openInspector("escalations")}>
            {t("common.open")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const sessionProps = z.object({
  sessionId: z.string(),
  name: z.string().optional(),
  status: z.string(),
  waitReason: z.string().optional(),
  agent: z.string().optional(),
});

export function SessionStatusView({ props }: { props: z.infer<typeof sessionProps> }) {
  const acp = useAcpUi();
  const { t } = useI18nText();
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.name ?? props.sessionId}</strong>
          <span className="acp-genui-meta">{props.status}</span>
        </div>
        {props.agent ? <span className="acp-genui-meta">{props.agent}</span> : null}
        {props.waitReason ? <span className="acp-genui-tag">{props.waitReason}</span> : null}
        <div className="acp-genui-actions">
          <Button size="small" onClick={() => acp.openSession(props.sessionId)}>
            {t("session.open")}
          </Button>
        </div>
      </div>
    </Card>
  );
}

const usageProps = z.object({
  inputTokens: z.number().optional(),
  outputTokens: z.number().optional(),
  costUsd: z.number().optional(),
  activeMinutes: z.number().optional(),
});

export function TurnUsageView({ props }: { props: z.infer<typeof usageProps> }) {
  const { t } = useI18nText();
  return (
    <Card>
      <div className="acp-genui-card acp-genui-grid">
        <span>{t("usage.input")}: {props.inputTokens ?? t("common.unknown")}</span>
        <span>{t("usage.output")}: {props.outputTokens ?? t("common.unknown")}</span>
        <span>{t("usage.cost")}: {props.costUsd === undefined ? t("common.unknown") : `$${props.costUsd.toFixed(2)}`}</span>
        <span>{t("usage.minutes")}: {props.activeMinutes ?? t("common.unknown")}</span>
      </div>
    </Card>
  );
}

const toolProps = z.object({
  title: z.string(),
  kind: z.string(),
  status: z.string(),
  inputSummary: z.string().optional(),
  outputSummary: z.string().optional(),
});

export function ToolCallView({ props }: { props: z.infer<typeof toolProps> }) {
  return (
    <Card>
      <div className="acp-genui-card">
        <div>
          <strong>{props.title}</strong>
          <span className="acp-genui-meta">{props.kind} · {props.status}</span>
        </div>
        {props.inputSummary ? <p className="acp-genui-meta">{props.inputSummary}</p> : null}
        {props.outputSummary ? <p className="acp-genui-meta">{props.outputSummary}</p> : null}
      </div>
    </Card>
  );
}

const planProps = z.object({
  steps: z.array(z.object({ text: z.string(), status: z.string().optional() })),
});

export function PlanStepsView({ props }: { props: z.infer<typeof planProps> }) {
  return (
    <Card>
      <ol className="acp-genui-plan">
        {props.steps.map((step, index) => (
          <li key={`${step.text}-${index}`}>
            <span>{step.text}</span>
            {step.status ? <span className="acp-genui-meta">{step.status}</span> : null}
          </li>
        ))}
      </ol>
    </Card>
  );
}

const eventProps = z.object({
  events: z.array(z.object({ type: z.string(), at: z.string(), seq: z.number().optional() })),
});

export function EventListView({ props }: { props: z.infer<typeof eventProps> }) {
  return (
    <Card>
      <ul className="acp-genui-events">
        {props.events.map((event, index) => (
          <li key={`${event.type}-${event.at}-${index}`}>
            <span>{event.type}</span>
            <span className="acp-genui-meta">{event.at}</span>
          </li>
        ))}
      </ul>
    </Card>
  );
}

const ApprovalCard = defineComponent({
  name: "ApprovalCard",
  description: "ACP approval with approve and deny controls. Use only supplied identifiers.",
  props: approvalProps,
  component: ApprovalCardView,
});

const EscalationCard = defineComponent({
  name: "EscalationCard",
  description: "ACP escalation with a reply box. Use only supplied identifiers.",
  props: escalationProps,
  component: EscalationCardView,
});

const SessionStatus = defineComponent({
  name: "SessionStatus",
  description: "ACP session status card with an open action.",
  props: sessionProps,
  component: SessionStatusView,
});

const TurnUsage = defineComponent({
  name: "TurnUsage",
  description: "Token, cost, and active-minute usage.",
  props: usageProps,
  component: TurnUsageView,
});

const ToolCallCard = defineComponent({
  name: "ToolCallCard",
  description: "Read-only tool call summary.",
  props: toolProps,
  component: ToolCallView,
});

const PlanSteps = defineComponent({
  name: "PlanSteps",
  description: "Read-only plan steps.",
  props: planProps,
  component: PlanStepsView,
});

const EventList = defineComponent({
  name: "EventList",
  description: "Read-only compact event list.",
  props: eventProps,
  component: EventListView,
});

export const OpenSession = defineAction({
  name: "OpenSession",
  description: "Open an ACP session",
  params: z.object({ sessionId: z.string() }),
});

export const OpenInspector = defineAction({
  name: "OpenInspector",
  description: "Open an inspector tab",
  params: z.object({ tab: z.enum(["details", "approvals", "escalations", "events", "usage"]) }),
});

export const CopyText = defineAction({
  name: "CopyText",
  description: "Copy text to the clipboard",
  params: z.object({ text: z.string() }),
});

import { openuiChatLibrary } from "@openuidev/react-ui/genui-lib";

export const acpLibrary = openuiChatLibrary.extend({
  components: {
    add: [
      { component: ApprovalCard, slots: ["Card"] },
      { component: EscalationCard, slots: ["Card"] },
      { component: SessionStatus, slots: ["Card"] },
      { component: TurnUsage, slots: ["Card"] },
      { component: ToolCallCard, slots: ["Card"] },
      { component: PlanSteps, slots: ["Card"] },
      { component: EventList, slots: ["Card"] },
    ],
  },
  actions: {
    add: [OpenSession, OpenInspector, CopyText],
  },
});
```

- [ ] **Step 5: Implement the actions bridge**

Create `src/openui/actions.ts`:

```ts
import type { ActionEvent } from "@openuidev/react-lang";
import { z } from "zod/v4";
import type { ApiClient } from "../core/api";
import type { AcpUiActions } from "./acpContext";

const decideSchema = z.object({
  approvalId: z.string().min(1),
  decision: z.enum(["approve", "deny"]),
});

const replySchema = z.object({
  escalationId: z.string().min(1),
  text: z.string().min(1).max(32000),
});

const sessionSchema = z.object({
  sessionId: z.string().min(1),
});

export type ToolProvider = Record<string, (args: unknown) => Promise<unknown>>;

export function createToolProvider(client: () => ApiClient, can: (scope: string) => boolean): ToolProvider {
  return {
    approval_decide: async (args) => {
      const parsed = decideSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid approval_decide arguments");
      if (!can("approvals:write")) throw new Error("Missing approvals:write scope");
      return client().decideApproval(parsed.data.approvalId, parsed.data.decision);
    },
    escalation_reply: async (args) => {
      const parsed = replySchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid escalation_reply arguments");
      if (!can("supervision:write")) throw new Error("Missing supervision:write scope");
      return client().replyEscalation(parsed.data.escalationId, parsed.data.text);
    },
    session_suspend: async (args) => {
      const parsed = sessionSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid session_suspend arguments");
      if (!can("sessions:write")) throw new Error("Missing sessions:write scope");
      return client().suspendSession(parsed.data.sessionId);
    },
    session_resume: async (args) => {
      const parsed = sessionSchema.safeParse(args);
      if (!parsed.success) throw new Error("Invalid session_resume arguments");
      if (!can("sessions:write")) throw new Error("Missing sessions:write scope");
      return client().resumeSession(parsed.data.sessionId);
    },
  };
}

export async function handleGeneratedAction(event: ActionEvent, acp: AcpUiActions): Promise<void> {
  switch (event.type) {
    case "continue_conversation":
      acp.sendMessage(event.humanFriendlyMessage);
      return;
    case "OpenSession": {
      const parsed = sessionSchema.safeParse(event.params);
      if (parsed.success) acp.openSession(parsed.data.sessionId);
      else acp.toast("Invalid session action", "danger");
      return;
    }
    case "OpenInspector": {
      const parsed = z
        .object({ tab: z.enum(["details", "approvals", "escalations", "events", "usage"]) })
        .safeParse(event.params);
      if (parsed.success) acp.openInspector(parsed.data.tab);
      else acp.toast("Invalid inspector action", "danger");
      return;
    }
    case "CopyText": {
      const parsed = z.object({ text: z.string() }).safeParse(event.params);
      if (parsed.success) await navigator.clipboard.writeText(parsed.data.text);
      else acp.toast("Invalid copy action", "danger");
      return;
    }
    case "open_url": {
      const parsed = z.object({ url: z.string().url() }).safeParse(event.params);
      if (parsed.success && /^https?:\/\//.test(parsed.data.url)) {
        window.open(parsed.data.url, "_blank", "noopener,noreferrer");
      } else {
        acp.toast("Blocked URL", "danger");
      }
      return;
    }
    default:
      acp.toast(`Unsupported action: ${event.type}`, "warning");
  }
}
```

- [ ] **Step 6: Implement the Renderer boundary**

Create `src/openui/RendererBoundary.tsx`:

```tsx
import { Renderer, type ActionEvent, type Library, type OpenUIError } from "@openuidev/react-lang";
import { Component, type ErrorInfo, type ReactNode, useState } from "react";

class RendererErrorBoundary extends Component<
  { children: ReactNode; onError: () => void },
  { failed: boolean }
> {
  state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  componentDidCatch(_error: Error, _info: ErrorInfo): void {
    this.props.onError();
  }

  render() {
    if (this.state.failed) return null;
    return this.props.children;
  }
}

export function OpenUIMessage({
  lang,
  library,
  onAction,
  toolProvider,
  fallback,
  isStreaming = false,
}: {
  lang: string;
  library: Library;
  onAction: (event: ActionEvent) => void;
  toolProvider: Record<string, (args: unknown) => Promise<unknown>>;
  fallback: ReactNode;
  isStreaming?: boolean;
}) {
  const [failed, setFailed] = useState(false);
  const [errors, setErrors] = useState<OpenUIError[]>([]);

  if (failed) {
    return (
      <div>
        <p className="acp-fallback-note">Generative view unavailable; fell back to Markdown.</p>
        {fallback}
      </div>
    );
  }

  return (
    <RendererErrorBoundary onError={() => setFailed(true)}>
      <Renderer
        response={lang}
        library={library}
        isStreaming={isStreaming}
        toolProvider={toolProvider}
        onAction={onAction}
        onError={(next) => {
          setErrors(next);
          if (next.some((error) => error.code === "unknown-component" || error.code === "no-root")) {
            setFailed(true);
          }
        }}
      />
    </RendererErrorBoundary>
  );
}
```

- [ ] **Step 7: Write and run the actions test**

Create `tests/openui/actions.spec.ts`:

```ts
import { describe, expect, it, vi } from "vitest";
import { createToolProvider, handleGeneratedAction } from "../../src/openui/actions";

const client = {
  decideApproval: vi.fn().mockResolvedValue({}),
  replyEscalation: vi.fn().mockResolvedValue({}),
  suspendSession: vi.fn().mockResolvedValue({}),
  resumeSession: vi.fn().mockResolvedValue({}),
};

describe("openui actions", () => {
  it("FR-UI-GEN2 rejects invalid approval arguments", async () => {
    const provider = createToolProvider(() => client as never, () => true);
    await expect(provider.approval_decide!({ approvalId: "", decision: "maybe" })).rejects.toThrow(
      "Invalid approval_decide arguments",
    );
  });

  it("FR-UI-GEN2 checks scopes before calling the API", async () => {
    const provider = createToolProvider(() => client as never, () => false);
    await expect(
      provider.approval_decide!({ approvalId: "a1", decision: "approve" }),
    ).rejects.toThrow("Missing approvals:write scope");
    expect(client.decideApproval).not.toHaveBeenCalled();
  });

  it("FR-UI-GEN2 routes navigation actions through the context", async () => {
    const acp = {
      decideApproval: vi.fn(),
      replyEscalation: vi.fn(),
      openSession: vi.fn(),
      openInspector: vi.fn(),
      sendMessage: vi.fn(),
      toast: vi.fn(),
    };
    await handleGeneratedAction(
      { type: "OpenSession", params: { sessionId: "s1" }, humanFriendlyMessage: "", formState: {} } as never,
      acp,
    );
    expect(acp.openSession).toHaveBeenCalledWith("s1");
  });
});
```

Run:

```bash
npx vitest run tests/openui/library.spec.tsx tests/openui/actions.spec.ts
npm run typecheck
```

Expected: PASS.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 9: App Shell, Providers, and Router

**Files:**
- Create: `webui/src/app/main.tsx`
- Create: `webui/src/app/App.tsx`
- Create: `webui/src/app/router.tsx`
- Create: `webui/src/app/AppShell.tsx`
- Create: `webui/src/app/Providers.tsx`
- Create: `webui/src/app/OpenUITheme.tsx`
- Create: `webui/src/app/useBootstrap.ts`
- Create: `webui/src/app/views/NotFoundView.tsx`
- Create: `webui/src/styles/index.css`
- Create: `webui/tests/component/app-shell.spec.tsx`

**Interfaces:**
- Consumes: stores, i18n, react-router-dom, OpenUI `ThemeProvider`.
- Produces: `App`, `AppShell`, `AppProviders`, `useBootstrap`, `router`; stylesheet entry.

- [ ] **Step 1: Write the failing shell test**

Create `tests/component/app-shell.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { AppShell } from "../../src/app/AppShell";
import { useAuthStore } from "../../src/state/auth";
import { useConnectionStore } from "../../src/state/connection";

vi.mock("../../src/state/connection", () => ({
  useConnectionStore: () => ({
    state: "open",
    detail: "",
    lastEventAt: null,
    reconnects: 0,
    start: vi.fn(),
    stop: vi.fn(),
    restart: vi.fn(),
    statusText: () => "connection.open",
  }),
}));

describe("AppShell", () => {
  it("renders navigation and connection status", () => {
    useAuthStore.setState({
      connected: true,
      principal: { workspace_id: "ws", environment_id: "env", scopes: ["admin:*"], kind: "api_key" },
      workspace: "ws",
      environment: "env",
      scopes: ["admin:*"],
    });
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/"]}>
          <AppShell />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByRole("navigation")).toBeInTheDocument();
    expect(screen.getByText("总览")).toBeInTheDocument();
    expect(screen.getByText("实时已连接")).toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/app-shell.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/Providers'".

- [ ] **Step 3: Implement providers and i18n context**

Create `src/app/Providers.tsx`:

```tsx
import { useEffect, type ReactNode } from "react";
import { I18nProvider, useI18nText } from "../i18n/context";
import { useUiStore } from "../state/ui";

export const useI18nValue = useI18nText;

export function AppProviders({ children }: { children: ReactNode }) {
  const locale = useUiStore((state) => state.locale);
  const setLocale = useUiStore((state) => state.setLocale);
  const resolved = useUiStore((state) => state.resolvedTheme());

  useEffect(() => {
    document.documentElement.dataset.theme = resolved;
  }, [resolved]);

  return (
    <I18nProvider locale={locale} setLocale={setLocale}>
      {children}
    </I18nProvider>
  );
}
```

Create `src/app/OpenUITheme.tsx`:

```tsx
import { ThemeProvider, createTheme } from "@openuidev/react-ui";
import { useMemo, type ReactNode } from "react";
import { useUiStore } from "../state/ui";

const theme = createTheme({
  interactiveAccentDefault: "#2563eb",
});

export function OpenUITheme({ children }: { children: ReactNode }) {
  const preference = useUiStore((state) => state.theme);
  const resolved = useUiStore((state) => state.resolvedTheme());
  const mode = useMemo<"light" | "dark">(
    () => (preference === "system" ? resolved : preference),
    [preference, resolved],
  );
  return (
    <ThemeProvider mode={mode} lightTheme={theme} darkTheme={theme}>
      {children}
    </ThemeProvider>
  );
}
```

`OpenUITheme` is imported only by the lazy `SessionView` and by component tests, so `@openuidev/react-ui` stays out of the initial bundle.

Create `src/app/useBootstrap.ts`:

```ts
import { useEffect } from "react";
import { setUnauthorizedHandler } from "../core/api";
import { useAgentsStore } from "../state/agents";
import { useApprovalsStore } from "../state/approvals";
import { useAuthStore } from "../state/auth";
import { useConnectionStore } from "../state/connection";
import { useEscalationsStore } from "../state/escalations";

export function useBootstrap(): void {
  const connected = useAuthStore((state) => state.connected);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      useConnectionStore.getState().stop();
      useAuthStore.getState().handleUnauthorized();
    });
    void useAuthStore.getState().restore();
    return () => setUnauthorizedHandler(null);
  }, []);

  useEffect(() => {
    if (!connected) {
      useConnectionStore.getState().stop();
      return;
    }
    useConnectionStore.getState().start();
    void useApprovalsStore.getState().load("pending");
    void useEscalationsStore.getState().load("open");
    void useAgentsStore.getState().load();
  }, [connected]);
}
```

- [ ] **Step 4: Implement the app shell**

Create `src/app/AppShell.tsx`:

```tsx
import { NavLink, Outlet } from "react-router-dom";
import { useI18nValue } from "./Providers";
import { useApprovalsStore } from "../state/approvals";
import { useAuthStore } from "../state/auth";
import { useConnectionStore } from "../state/connection";
import { useEscalationsStore } from "../state/escalations";
import { useUiStore } from "../state/ui";

const linkClass = ({ isActive }: { isActive: boolean }) => (isActive ? "acp-nav-item active" : "acp-nav-item");

export function AppShell() {
  const { t } = useI18nValue();
  const auth = useAuthStore();
  const connection = useConnectionStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const pendingApprovals = approvals.items.filter((item) => item.status === "pending").length;
  const openEscalations = escalations.openCount();

  return (
    <div className={`acp-shell${ui.sidebarOpen ? " sidebar-open" : ""}`}>
      <a className="acp-skip" href="#acp-main">Skip to content</a>
      <aside className="acp-sidebar" aria-label="Main navigation">
        <div className="acp-brand">
          <span className="acp-brand-mark">A</span>
          <div>
            <strong>ACP Prod</strong>
            <small>WebUI</small>
          </div>
        </div>
        <nav className="acp-nav">
          <NavLink to="/" end className={linkClass} data-testid="nav-overview">{t("nav.overview")}</NavLink>
          <NavLink to="/sessions" className={linkClass} data-testid="nav-sessions">{t("nav.sessions")}</NavLink>
          <NavLink to="/inbox/approvals" className={linkClass} data-testid="nav-approvals">
            {t("nav.approvals")} {pendingApprovals > 0 ? <span className="acp-badge">{pendingApprovals}</span> : null}
          </NavLink>
          <NavLink to="/inbox/escalations" className={linkClass} data-testid="nav-escalations">
            {t("nav.escalations")} {openEscalations > 0 ? <span className="acp-badge">{openEscalations}</span> : null}
          </NavLink>
          <div className="acp-nav-sep" />
          <NavLink to="/agents" className={linkClass} data-testid="nav-agents">{t("nav.agents")}</NavLink>
          <NavLink to="/events" className={linkClass} data-testid="nav-events">{t("nav.events")}</NavLink>
          <NavLink to="/settings" className={linkClass} data-testid="nav-settings">{t("nav.settings")}</NavLink>
        </nav>
        <div className="acp-sidebar-foot">
          <span className="acp-mono">{auth.workspace}/{auth.environment}</span>
        </div>
      </aside>
      <button className="acp-backdrop" type="button" aria-label="Close navigation" onClick={() => ui.toggleSidebar(false)} />
      <div className="acp-main">
        <header className="acp-topbar">
          <button className="acp-icon-btn" type="button" aria-label="Open navigation" onClick={() => ui.toggleSidebar()}>☰</button>
          <span className="acp-connection" data-state={connection.state}>{t(connection.statusText())}</span>
          <span className="acp-mono">{auth.workspace}/{auth.environment}</span>
          <button className="acp-button" type="button" onClick={() => auth.logout()}>{t("common.logout")}</button>
        </header>
        <main id="acp-main" className="acp-content">
          <Outlet />
        </main>
      </div>
      <div className="acp-toasts" aria-live="polite">
        {ui.toasts.map((toast) => (
          <div key={toast.id} className="acp-toast" data-tone={toast.tone}>
            <strong>{toast.message}</strong>
            {toast.detail ? <p>{toast.detail}</p> : null}
            <button type="button" aria-label="Dismiss" onClick={() => ui.dismiss(toast.id)}>×</button>
          </div>
        ))}
      </div>
    </div>
  );
}
```

- [ ] **Step 5: Implement routing**

Create `src/app/router.tsx`:

```tsx
import { Navigate, createBrowserRouter, useLocation } from "react-router-dom";
import { AppShell } from "./AppShell";
import { useAuthStore } from "../state/auth";
import { NotFoundView } from "./views/NotFoundView";

function RequireAuth({ children }: { children: React.ReactNode }) {
  const connected = useAuthStore((state) => state.connected);
  const location = useLocation();
  if (!connected) {
    return <Navigate to="/connect" replace state={{ next: location.pathname }} />;
  }
  return <>{children}</>;
}

export const routes = [
  { path: "/connect", element: <Navigate to="/" replace /> },
  {
    path: "/",
    element: (
      <RequireAuth>
        <AppShell />
      </RequireAuth>
    ),
    children: [
      { index: true, element: <div /> },
      { path: "*", element: <NotFoundView /> },
    ],
  },
];

export const router = createBrowserRouter(routes);
```

The index/home element and other routes are added in later tasks. At this task, `/` renders an empty main; the shell test only checks navigation.

Create `src/app/views/NotFoundView.tsx`:

```tsx
import { Link } from "react-router-dom";
import { useI18nValue } from "../Providers";

export function NotFoundView() {
  const { t } = useI18nValue();
  return (
    <section className="acp-page">
      <h1>404</h1>
      <p>{t("common.notFound")}</p>
      <Link to="/">{t("common.backOverview")}</Link>
    </section>
  );
}
```

- [ ] **Step 6: Implement the entry and styles**

Create `src/app/App.tsx`:

```tsx
import { RouterProvider } from "react-router-dom";
import { AppProviders } from "./Providers";
import { router } from "./router";
import { useBootstrap } from "./useBootstrap";

export function App() {
  useBootstrap();
  return (
    <AppProviders>
      <RouterProvider router={router} />
    </AppProviders>
  );
}
```

Create `src/app/main.tsx`:

```tsx
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import "../styles/index.css";

const root = document.getElementById("root");
if (!root) throw new Error("Missing #root");
createRoot(root).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
```

Create `src/styles/index.css`:

```css
@layer app-base, openui, app-components;

@import "@openuidev/react-ui/layered/styles/index.css";

@layer app-base {
  * {
    box-sizing: border-box;
  }

  html,
  body,
  #root {
    height: 100%;
    margin: 0;
  }

  body {
    font-family: ui-sans-serif, system-ui, -apple-system, "Segoe UI", sans-serif;
    background: var(--openui-background, #f8fafc);
    color: var(--openui-text-neutral-primary, #0f172a);
  }
}

@layer app-components {
  .acp-shell {
    display: grid;
    grid-template-columns: 260px minmax(0, 1fr);
    min-height: 100%;
  }

  .acp-sidebar {
    border-right: 1px solid #e2e8f0;
    padding: 16px;
    display: flex;
    flex-direction: column;
    gap: 16px;
  }

  .acp-brand {
    display: flex;
    align-items: center;
    gap: 10px;
  }

  .acp-brand-mark {
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    border-radius: 8px;
    background: #2563eb;
    color: white;
    font-weight: 700;
  }

  .acp-nav {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .acp-nav-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 8px 10px;
    border-radius: 6px;
    color: inherit;
    text-decoration: none;
  }

  .acp-nav-item.active {
    background: #dbeafe;
    font-weight: 600;
  }

  .acp-badge {
    background: #e11d48;
    color: white;
    border-radius: 999px;
    padding: 0 6px;
    font-size: 12px;
  }

  .acp-nav-sep {
    height: 1px;
    background: #e2e8f0;
    margin: 8px 0;
  }

  .acp-sidebar-foot {
    margin-top: auto;
    font-size: 12px;
    color: #64748b;
  }

  .acp-main {
    min-width: 0;
    display: flex;
    flex-direction: column;
  }

  .acp-topbar {
    display: flex;
    align-items: center;
    gap: 12px;
    padding: 10px 16px;
    border-bottom: 1px solid #e2e8f0;
  }

  .acp-content {
    flex: 1;
    min-height: 0;
    padding: 16px;
  }

  .acp-connection[data-state="open"] {
    color: #047857;
  }

  .acp-connection[data-state="stale"],
  .acp-connection[data-state="reconnecting"] {
    color: #b45309;
  }

  .acp-connection[data-state="auth_error"] {
    color: #b91c1c;
  }

  .acp-button,
  .acp-icon-btn {
    border: 1px solid #cbd5e1;
    background: white;
    border-radius: 6px;
    padding: 6px 10px;
    cursor: pointer;
  }

  .acp-mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 12px;
  }

  .acp-toasts {
    position: fixed;
    right: 16px;
    bottom: 16px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .acp-toast {
    background: white;
    border: 1px solid #cbd5e1;
    border-left: 4px solid #2563eb;
    border-radius: 6px;
    padding: 10px 12px;
    min-width: 240px;
    box-shadow: 0 8px 24px rgba(15, 23, 42, 0.12);
  }

  .acp-toast[data-tone="danger"] {
    border-left-color: #dc2626;
  }

  .acp-toast[data-tone="success"] {
    border-left-color: #059669;
  }

  .acp-toast[data-tone="warning"] {
    border-left-color: #d97706;
  }

  .acp-skip {
    position: absolute;
    left: -999px;
  }

  .acp-skip:focus {
    left: 8px;
    top: 8px;
    z-index: 10;
    background: white;
    padding: 8px;
  }

  .acp-backdrop {
    display: none;
  }

  .acp-genui-card {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .acp-genui-meta {
    font-size: 12px;
    color: #64748b;
    margin-left: 8px;
  }

  .acp-genui-tag {
    font-size: 12px;
    background: #f1f5f9;
    border-radius: 999px;
    padding: 2px 8px;
    width: fit-content;
  }

  .acp-genui-actions {
    display: flex;
    gap: 8px;
  }

  .acp-genui-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 6px;
  }

  .acp-genui-plan,
  .acp-genui-events {
    margin: 0;
    padding-left: 18px;
  }

  .acp-fallback-note {
    color: #b45309;
    font-size: 12px;
  }

  @media (max-width: 900px) {
    .acp-shell {
      grid-template-columns: 1fr;
    }

    .acp-sidebar {
      position: fixed;
      inset: 0 auto 0 0;
      width: 280px;
      background: white;
      transform: translateX(-100%);
      transition: transform 160ms ease;
      z-index: 5;
    }

    .sidebar-open .acp-sidebar {
      transform: translateX(0);
    }

    .sidebar-open .acp-backdrop {
      display: block;
      position: fixed;
      inset: 0;
      background: rgba(15, 23, 42, 0.35);
      z-index: 4;
    }
  }
}
```

- [ ] **Step 7: Run the shell test and React build**

```bash
npx vitest run tests/component/app-shell.spec.tsx
npm run typecheck
npx vite build --config vite.react.config.ts
```

Expected: PASS. The build emits `dist-react`.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 10: Connect View

**Files:**
- Create: `webui/src/app/views/ConnectView.tsx`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/connect.spec.tsx`

**Interfaces:**
- Consumes: `useAuthStore`, `useI18nValue`, `useUiStore`.
- Produces: `/connect` route; successful connect navigates to `/`.

- [ ] **Step 1: Write the failing connect test**

Create `tests/component/connect.spec.tsx`:

```tsx
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { ConnectView } from "../../src/app/views/ConnectView";
import { useAuthStore } from "../../src/state/auth";

const principal = {
  workspace_id: "ws",
  environment_id: "env",
  scopes: ["sessions:read"],
  kind: "api_key",
};

describe("ConnectView", () => {
  beforeEach(() => {
    useAuthStore.getState().logout();
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(principal), {
          status: 200,
          headers: { "content-type": "application/json" },
        }),
      ),
    );
  });

  it("connects with a token and shows identity", async () => {
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/connect"]}>
          <ConnectView />
        </MemoryRouter>
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("Bearer token"), "tok");
    await userEvent.click(screen.getByRole("button", { name: "连接" }));
    await waitFor(() => expect(useAuthStore.getState().connected).toBe(true));
    expect(useAuthStore.getState().workspace).toBe("ws");
  });

  it("shows a 401 error without connecting", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ title: "unauthorized", status: 401, code: "unauthorized" }), {
          status: 401,
          headers: { "content-type": "application/json" },
        }),
      ),
    );
    render(
      <AppProviders>
        <MemoryRouter initialEntries={["/connect"]}>
          <ConnectView />
        </MemoryRouter>
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("Bearer token"), "bad");
    await userEvent.click(screen.getByRole("button", { name: "连接" }));
    await waitFor(() => expect(useAuthStore.getState().phase).toBe("reauth"));
    expect(screen.getByRole("alert")).toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/connect.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/views/ConnectView'".

- [ ] **Step 3: Implement the Connect view**

Create `src/app/views/ConnectView.tsx`:

```tsx
import { useState } from "react";
import { Navigate, useLocation } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { useAuthStore } from "../../state/auth";
import { useUiStore } from "../../state/ui";

export function ConnectView() {
  const { t, locale, setLocale } = useI18nValue();
  const auth = useAuthStore();
  const ui = useUiStore();
  const location = useLocation();
  const [baseUrl, setBaseUrl] = useState(auth.baseUrl || globalThis.location?.origin || "");
  const [token, setToken] = useState("");
  const [remember, setRemember] = useState(auth.remember);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const next = (location.state as { next?: string } | null)?.next ?? "/";

  if (auth.connected) return <Navigate to={next} replace />;

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await auth.connect({ baseUrl, token, remember });
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <main className="acp-connect">
      <form className="acp-connect-card" onSubmit={submit}>
        <h1>{t("connect.title")}</h1>
        <label>
          <span>{t("connect.baseUrl")}</span>
          <input value={baseUrl} onChange={(event) => setBaseUrl(event.target.value)} placeholder="http://127.0.0.1:8080" />
        </label>
        <label>
          <span>{t("connect.token")}</span>
          <input
            data-testid="token"
            aria-label={t("connect.token")}
            type="password"
            value={token}
            onChange={(event) => setToken(event.target.value)}
            autoComplete="off"
          />
        </label>
        <label className="acp-check">
          <input type="checkbox" checked={remember} onChange={(event) => setRemember(event.target.checked)} />
          <span>{t("connect.remember")}</span>
        </label>
        <div className="acp-connect-actions">
          <button className="acp-button primary" type="submit" data-testid="connect-submit" disabled={busy}>
            {busy ? t("connect.connecting") : t("connect.submit")}
          </button>
          <select value={locale} onChange={(event) => setLocale(event.target.value as "zh-CN" | "en-US")} aria-label={t("common.language")}>
            <option value="zh-CN">中文</option>
            <option value="en-US">English</option>
          </select>
          <button className="acp-button" type="button" onClick={() => ui.setTheme(ui.theme === "dark" ? "light" : "dark")}>
            {t("common.theme")}
          </button>
        </div>
        {error || auth.error ? (
          <div className="acp-error" role="alert">
            <strong>{auth.error?.title ?? t("error.network")}</strong>
            {auth.error?.detail ? <p>{auth.error.detail}</p> : null}
            {auth.error?.requestId ? <p className="acp-mono">request_id {auth.error.requestId}</p> : null}
            {auth.error?.code === "network_error" ? <p>{t("connect.networkHint")}</p> : null}
          </div>
        ) : null}
        {auth.connected ? (
          <dl className="acp-identity">
            <dt>{t("connect.workspace")}</dt>
            <dd>{auth.workspace}</dd>
            <dt>{t("connect.environment")}</dt>
            <dd>{auth.environment}</dd>
            <dt>{t("connect.scopes")}</dt>
            <dd>{auth.scopes.join(", ")}</dd>
          </dl>
        ) : null}
      </form>
    </main>
  );
}
```

Add styles to `src/styles/index.css` inside `@layer app-components`:

```css
.acp-connect {
  min-height: 100%;
  display: grid;
  place-items: center;
  padding: 24px;
}

.acp-connect-card {
  width: min(440px, 100%);
  display: flex;
  flex-direction: column;
  gap: 12px;
  background: white;
  padding: 24px;
  border: 1px solid #e2e8f0;
  border-radius: 12px;
}

.acp-connect-card label {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.acp-connect-card input,
.acp-connect-card select {
  padding: 8px 10px;
  border: 1px solid #cbd5e1;
  border-radius: 6px;
}

.acp-check {
  flex-direction: row !important;
  align-items: center;
  gap: 8px !important;
}

.acp-connect-actions {
  display: flex;
  gap: 8px;
}

.acp-button.primary {
  background: #2563eb;
  border-color: #2563eb;
  color: white;
}

.acp-error {
  border: 1px solid #fecaca;
  background: #fef2f2;
  color: #991b1b;
  border-radius: 6px;
  padding: 10px;
}

.acp-identity {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 12px;
  font-size: 13px;
}
```

- [ ] **Step 4: Add the route**

Modify `src/app/router.tsx`:

```tsx
import { ConnectView } from "./views/ConnectView";

export const routes = [
  { path: "/connect", element: <ConnectView /> },
  {
    path: "/",
    element: (
      <RequireAuth>
        <AppShell />
      </RequireAuth>
    ),
    children: [
      { index: true, element: <div /> },
      { path: "*", element: <NotFoundView /> },
    ],
  },
];
```

- [ ] **Step 5: Run the test**

```bash
npx vitest run tests/component/connect.spec.tsx
npm run typecheck
```

Expected: PASS.

- [ ] **Step 6: Commit checkpoint**

Only if authorized.

---

### Task 11: Home Overview

**Files:**
- Create: `webui/src/app/views/HomeView.tsx`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/home.spec.tsx`

**Interfaces:**
- Consumes: `useSessionsStore`, `useApprovalsStore`, `useEscalationsStore`, `useConnectionStore`, `useI18nValue`.
- Produces: index route with four attention cards and a recent-session list.

- [ ] **Step 1: Write the failing home test**

Create `tests/component/home.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { HomeView } from "../../src/app/views/HomeView";
import { useApprovalsStore } from "../../src/state/approvals";
import { useEscalationsStore } from "../../src/state/escalations";
import { useSessionsStore } from "../../src/state/sessions";

vi.mock("../../src/state/connection", () => ({
  useConnectionStore: () => ({
    state: "open",
    statusText: () => "connection.open",
    lastEventAt: null,
    reconnects: 0,
  }),
}));

describe("HomeView", () => {
  it("shows attention counts and recent sessions", () => {
    useSessionsStore.setState({
      items: [
        { id: "s1", agent_id: "a1", name: "Session one", status: "waiting" },
      ],
      loading: false,
      loaded: true,
    });
    useApprovalsStore.setState({
      items: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending" }],
    });
    useEscalationsStore.setState({
      items: [{ id: "e1", session_id: "s1", kind: "ask", status: "open" }],
    });
    render(
      <AppProviders>
        <MemoryRouter>
          <HomeView />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByText("等待中的会话")).toBeInTheDocument();
    expect(screen.getByText("Session one")).toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/home.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/views/HomeView'".

- [ ] **Step 3: Implement the Home view**

Create `src/app/views/HomeView.tsx`:

```tsx
import { useEffect } from "react";
import { Link } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { useApprovalsStore } from "../../state/approvals";
import { useConnectionStore } from "../../state/connection";
import { useEscalationsStore } from "../../state/escalations";
import { useSessionsStore } from "../../state/sessions";

export function HomeView() {
  const { t } = useI18nValue();
  const sessions = useSessionsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const connection = useConnectionStore();

  useEffect(() => {
    if (!sessions.loaded && !sessions.loading) void sessions.load(true);
    if (!approvals.loaded && !approvals.loading) void approvals.load("pending");
    if (!escalations.loaded && !escalations.loading) void escalations.load("open");
  }, [approvals, escalations, sessions]);

  const waiting = sessions.items.filter((session) => session.status === "waiting").length;
  const pendingApprovals = approvals.items.filter((item) => item.status === "pending").length;
  const openEscalations = escalations.openCount();

  return (
    <section className="acp-page">
      <h1>{t("home.title")}</h1>
      <div className="acp-attention">
        <Link className="acp-card" to="/sessions">
          <span>{t("home.waiting")}</span>
          <strong>{waiting}</strong>
        </Link>
        <Link className="acp-card" to="/inbox/approvals">
          <span>{t("home.approvals")}</span>
          <strong>{pendingApprovals}</strong>
        </Link>
        <Link className="acp-card" to="/inbox/escalations">
          <span>{t("home.escalations")}</span>
          <strong>{openEscalations}</strong>
        </Link>
        <div className="acp-card">
          <span>{t("home.health")}</span>
          <strong>{t(connection.statusText())}</strong>
        </div>
      </div>
      <h2>{t("home.recent")}</h2>
      <ul className="acp-session-list">
        {sessions.items.slice(0, 10).map((session) => (
          <li key={session.id}>
            <Link to={`/sessions/${session.id}`}>
              <strong>{session.name || session.key || session.id}</strong>
              <span className="acp-mono">{session.status}</span>
            </Link>
          </li>
        ))}
      </ul>
      {sessions.items.length === 0 ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
```

Add styles:

```css
.acp-page h1 {
  margin-top: 0;
}

.acp-attention {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
}

.acp-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 14px;
  background: white;
  border: 1px solid #e2e8f0;
  border-radius: 10px;
  color: inherit;
  text-decoration: none;
}

.acp-card strong {
  font-size: 24px;
}

.acp-session-list {
  list-style: none;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.acp-session-list a {
  display: flex;
  justify-content: space-between;
  padding: 10px 12px;
  background: white;
  border: 1px solid #e2e8f0;
  border-radius: 8px;
  color: inherit;
  text-decoration: none;
}

@media (max-width: 900px) {
  .acp-attention {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
```

- [ ] **Step 4: Add the index route**

Modify `src/app/router.tsx`:

```tsx
import { HomeView } from "./views/HomeView";

children: [
  { index: true, element: <HomeView /> },
  { path: "*", element: <NotFoundView /> },
],
```

- [ ] **Step 5: Run the test**

```bash
npx vitest run tests/component/home.spec.tsx
npm run typecheck
```

Expected: PASS.

- [ ] **Step 6: Commit checkpoint**

Only if authorized.

---

### Task 12: Session Sidebar and Create Dialog

**Files:**
- Create: `webui/src/app/features/sessions/SessionList.tsx`
- Create: `webui/src/app/features/sessions/NewSessionDialog.tsx`
- Create: `webui/src/app/views/SessionsView.tsx`
- Modify: `webui/src/app/AppShell.tsx`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/session-list.spec.tsx`

**Interfaces:**
- Consumes: `useSessionsStore`, `useAgentsStore`, `useI18nValue`.
- Produces: sidebar session list with status/wait badges and a create dialog; `/sessions` route.

- [ ] **Step 1: Write the failing list test**

Create `tests/component/session-list.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { AppProviders } from "../../src/app/Providers";
import { SessionList } from "../../src/app/features/sessions/SessionList";
import { useAgentsStore } from "../../src/state/agents";
import { useSessionsStore } from "../../src/state/sessions";

vi.mock("../../src/state/auth", () => ({
  useAuthStore: () => ({
    connected: true,
    can: () => true,
    client: () => ({
      listSessions: vi.fn().mockResolvedValue({ data: [], has_more: false }),
      listAgents: vi.fn().mockResolvedValue({ data: [] }),
    }),
  }),
}));

describe("SessionList", () => {
  it("renders sessions and opens the create dialog", async () => {
    useSessionsStore.setState({
      items: [{ id: "s1", agent_id: "a1", name: "Alpha", status: "waiting", wait_reason: "permission" }],
      loaded: true,
      loading: false,
    });
    useAgentsStore.setState({ items: [], loaded: true, loading: false });
    render(
      <AppProviders>
        <MemoryRouter>
          <SessionList />
        </MemoryRouter>
      </AppProviders>,
    );
    expect(screen.getByText("Alpha")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "新建会话" }));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/session-list.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/features/sessions/SessionList'".

- [ ] **Step 3: Implement the create dialog**

Create `src/app/features/sessions/NewSessionDialog.tsx`:

```tsx
import { useEffect, useState } from "react";
import { useI18nValue } from "../../Providers";
import { useAgentsStore } from "../../../state/agents";
import { useSessionsStore } from "../../../state/sessions";
import { useUiStore } from "../../../state/ui";

export function NewSessionDialog({ onClose }: { onClose: () => void }) {
  const { t } = useI18nValue();
  const agents = useAgentsStore();
  const sessions = useSessionsStore();
  const ui = useUiStore();
  const [agent, setAgent] = useState(agents.items[0]?.key ?? "");
  const [name, setName] = useState("");
  const [workdir, setWorkdir] = useState("");
  const [permission, setPermission] = useState("approve-reads");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!agent && agents.items[0]) setAgent(agents.items[0].key);
  }, [agent, agents.items]);

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError(null);
    try {
      await sessions.create({
        agent,
        name: name || undefined,
        workdir: workdir || undefined,
        permission_policy: permission,
      });
      ui.toast(t("session.create.submit"), "success");
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="acp-dialog-backdrop" role="presentation" onClick={onClose}>
      <form
        className="acp-dialog"
        role="dialog"
        aria-modal="true"
        aria-label={t("session.create.title")}
        onClick={(event) => event.stopPropagation()}
        onSubmit={submit}
      >
        <h2>{t("session.create.title")}</h2>
        <label>
          <span>{t("session.create.agent")}</span>
          <select data-testid="agent-select" value={agent} onChange={(event) => setAgent(event.target.value)}>
            {agents.items.map((item) => (
              <option key={item.id} value={item.key}>{item.name || item.key}</option>
            ))}
          </select>
        </label>
        <label>
          <span>{t("session.create.name")}</span>
          <input data-testid="session-name" value={name} onChange={(event) => setName(event.target.value)} />
        </label>
        <label>
          <span>{t("session.create.workdir")}</span>
          <input value={workdir} onChange={(event) => setWorkdir(event.target.value)} />
        </label>
        <label>
          <span>{t("session.create.permission")}</span>
          <select value={permission} onChange={(event) => setPermission(event.target.value)}>
            <option value="approve-all">approve-all</option>
            <option value="approve-reads">approve-reads</option>
            <option value="deny-all">deny-all</option>
          </select>
        </label>
        {error ? <p role="alert">{error}</p> : null}
        <div className="acp-dialog-actions">
          <button className="acp-button" type="button" onClick={onClose}>{t("common.cancel")}</button>
          <button className="acp-button primary" type="submit" data-testid="create-submit" disabled={busy || !agent}>
            {t("session.create.submit")}
          </button>
        </div>
      </form>
    </div>
  );
}
```

- [ ] **Step 4: Implement the session list**

Create `src/app/features/sessions/SessionList.tsx`:

```tsx
import { useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useI18nValue } from "../../Providers";
import { useAgentsStore } from "../../../state/agents";
import { useSessionsStore } from "../../../state/sessions";
import { useUiStore } from "../../../state/ui";
import { NewSessionDialog } from "./NewSessionDialog";

export function SessionList() {
  const { t } = useI18nValue();
  const sessions = useSessionsStore();
  const agents = useAgentsStore();
  const ui = useUiStore();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");

  useEffect(() => {
    if (!sessions.loaded && !sessions.loading) void sessions.load(true);
  }, [sessions]);

  useEffect(() => {
    void useAgentsStore.getState().load();
  }, []);

  function setStatus(status: string) {
    sessions.setFilter({ status });
    void useSessionsStore.getState().load(true);
  }

  function setAgent(agentId: string) {
    sessions.setFilter({ agent_id: agentId });
    void useSessionsStore.getState().load(true);
  }

  const visible = sessions.items.filter((session) => {
    const haystack = `${session.name ?? ""} ${session.key ?? ""} ${session.id}`.toLowerCase();
    return haystack.includes(query.toLowerCase());
  });

  return (
    <section className="acp-session-sidebar">
      <div className="acp-session-sidebar-head">
        <h2>{t("nav.sessions")}</h2>
        <button className="acp-button" type="button" data-testid="create-session" onClick={() => setOpen(true)}>{t("session.new")}</button>
      </div>
      <input
        className="acp-session-search"
        value={query}
        onChange={(event) => setQuery(event.target.value)}
        placeholder={t("nav.sessions")}
        aria-label={t("nav.sessions")}
      />
      <div className="acp-session-filters">
        <select
          aria-label={t("session.filterStatus")}
          value={sessions.filter.status}
          onChange={(event) => setStatus(event.target.value)}
        >
          <option value="">all</option>
          <option value="idle">idle</option>
          <option value="running">running</option>
          <option value="waiting">waiting</option>
          <option value="suspended">suspended</option>
          <option value="failed">failed</option>
          <option value="closed">closed</option>
        </select>
        <select
          aria-label={t("session.filterAgent")}
          value={sessions.filter.agent_id}
          onChange={(event) => setAgent(event.target.value)}
        >
          <option value="">all</option>
          {agents.items.map((agent) => (
            <option key={agent.id} value={agent.id}>{agent.name || agent.key}</option>
          ))}
        </select>
      </div>
      <ul className="acp-session-list">
        {visible.map((session) => (
          <li key={session.id}>
            <Link to={`/sessions/${session.id}`} onClick={() => ui.toggleSidebar(false)}>
              <span>
                <strong>{session.name || session.key || session.id}</strong>
                <span className="acp-mono">{session.status}{session.wait_reason ? ` · ${session.wait_reason}` : ""}</span>
              </span>
            </Link>
          </li>
        ))}
      </ul>
      {visible.length === 0 && !sessions.loading ? <p>{t("common.empty")}</p> : null}
      {sessions.hasMore ? (
        <button className="acp-button" type="button" onClick={() => void sessions.loadMore()}>
          {t("common.loadMore")}
        </button>
      ) : null}
      {sessions.error ? <p role="alert">{sessions.error.title}</p> : null}
      {open ? <NewSessionDialog onClose={() => setOpen(false)} /> : null}
    </section>
  );
}
```

- [ ] **Step 5: Wire into the shell and add the sessions route**

Modify `src/app/AppShell.tsx` after the nav:

```tsx
<div className="acp-nav-sep" />
<SessionList />
```

Import:

```tsx
import { SessionList } from "./features/sessions/SessionList";
```

Modify `src/app/router.tsx`:

```tsx
import { SessionsView } from "./views/SessionsView";

children: [
  { index: true, element: <HomeView /> },
  { path: "sessions", element: <SessionsView /> },
  { path: "*", element: <NotFoundView /> },
],
```

Create `src/app/views/SessionsView.tsx`:

```tsx
import { useI18nValue } from "../Providers";
import { SessionList } from "../features/sessions/SessionList";

export function SessionsView() {
  const { t } = useI18nValue();
  return (
    <section className="acp-page">
      <h1>{t("nav.sessions")}</h1>
      <SessionList />
    </section>
  );
}
```

Add styles:

```css
.acp-session-sidebar {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
  overflow: auto;
}

.acp-session-sidebar-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.acp-session-search {
  padding: 6px 8px;
  border: 1px solid #cbd5e1;
  border-radius: 6px;
}

.acp-session-filters {
  display: flex;
  gap: 6px;
}

.acp-session-filters select {
  flex: 1;
  min-width: 0;
  padding: 4px 6px;
  border: 1px solid #cbd5e1;
  border-radius: 6px;
}

.acp-dialog-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(15, 23, 42, 0.35);
  display: grid;
  place-items: center;
  z-index: 20;
}

.acp-dialog {
  width: min(440px, calc(100% - 32px));
  background: white;
  border-radius: 10px;
  padding: 20px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.acp-dialog label {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.acp-dialog input,
.acp-dialog select {
  padding: 8px 10px;
  border: 1px solid #cbd5e1;
  border-radius: 6px;
}

.acp-dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
```

- [ ] **Step 6: Run the test**

```bash
npx vitest run tests/component/session-list.spec.tsx
npm run typecheck
```

Expected: PASS.

- [ ] **Step 7: Commit checkpoint**

Only if authorized.

### Task 13: Session Chat, Composer, and Native Turn Rendering

**Files:**
- Create: `webui/src/app/features/chat/useSessionData.ts`
- Create: `webui/src/app/features/chat/Composer.tsx`
- Create: `webui/src/app/features/chat/TurnBlock.tsx`
- Create: `webui/src/app/features/chat/TurnList.tsx`
- Create: `webui/src/app/features/chat/ConfirmDialog.tsx`
- Create: `webui/src/app/views/SessionView.tsx`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/composer.spec.tsx`
- Create: `webui/tests/component/turn-block.spec.tsx`
- Create: `webui/tests/helpers/providers.tsx`

**Interfaces:**
- Consumes: stores, i18n, `stripOpenUIPrompt`, `wrapOpenUIPrompt`, `buildOpenUIInstructions`, `buildOpenUIReminder`, `shouldInjectFullPrompt`, `markFullPromptInjected`, `openUIStateKey`, `acpLibrary`, `MarkDownRenderer`.
- Produces: `/sessions/:id` workbench; `Composer` with IME-safe Enter/Shift+Enter, 32k limit, generative toggle; `TurnBlock` with Markdown/降级/错误/usage.

- [ ] **Step 1: Write the failing composer test**

Create `tests/component/composer.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { AppProviders } from "../../src/app/Providers";
import { Composer } from "../../src/app/features/chat/Composer";

function setup(onSend = vi.fn()) {
  render(
    <AppProviders>
      <Composer sessionId="s1" disabled={false} running={false} onSend={onSend} onCancel={vi.fn()} />
    </AppProviders>,
  );
  return { onSend };
}

describe("Composer", () => {
  it("sends on Enter", () => {
    const { onSend } = setup();
    const textarea = screen.getByRole("textbox");
    fireEvent.change(textarea, { target: { value: "hello" } });
    fireEvent.keyDown(textarea, { key: "Enter", code: "Enter" });
    expect(onSend).toHaveBeenCalledWith(expect.stringContaining("hello"), expect.any(Boolean), expect.any(String));
  });

  it("inserts a newline on Shift+Enter", () => {
    setup();
    const textarea = screen.getByRole("textbox") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "hello" } });
    fireEvent.keyDown(textarea, { key: "Enter", code: "Enter", shiftKey: true });
    expect(textarea.value).toContain("\n");
  });

  it("does not send while composing", () => {
    const { onSend } = setup();
    const textarea = screen.getByRole("textbox");
    fireEvent.change(textarea, { target: { value: "ni" } });
    fireEvent.keyDown(textarea, { key: "Enter", code: "Enter", isComposing: true } as never);
    expect(onSend).not.toHaveBeenCalled();
  });

  it("enforces the 32000 character limit", () => {
    setup();
    const textarea = screen.getByRole("textbox") as HTMLTextAreaElement;
    fireEvent.change(textarea, { target: { value: "x".repeat(33000) } });
    expect(textarea.value.length).toBe(32000);
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/composer.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/features/chat/Composer'".

- [ ] **Step 3: Implement the composer**

Create `src/app/features/chat/Composer.tsx`:

```tsx
import { useMemo, useRef, useState } from "react";
import { useI18nValue } from "../../Providers";
import { isApiError } from "../../../core/api";
import { newId } from "../../../core/id";
import { acpLibrary } from "../../../openui/acpLibrary";
import {
  buildOpenUIInstructions,
  buildOpenUIReminder,
  markFullPromptInjected,
  openUIStateKey,
  shouldInjectFullPrompt,
  wrapOpenUIPrompt,
} from "../../../openui/prompt";
import { useUiStore } from "../../../state/ui";

const LIMIT = 32000;

function loadGenerative(sessionId: string): boolean {
  try {
    return localStorage.getItem(openUIStateKey(sessionId)) !== "off";
  } catch {
    return true;
  }
}

export function Composer({
  sessionId,
  disabled,
  running,
  onSend,
  onCancel,
}: {
  sessionId: string;
  disabled: boolean;
  running: boolean;
  onSend: (text: string, generative: boolean, idempotencyKey: string) => Promise<void> | void;
  onCancel: () => void;
}) {
  const { t, locale } = useI18nValue();
  const ui = useUiStore();
  const [text, setText] = useState("");
  const [generative, setGenerative] = useState(() => loadGenerative(sessionId));
  const [sending, setSending] = useState(false);
  const idemRef = useRef<{ key: string; text: string } | null>(null);
  const fullPrompt = useMemo(() => buildOpenUIInstructions(acpLibrary, locale), [locale]);

  function toggleGenerative(next: boolean) {
    setGenerative(next);
    try {
      localStorage.setItem(openUIStateKey(sessionId), next ? "on" : "off");
    } catch {
      return;
    }
  }

  function payloadFor(value: string): { payload: string; full: boolean } {
    if (!generative) return { payload: value, full: false };
    if (shouldInjectFullPrompt(sessionId)) {
      return { payload: wrapOpenUIPrompt(fullPrompt, value), full: true };
    }
    return { payload: wrapOpenUIPrompt(buildOpenUIReminder(locale), value), full: false };
  }

  async function submit() {
    const value = text.trim();
    if (!value || disabled || sending) return;
    setSending(true);
    const built = payloadFor(value);
    const payload = built.payload;
    const idempotencyKey =
      idemRef.current && idemRef.current.text === payload ? idemRef.current.key : newId("idem");
    idemRef.current = { key: idempotencyKey, text: payload };
    try {
      await onSend(payload, generative, idempotencyKey);
      if (built.full) markFullPromptInjected(sessionId);
      idemRef.current = null;
      setText("");
    } catch (error) {
      if (isApiError(error) && error.code === "queue_full") {
        ui.toast(t("turn.queueFull", { seconds: error.problem.retry_after ?? 0 }), "danger");
      } else {
        ui.toast(error instanceof Error ? error.message : String(error), "danger");
      }
    } finally {
      setSending(false);
    }
  }

  function onKeyDown(event: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (event.nativeEvent.isComposing) return;
    if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      void submit();
      return;
    }
    if (event.key === "Enter" && event.shiftKey) {
      event.preventDefault();
      const start = event.currentTarget.selectionStart ?? text.length;
      const end = event.currentTarget.selectionEnd ?? start;
      const next = `${text.slice(0, start)}\n${text.slice(end)}`.slice(0, LIMIT);
      setText(next);
    }
  }

  return (
    <div className="acp-composer">
      <textarea
        value={text}
        onChange={(event) => setText(event.target.value.slice(0, LIMIT))}
        onKeyDown={onKeyDown}
        placeholder={t("turn.send")}
        aria-label={t("turn.send")}
        rows={3}
        disabled={disabled}
      />
      <div className="acp-composer-bar">
        <label className="acp-check">
          <input type="checkbox" checked={generative} onChange={(event) => toggleGenerative(event.target.checked)} />
          <span>{t("turn.generative")}</span>
        </label>
        <span className="acp-meta">{t("turn.generativeHint")}</span>
        <span className="acp-meta">{text.length}/{LIMIT}</span>
        {running ? (
          <button className="acp-button" type="button" onClick={onCancel}>{t("turn.cancel")}</button>
        ) : (
          <button className="acp-button primary" type="button" onClick={() => void submit()} disabled={disabled || sending || !text.trim()}>
            {t("turn.send")}
          </button>
        )}
      </div>
    </div>
  );
}
```

- [ ] **Step 4: Implement turn rendering**

Create `src/app/features/chat/TurnBlock.tsx`:

```tsx
import { MarkDownRenderer } from "@openuidev/react-ui";
import { useI18nValue } from "../../Providers";
import { stripOpenUIPrompt } from "../../../openui/prompt";
import { usageCost, usageText } from "../../../core/format";
import type { TurnView } from "../../../core/types";

export function TurnBlock({ turn }: { turn: TurnView }) {
  const { t, formatDate } = useI18nValue();
  const running = turn.status === "running" || turn.status === "queued" || turn.status === "sending";
  const userText = stripOpenUIPrompt(turn.inputText);

  return (
    <article className="acp-turn" data-status={turn.status}>
      <div className="acp-turn-user">
        <p>{userText}</p>
        {turn.queuedAt ? <time className="acp-meta">{formatDate(turn.queuedAt)}</time> : null}
      </div>
      <div className="acp-turn-assistant">
        {running ? <p className="acp-meta">{t("turn.running")}</p> : null}
        {!running && turn.output ? <MarkDownRenderer textMarkdown={turn.output} /> : null}
        {!running && !turn.output && !turn.error ? <p className="acp-meta">{t("turn.emptyOutput")}</p> : null}
        {turn.error ? (
          <p className="acp-error" role="alert">
            {typeof turn.error === "string" ? turn.error : turn.error.message || turn.error.code}
          </p>
        ) : null}
        {turn.thinking ? (
          <details>
            <summary>{t("turn.thinking")}</summary>
            <pre>{turn.thinking}</pre>
          </details>
        ) : null}
        {turn.tools.length > 0 ? (
          <ul className="acp-turn-tools">
            {turn.tools.map((tool) => (
              <li key={tool.id}>
                <strong>{tool.title}</strong>
                <span className="acp-meta">{tool.kind} · {tool.status}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {turn.plan.length > 0 ? (
          <ol className="acp-turn-plan">
            {turn.plan.map((step, index) => (
              <li key={`${step.text}-${index}`}>{step.text}</li>
            ))}
          </ol>
        ) : null}
        <div className="acp-turn-meta">
          <span>{t(`status.${turn.status}`)}</span>
          {turn.usage ? <span>{usageText(turn.usage)}</span> : null}
          {turn.usage ? <span>{usageCost(turn.usage)}</span> : null}
          {turn.stopReason ? <span>{turn.stopReason}</span> : null}
          {turn.source ? <span>{turn.source}</span> : null}
        </div>
      </div>
    </article>
  );
}
```

Create `src/app/features/chat/TurnList.tsx`:

```tsx
import { useEffect, useRef } from "react";
import { TurnBlock } from "./TurnBlock";
import type { TurnView } from "../../../core/types";

export function TurnList({ turns }: { turns: TurnView[] }) {
  const endRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    endRef.current?.scrollIntoView({ block: "end" });
  }, [turns.length]);

  return (
    <div className="acp-turn-list">
      {turns.map((turn) => (
        <TurnBlock key={turn.id} turn={turn} />
      ))}
      <div ref={endRef} />
    </div>
  );
}
```

- [ ] **Step 5: Implement session data loading and the view**

Create `src/app/features/chat/useSessionData.ts`:

```ts
import { useEffect } from "react";
import { useApprovalsStore } from "../../../state/approvals";
import { useAuthStore } from "../../../state/auth";
import { useEscalationsStore } from "../../../state/escalations";
import { useEventsStore } from "../../../state/events";
import { useSessionsStore } from "../../../state/sessions";
import { useTurnsStore } from "../../../state/turns";

export function useSessionData(sessionId: string): void {
  const resyncToken = useEventsStore((state) => state.resyncToken);

  useEffect(() => {
    if (!sessionId) return;
    void useSessionsStore.getState().open(sessionId);
    void useTurnsStore.getState().ensure(sessionId);
    const auth = useAuthStore.getState();
    if (auth.can("approvals:read")) void useApprovalsStore.getState().loadForSession(sessionId);
    if (auth.can("supervision:read")) void useEscalationsStore.getState().loadForSession(sessionId);
  }, [sessionId]);

  useEffect(() => {
    if (!sessionId || resyncToken === 0) return;
    void useSessionsStore.getState().open(sessionId);
    void useTurnsStore.getState().load(sessionId, true);
  }, [resyncToken, sessionId]);
}
```

Create `src/app/features/chat/ConfirmDialog.tsx`:

```tsx
import { useI18nValue } from "../../Providers";

export function ConfirmDialog({
  title,
  message,
  tone = "default",
  onConfirm,
  onClose,
}: {
  title: string;
  message: string;
  tone?: "default" | "danger";
  onConfirm: () => Promise<void> | void;
  onClose: () => void;
}) {
  const { t } = useI18nValue();
  return (
    <div className="acp-dialog-backdrop" role="presentation" onClick={onClose}>
      <div className="acp-dialog" role="dialog" aria-modal="true" aria-label={title} onClick={(event) => event.stopPropagation()}>
        <h2>{title}</h2>
        <p>{message}</p>
        <div className="acp-dialog-actions">
          <button className="acp-button" type="button" onClick={onClose}>{t("common.cancel")}</button>
          <button
            className={tone === "danger" ? "acp-button danger" : "acp-button primary"}
            type="button"
            onClick={() => void onConfirm()}
          >
            {t("common.confirm")}
          </button>
        </div>
      </div>
    </div>
  );
}
```

Create `src/app/views/SessionView.tsx`:

```tsx
import { useState } from "react";
import { useParams } from "react-router-dom";
import { useI18nValue } from "../Providers";
import { Composer } from "../features/chat/Composer";
import { ConfirmDialog } from "../features/chat/ConfirmDialog";
import { TurnList } from "../features/chat/TurnList";
import { useSessionData } from "../features/chat/useSessionData";
import { OpenUITheme } from "../OpenUITheme";
import { useAuthStore } from "../../state/auth";
import { useSessionsStore } from "../../state/sessions";
import { useTurnsStore } from "../../state/turns";
import { useUiStore } from "../../state/ui";

type ConfirmAction = { title: string; message: string; tone?: "default" | "danger"; run: () => Promise<void> };

export function SessionView() {
  const { id = "" } = useParams();
  const { t } = useI18nValue();
  const auth = useAuthStore();
  const sessions = useSessionsStore();
  const turns = useTurnsStore();
  const ui = useUiStore();
  const [confirm, setConfirm] = useState<ConfirmAction | null>(null);
  useSessionData(id);

  const session = sessions.current?.id === id ? sessions.current : sessions.items.find((item) => item.id === id) ?? null;
  const list = turns.turnsFor(id);
  const running = list.find((turn) => turn.status === "running" || turn.status === "queued");
  const canTurns = auth.can("turns:write");
  const canSessions = auth.can("sessions:write");
  const closed = session?.status === "closed";

  async function send(text: string, generative: boolean, idempotencyKey: string): Promise<void> {
    await turns.send(id, text, idempotencyKey);
    void generative;
  }

  function ask(title: string, message: string, run: () => Promise<void>, tone: "default" | "danger" = "default") {
    setConfirm({ title, message, tone, run });
  }

  return (
    <OpenUITheme>
      <section className="acp-page acp-session-page">
      <header className="acp-page-head">
        <div>
          <h1>{session?.name || session?.key || id}</h1>
          <p className="acp-mono" data-testid="session-status">{session?.id || id} · {session?.status ?? t("common.unknown")}</p>
        </div>
        <div className="acp-page-actions">
          <button className="acp-button" type="button" onClick={() => void sessions.open(id)}>{t("session.refresh")}</button>
          {canSessions && session ? (
            <>
              <button
                className="acp-button"
                type="button"
                onClick={() =>
                  ask(
                    session.status === "suspended" ? t("session.resume") : t("session.suspend"),
                    session.status === "suspended" ? t("session.resume") : t("session.suspend"),
                    () => (session.status === "suspended" ? sessions.resume(id) : sessions.suspend(id)),
                  )
                }
              >
                {session.status === "suspended" ? t("session.resume") : t("session.suspend")}
              </button>
              <button
                className="acp-button"
                type="button"
                onClick={() => ask(t("session.park"), t("session.park"), () => sessions.park(id))}
              >
                {t("session.park")}
              </button>
              <button
                className="acp-button"
                type="button"
                onClick={() => ask(t("session.complete"), t("session.complete"), () => sessions.complete(id))}
              >
                {t("session.complete")}
              </button>
              <button
                className="acp-button danger"
                type="button"
                onClick={() => ask(t("session.delete"), t("session.delete"), () => sessions.remove(id), "danger")}
              >
                {t("session.delete")}
              </button>
            </>
          ) : null}
        </div>
      </header>

      {sessions.currentError ? <p className="acp-error" role="alert">{sessions.currentError.title}</p> : null}
      {turns.state(id).error ? <p className="acp-error" role="alert">{turns.state(id).error?.title}</p> : null}
      <TurnList turns={list} />
      {turns.state(id).loading && list.length === 0 ? <p className="acp-meta">{t("common.loading")}</p> : null}
      {list.length === 0 && !turns.state(id).loading ? <p className="acp-meta">{t("session.empty")}</p> : null}
      <Composer
        sessionId={id}
        disabled={!canTurns || closed}
        running={!!running}
        onSend={send}
        onCancel={() => {
          if (running) void turns.cancel(running.id).catch((error) => ui.toast(String(error), "danger"));
        }}
      />
      {confirm ? (
        <ConfirmDialog
          title={confirm.title}
          message={confirm.message}
          tone={confirm.tone}
          onClose={() => setConfirm(null)}
          onConfirm={async () => {
            try {
              await confirm.run();
              setConfirm(null);
            } catch (error) {
              ui.toast(error instanceof Error ? error.message : String(error), "danger");
            }
          }}
        />
      ) : null}
      </section>
    </OpenUITheme>
  );
}
```

- [ ] **Step 6: Add the route and styles**

Modify `src/app/router.tsx`:

```tsx
import { lazy, Suspense } from "react";
import { SessionsView } from "./views/SessionsView";

const SessionView = lazy(() =>
  import("./views/SessionView").then((module) => ({ default: module.SessionView })),
);

children: [
  { index: true, element: <HomeView /> },
  { path: "sessions", element: <SessionsView /> },
  {
    path: "sessions/:id",
    element: (
      <Suspense fallback={<p>Loading…</p>}>
        <SessionView />
      </Suspense>
    ),
  },
  { path: "*", element: <NotFoundView /> },
],
```

Add styles:

```css
.acp-page-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
}

.acp-page-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.acp-button.danger {
  border-color: #fecaca;
  background: #fef2f2;
  color: #991b1b;
}

.acp-turn-list {
  display: flex;
  flex-direction: column;
  gap: 16px;
  margin: 16px 0;
  overflow: auto;
  min-height: 0;
}

.acp-turn {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.acp-turn-user {
  align-self: flex-end;
  max-width: 760px;
  background: #dbeafe;
  border-radius: 12px;
  padding: 8px 12px;
}

.acp-turn-assistant {
  max-width: 860px;
  background: white;
  border: 1px solid #e2e8f0;
  border-radius: 12px;
  padding: 12px;
}

.acp-turn-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 12px;
  color: #64748b;
}

.acp-turn-tools,
.acp-turn-plan {
  margin: 8px 0;
}

.acp-composer {
  position: sticky;
  bottom: 0;
  background: #f8fafc;
  padding-top: 8px;
}

.acp-composer textarea {
  width: 100%;
  resize: vertical;
  padding: 10px;
  border: 1px solid #cbd5e1;
  border-radius: 8px;
}

.acp-composer-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding-top: 6px;
}

.acp-meta {
  font-size: 12px;
  color: #64748b;
}
```

- [ ] **Step 7: Write the turn block test**

Create `tests/helpers/providers.tsx`:

```tsx
import type { ReactNode } from "react";
import { AppProviders } from "../../src/app/Providers";
import { OpenUITheme } from "../../src/app/OpenUITheme";

export function TestProviders({ children }: { children: ReactNode }) {
  return (
    <AppProviders>
      <OpenUITheme>{children}</OpenUITheme>
    </AppProviders>
  );
}
```

Create `tests/component/turn-block.spec.tsx`:

```tsx
import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { TestProviders } from "../helpers/providers";
import { TurnBlock } from "../../src/app/features/chat/TurnBlock";

const base = {
  id: "t1",
  sessionId: "s1",
  inputText: "hello",
  output: "",
  thinking: "",
  tools: [],
  plan: [],
};

describe("TurnBlock", () => {
  it("renders a running state", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "running" }} />
      </TestProviders>,
    );
    expect(screen.getByText("回合运行中…")).toBeInTheDocument();
  });

  it("renders markdown output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded", output: "**done**" }} />
      </TestProviders>,
    );
    expect(screen.getByText("done")).toBeInTheDocument();
  });

  it("shows the degraded notice for a terminal empty output", () => {
    render(
      <TestProviders>
        <TurnBlock turn={{ ...base, status: "succeeded" }} />
      </TestProviders>,
    );
    expect(screen.getByText("运行时未返回输出（G-02）")).toBeInTheDocument();
  });
});
```

- [ ] **Step 8: Run tests and typecheck**

```bash
npx vitest run tests/component/composer.spec.tsx tests/component/turn-block.spec.tsx
npm run typecheck
```

Expected: PASS.

- [ ] **Step 9: Commit checkpoint**

Only if authorized.

---

### Task 14: OpenUI Message Rendering and Native Action Strip

**Files:**
- Create: `webui/src/app/features/chat/AssistantMessage.tsx`
- Create: `webui/src/app/features/chat/NativeActionStrip.tsx`
- Create: `webui/src/state/inspector.ts`
- Modify: `webui/src/app/features/chat/TurnBlock.tsx`
- Modify: `webui/src/app/views/SessionView.tsx`
- Modify: `webui/tests/component/turn-block.spec.tsx`
- Create: `webui/tests/component/openui-message.spec.tsx`

**Interfaces:**
- Consumes: `detectOpenUI`, `OpenUIMessage`, `acpLibrary`, `AcpUiProvider`, `handleGeneratedAction`, `createToolProvider`, `MarkDownRenderer`, `useApprovalsStore`, `useEscalationsStore`.
- Produces: assistant messages render OpenUI when valid; native action strip always shows pending approvals/open escalations.

- [ ] **Step 1: Write the failing message test**

Create `tests/component/openui-message.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TestProviders } from "../helpers/providers";
import { AcpUiProvider } from "../../src/openui/acpContext";
import { AssistantMessage } from "../../src/app/features/chat/AssistantMessage";

function setup(output: string, decideApproval = vi.fn()) {
  render(
    <TestProviders>
      <AcpUiProvider
        actions={{
          decideApproval,
          replyEscalation: vi.fn(),
          openSession: vi.fn(),
          openInspector: vi.fn(),
          sendMessage: vi.fn(),
          toast: vi.fn(),
        }}
      >
        <AssistantMessage output={output} onAction={vi.fn()} toolProvider={{}} />
      </AcpUiProvider>
    </TestProviders>,
  );
  return { decideApproval };
}

describe("AssistantMessage", () => {
  it("FR-UI-GEN1 renders valid OpenUI Lang", () => {
    setup('root = Card([MarkDownRenderer("Generated text")])');
    expect(screen.getByText("Generated text")).toBeInTheDocument();
  });

  it("FR-UI-GEN1 falls back to Markdown", () => {
    setup("plain **markdown** text");
    expect(screen.getByText("markdown")).toBeInTheDocument();
  });

  it("FR-UI-GEN2 renders an approval card and approves through the context", async () => {
    const { decideApproval } = setup(
      'root = Card([ApprovalCard("ap_1", "tool", "write_file", "demo", "medium")])',
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(decideApproval).toHaveBeenCalledWith("ap_1", "approve");
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/openui-message.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/features/chat/AssistantMessage'".

- [ ] **Step 3: Implement the assistant message**

Create `src/app/features/chat/AssistantMessage.tsx`:

```tsx
import { MarkDownRenderer } from "@openuidev/react-ui";
import type { ActionEvent } from "@openuidev/react-lang";
import { detectOpenUI } from "../../../openui/detect";
import { OpenUIMessage } from "../../../openui/RendererBoundary";
import { acpLibrary } from "../../../openui/acpLibrary";

export function AssistantMessage({
  output,
  onAction,
  toolProvider,
  isStreaming = false,
}: {
  output: string;
  onAction: (event: ActionEvent) => void;
  toolProvider: Record<string, (args: unknown) => Promise<unknown>>;
  isStreaming?: boolean;
}) {
  const detected = detectOpenUI(output, acpLibrary);
  const fallback = <MarkDownRenderer textMarkdown={detected.kind === "markdown" ? detected.text : output} />;

  if (detected.kind === "openui") {
    return (
      <OpenUIMessage
        lang={detected.lang}
        library={acpLibrary}
        onAction={onAction}
        toolProvider={toolProvider}
        fallback={fallback}
        isStreaming={isStreaming}
      />
    );
  }

  return fallback;
}
```

- [ ] **Step 4: Implement the native action strip**

Create `src/app/features/chat/NativeActionStrip.tsx`:

```tsx
import { useI18nValue } from "../../Providers";
import { useApprovalsStore } from "../../../state/approvals";
import { useEscalationsStore } from "../../../state/escalations";
import { useUiStore } from "../../../state/ui";

export function NativeActionStrip({ sessionId }: { sessionId: string }) {
  const { t } = useI18nValue();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const [drafts, setDrafts] = useState<Record<string, string>>({});
  const pending = approvals.items.filter((item) => item.session_id === sessionId && item.status === "pending");
  const open = escalations.items.filter(
    (item) => item.session_id === sessionId && ["open", "awaiting_reply", "notifying", "nudged"].includes(item.status),
  );

  async function reply(id: string) {
    const text = drafts[id]?.trim();
    if (!text) return;
    try {
      await escalations.reply(id, text);
      setDrafts((current) => ({ ...current, [id]: "" }));
    } catch (error) {
      ui.toast(error instanceof Error ? error.message : String(error), "danger");
    }
  }

  if (pending.length === 0 && open.length === 0) return null;

  return (
    <section className="acp-native-actions" data-testid="native-actions" aria-label={t("approval.title")}>
      {pending.map((approval) => (
        <div className="acp-native-action" key={approval.id}>
          <strong>{approval.kind}</strong>
          <span className="acp-mono">{approval.id}</span>
          <button className="acp-button primary" type="button" onClick={() => void approvals.decide(approval.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>
            {t("approval.approve")}
          </button>
          <button className="acp-button" type="button" onClick={() => void approvals.decide(approval.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>
            {t("approval.deny")}
          </button>
        </div>
      ))}
      {open.map((escalation) => (
        <div className="acp-native-action" key={escalation.id}>
          <strong>{escalation.kind}</strong>
          <span>{escalation.question}</span>
          <textarea
            rows={2}
            aria-label={t("escalation.reply")}
            placeholder={t("escalation.replyPlaceholder")}
            value={drafts[escalation.id] ?? ""}
            onChange={(event) =>
              setDrafts((current) => ({ ...current, [escalation.id]: event.target.value }))
            }
          />
          <button
            className="acp-button"
            type="button"
            onClick={() => void reply(escalation.id)}
            disabled={!drafts[escalation.id]?.trim() || escalations.replying.includes(escalation.id)}
          >
            {t("escalation.reply")}
          </button>
        </div>
      ))}
    </section>
  );
}
```

Add `import { useState } from "react";` to the top of `NativeActionStrip.tsx`.

- [ ] **Step 5: Wire AssistantMessage into TurnBlock**

Modify `src/app/features/chat/TurnBlock.tsx`. Keep the existing `useI18nValue`, `stripOpenUIPrompt`, `usageCost`, and `usageText` imports; remove the `MarkDownRenderer` import; add `ActionEvent` and `AssistantMessage`. Also update `tests/component/turn-block.spec.tsx` to pass `onAction={() => undefined}` and `toolProvider={{}}` to each `TurnBlock`, because the props become required in this task:

```tsx
import type { ActionEvent } from "@openuidev/react-lang";
import { AssistantMessage } from "./AssistantMessage";

export function TurnBlock({
  turn,
  onAction,
  toolProvider,
}: {
  turn: TurnView;
  onAction: (event: ActionEvent) => void;
  toolProvider: Record<string, (args: unknown) => Promise<unknown>>;
}) {
  const { t, formatDate } = useI18nValue();
  const running = turn.status === "running" || turn.status === "queued" || turn.status === "sending";
  const userText = stripOpenUIPrompt(turn.inputText);

  return (
    <article className="acp-turn" data-status={turn.status}>
      <div className="acp-turn-user">
        <p>{userText}</p>
        {turn.queuedAt ? <time className="acp-meta">{formatDate(turn.queuedAt)}</time> : null}
      </div>
      <div className="acp-turn-assistant">
        {running && !turn.output ? <p className="acp-meta">{t("turn.running")}</p> : null}
        {turn.output ? (
          <AssistantMessage
            output={turn.output}
            onAction={onAction}
            toolProvider={toolProvider}
            isStreaming={running}
          />
        ) : null}
        {!running && !turn.output && !turn.error ? <p className="acp-meta">{t("turn.emptyOutput")}</p> : null}
        {turn.error ? (
          <p className="acp-error" role="alert">
            {typeof turn.error === "string" ? turn.error : turn.error.message || turn.error.code}
          </p>
        ) : null}
        {turn.thinking ? (
          <details>
            <summary>{t("turn.thinking")}</summary>
            <pre>{turn.thinking}</pre>
          </details>
        ) : null}
        {turn.tools.length > 0 ? (
          <ul className="acp-turn-tools">
            {turn.tools.map((tool) => (
              <li key={tool.id}>
                <strong>{tool.title}</strong>
                <span className="acp-meta">{tool.kind} · {tool.status}</span>
              </li>
            ))}
          </ul>
        ) : null}
        {turn.plan.length > 0 ? (
          <ol className="acp-turn-plan">
            {turn.plan.map((step, index) => (
              <li key={`${step.text}-${index}`}>{step.text}</li>
            ))}
          </ol>
        ) : null}
        <div className="acp-turn-meta">
          <span>{t(`status.${turn.status}`)}</span>
          {turn.usage ? <span>{usageText(turn.usage)}</span> : null}
          {turn.usage ? <span>{usageCost(turn.usage)}</span> : null}
          {turn.stopReason ? <span>{turn.stopReason}</span> : null}
          {turn.source ? <span>{turn.source}</span> : null}
        </div>
      </div>
    </article>
  );
}
```

Modify `TurnList` to pass props:

```tsx
export function TurnList({
  turns,
  onAction,
  toolProvider,
}: {
  turns: TurnView[];
  onAction: (event: ActionEvent) => void;
  toolProvider: Record<string, (args: unknown) => Promise<unknown>>;
}) {
  const endRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    endRef.current?.scrollIntoView({ block: "end" });
  }, [turns.length]);

  return (
    <div className="acp-turn-list">
      {turns.map((turn) => (
        <TurnBlock key={turn.id} turn={turn} onAction={onAction} toolProvider={toolProvider} />
      ))}
      <div ref={endRef} />
    </div>
  );
}
```

Add `import { useEffect, useRef } from "react";` and `import type { ActionEvent } from "@openuidev/react-lang";` at the top of `TurnList.tsx`.

- [ ] **Step 6: Wire the ACP context and action bridge in SessionView**

Create `src/state/inspector.ts`:

```ts
import { create } from "zustand";

export type InspectorTab = "details" | "approvals" | "escalations" | "events" | "usage";

interface InspectorState {
  tab: InspectorTab;
  open: boolean;
  setTab: (tab: InspectorTab) => void;
  setOpen: (open: boolean) => void;
}

export const useInspectorStore = create<InspectorState>((set) => ({
  tab: "details",
  open: true,
  setTab: (tab) => set({ tab, open: true }),
  setOpen: (open) => set({ open }),
}));
```

Modify `src/app/views/SessionView.tsx`. Inside `SessionView`, after the existing hooks, add:

```tsx
import { useNavigate } from "react-router-dom";
import { AcpUiProvider } from "../../openui/acpContext";
import { createToolProvider, handleGeneratedAction } from "../../openui/actions";
import { NativeActionStrip } from "../features/chat/NativeActionStrip";
import { useApprovalsStore } from "../../state/approvals";
import { useEscalationsStore } from "../../state/escalations";
import { useInspectorStore, type InspectorTab } from "../../state/inspector";

const navigate = useNavigate();
const approvalsStore = useApprovalsStore();
const escalationsStore = useEscalationsStore();
const authState = useAuthStore();
const inspectorOpen = useInspectorStore((state) => state.open);
const toolProvider = createToolProvider(() => authState.client(), authState.can);

const acpActions = {
  decideApproval: (approvalId: string, decision: "approve" | "deny") =>
    approvalsStore.decide(approvalId, decision),
  replyEscalation: (escalationId: string, text: string) =>
    escalationsStore.reply(escalationId, text),
  openSession: (sessionId: string) => navigate(`/sessions/${sessionId}`),
  openInspector: (tab: InspectorTab) => useInspectorStore.getState().setTab(tab),
  sendMessage: (text: string) => void turns.send(id, text),
  toast: ui.toast,
};
```

Wrap the existing session JSX in the provider. Keep the entire Task 13 `return` unchanged except for three edits:

1. Insert `<AcpUiProvider actions={acpActions}>` immediately inside `<OpenUITheme>` and close it immediately before `</OpenUITheme>`.
2. Insert `<NativeActionStrip sessionId={id} />` immediately above `<TurnList ... />`.
3. Pass `toolProvider={toolProvider}` and `onAction={(event) => void handleGeneratedAction(event, acpActions)}` to `<TurnList ... />`.

Task 15 adds the `Inspector` component and uses the tab store created here.

- [ ] **Step 7: Run tests and typecheck**

```bash
npx vitest run tests/component/openui-message.spec.tsx tests/component/turn-block.spec.tsx
npm run typecheck
```

Expected: PASS. If `Text` is not in `openuiChatLibrary`, use `Markdown("...")` in the test and adjust the component library example. Do not change the detection rules.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 15: Inspector and Inbox Views

**Files:**
- Create: `webui/src/app/features/inspector/Inspector.tsx`
- Create: `webui/src/app/features/inbox/ApprovalList.tsx`
- Create: `webui/src/app/features/inbox/EscalationList.tsx`
- Create: `webui/src/app/views/ApprovalsView.tsx`
- Create: `webui/src/app/views/EscalationsView.tsx`
- Modify: `webui/src/app/views/SessionView.tsx`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/inspector.spec.tsx`
- Create: `webui/tests/component/inbox.spec.tsx`

**Interfaces:**
- Consumes: domain stores, `useI18nValue`, `formatCountdown`, `formatDate`.
- Produces: `useInspectorStore` with `tab`/`open`; Inspector tabs; `/inbox/approvals` and `/inbox/escalations`.

- [ ] **Step 1: Write the failing inspector test**

Create `tests/component/inspector.spec.tsx`:

```tsx
import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { Inspector } from "../../src/app/features/inspector/Inspector";
import { useSessionsStore } from "../../src/state/sessions";

describe("Inspector", () => {
  it("switches tabs and shows session details", async () => {
    useSessionsStore.setState({
      current: {
        id: "s1",
        agent_id: "a1",
        name: "Alpha",
        status: "idle",
        workdir: "/srv/demo",
        permission_policy: "approve-reads",
        supervision_enabled: true,
      },
    });
    render(
      <AppProviders>
        <Inspector sessionId="s1" />
      </AppProviders>,
    );
    expect(screen.getByText("/srv/demo")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("tab", { name: "用量" }));
    expect(screen.getByText("input")).toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/inspector.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/features/inspector/Inspector'".

- [ ] **Step 3: Implement the inspector component**

Use the `useInspectorStore` created in Task 14. Create `src/app/features/inspector/Inspector.tsx`:

```tsx
import { useI18nValue } from "../../Providers";
import { redactEvent } from "../events/redact";
import { useApprovalsStore } from "../../../state/approvals";
import { useEscalationsStore } from "../../../state/escalations";
import { useEventsStore } from "../../../state/events";
import { useInspectorStore, type InspectorTab } from "../../../state/inspector";
import { useSessionsStore } from "../../../state/sessions";
import { useUiStore } from "../../../state/ui";
import { asText, formatUtc, usageCost, usageText } from "../../../core/format";

export function Inspector({ sessionId }: { sessionId: string }) {
  const { t } = useI18nValue();
  const inspector = useInspectorStore();
  const sessions = useSessionsStore();
  const approvals = useApprovalsStore();
  const escalations = useEscalationsStore();
  const events = useEventsStore();
  const ui = useUiStore();
  const session = sessions.current?.id === sessionId ? sessions.current : sessions.items.find((item) => item.id === sessionId);
  const tabs: Array<{ id: InspectorTab; label: string }> = [
    { id: "details", label: t("session.title") },
    { id: "approvals", label: t("approval.title") },
    { id: "escalations", label: t("escalation.title") },
    { id: "events", label: t("events.title") },
    { id: "usage", label: t("session.usage") },
  ];

  if (!inspector.open) return null;

  return (
    <aside className="acp-inspector" aria-label={t("session.title")}>
      <div className="acp-inspector-tabs" role="tablist">
        {tabs.map((tab) => (
          <button
            key={tab.id}
            role="tab"
            type="button"
            aria-selected={inspector.tab === tab.id}
            className={inspector.tab === tab.id ? "active" : ""}
            onClick={() => inspector.setTab(tab.id)}
          >
            {tab.label}
          </button>
        ))}
        <button type="button" className="acp-button" onClick={() => inspector.setOpen(false)}>{t("common.close")}</button>
      </div>
      <div className="acp-inspector-body">
        {inspector.tab === "details" && session ? (
          <dl className="acp-identity">
            <dt>{t("session.status")}</dt><dd>{session.status}</dd>
            <dt>wait_reason</dt><dd>{session.wait_reason ?? t("common.unknown")}</dd>
            <dt>{t("session.agent")}</dt><dd>{session.agent_id}</dd>
            <dt>{t("session.workdir")}</dt><dd>{session.workdir ?? t("common.unknown")}</dd>
            <dt>{t("session.permission")}</dt><dd>{session.permission_policy ?? t("common.unknown")}</dd>
            <dt>{t("session.supervision")}</dt><dd>{String(session.supervision_enabled ?? false)}</dd>
            <dt>{t("session.usage")}</dt><dd>{usageText(session.usage)} / {usageCost(session.usage)}</dd>
            <dt>metadata</dt><dd><pre>{asText(session.metadata ?? {})}</pre></dd>
          </dl>
        ) : null}
        {inspector.tab === "approvals" ? (
          <ul className="acp-inspector-list">
            {approvals.items.filter((item) => item.session_id === sessionId).map((item) => (
              <li key={item.id}>
                <strong>{item.kind}</strong>
                <span className="acp-mono">{item.status}</span>
                {item.status === "pending" ? (
                  <span className="acp-genui-actions">
                    <button className="acp-button primary" type="button" onClick={() => void approvals.decide(item.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.approve")}</button>
                    <button className="acp-button" type="button" onClick={() => void approvals.decide(item.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.deny")}</button>
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "escalations" ? (
          <ul className="acp-inspector-list">
            {escalations.items.filter((item) => item.session_id === sessionId).map((item) => (
              <li key={item.id}>
                <strong>{item.kind}</strong>
                <span className="acp-mono">{item.status}</span>
                <p>{item.question}</p>
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "events" ? (
          <ul className="acp-inspector-list">
            {events.buffer.filter((event) => event.session_id === sessionId).slice(0, 50).map((event) => (
              <li key={event.id}>
                <strong>{event.type}</strong>
                <span className="acp-mono">{formatUtc(event.occurred_at)}</span>
                <pre>{asText(redactEvent(event.data))}</pre>
              </li>
            ))}
          </ul>
        ) : null}
        {inspector.tab === "usage" ? (
          <dl className="acp-identity">
            <dt>input</dt><dd>{usageText(session?.usage)}</dd>
            <dt>cost</dt><dd>{usageCost(session?.usage)}</dd>
            <dt>active</dt><dd>{session?.usage?.active_minutes ?? t("common.unknown")}</dd>
          </dl>
        ) : null}
      </div>
    </aside>
  );
}
```

- [ ] **Step 4: Implement the inbox lists and views**

Create `src/app/features/inbox/ApprovalList.tsx`:

```tsx
import { useEffect } from "react";
import { useI18nValue } from "../../Providers";
import { formatCountdown } from "../../../core/format";
import { useApprovalsStore } from "../../../state/approvals";
import { useUiStore } from "../../../state/ui";

export function ApprovalList() {
  const { t } = useI18nValue();
  const approvals = useApprovalsStore();
  const ui = useUiStore();

  useEffect(() => {
    void useApprovalsStore.getState().load("pending");
  }, []);

  return (
    <section className="acp-page">
      <h1>{t("approval.pending")}</h1>
      {approvals.error ? <p role="alert">{approvals.error.title}</p> : null}
      <ul className="acp-inbox-list">
        {approvals.items.map((item) => (
          <li key={item.id} className="acp-card" data-testid="approval-card">
            <div>
              <strong>{item.kind}</strong>
              <span className="acp-mono">{item.id}</span>
            </div>
            <p className="acp-meta">{JSON.stringify(item.request ?? {})}</p>
            <p className="acp-meta">{formatCountdown(item.expires_at)}</p>
            <div className="acp-genui-actions">
              <button className="acp-button primary" type="button" data-testid="approve" disabled={approvals.deciding.includes(item.id)} onClick={() => void approvals.decide(item.id, "approve").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.approve")}</button>
              <button className="acp-button" type="button" data-testid="deny" disabled={approvals.deciding.includes(item.id)} onClick={() => void approvals.decide(item.id, "deny").catch((error) => ui.toast(String(error), "danger"))}>{t("approval.deny")}</button>
            </div>
          </li>
        ))}
      </ul>
      {approvals.items.length === 0 && !approvals.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
```

Create `src/app/features/inbox/EscalationList.tsx`:

```tsx
import { useEffect, useState } from "react";
import { useI18nValue } from "../../Providers";
import { useEscalationsStore } from "../../../state/escalations";
import { useUiStore } from "../../../state/ui";

export function EscalationList() {
  const { t, formatDate } = useI18nValue();
  const escalations = useEscalationsStore();
  const ui = useUiStore();
  const [drafts, setDrafts] = useState<Record<string, string>>({});

  useEffect(() => {
    void useEscalationsStore.getState().load("open");
  }, []);

  async function reply(id: string) {
    const text = drafts[id]?.trim();
    if (!text) return;
    try {
      await escalations.reply(id, text);
      setDrafts((current) => ({ ...current, [id]: "" }));
    } catch (error) {
      ui.toast(error instanceof Error ? error.message : String(error), "danger");
    }
  }

  return (
    <section className="acp-page">
      <h1>{t("escalation.title")}</h1>
      {escalations.error ? <p role="alert">{escalations.error.title}</p> : null}
      <ul className="acp-inbox-list">
        {escalations.items.map((item) => (
          <li key={item.id} className="acp-card" data-testid="escalation-card">
            <div>
              <strong>{item.kind}</strong>
              <span className="acp-mono">{item.status} · {formatDate(item.created_at)}</span>
            </div>
            <p>{item.question}</p>
            <textarea
              rows={3}
              placeholder={t("escalation.replyPlaceholder")}
              aria-label={t("escalation.reply")}
              value={drafts[item.id] ?? ""}
              onChange={(event) => setDrafts((current) => ({ ...current, [item.id]: event.target.value }))}
            />
            <button className="acp-button primary" type="button" data-testid="escalation-reply" onClick={() => void reply(item.id)} disabled={!drafts[item.id]?.trim() || escalations.replying.includes(item.id)}>
              {t("escalation.reply")}
            </button>
          </li>
        ))}
      </ul>
      {escalations.items.length === 0 && !escalations.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
```

Create `src/app/views/ApprovalsView.tsx`:

```tsx
import { ApprovalList } from "../features/inbox/ApprovalList";

export function ApprovalsView() {
  return <ApprovalList />;
}
```

Create `src/app/views/EscalationsView.tsx`:

```tsx
import { EscalationList } from "../features/inbox/EscalationList";

export function EscalationsView() {
  return <EscalationList />;
}
```

- [ ] **Step 5: Wire the inspector into SessionView and routes**

Modify `SessionView` to render `<Inspector sessionId={id} />` next to the chat. Replace the existing `<TurnList ... />` + `<Composer ... />` region with:

```tsx
<div className={`acp-session-layout${inspectorOpen ? "" : " inspector-closed"}`}>
  <div className="acp-session-chat">
    <NativeActionStrip sessionId={id} />
    <TurnList
      turns={list}
      toolProvider={toolProvider}
      onAction={(event) => void handleGeneratedAction(event, acpActions)}
    />
    <Composer
      sessionId={id}
      disabled={!canTurns || closed}
      running={!!running}
      onSend={send}
      onCancel={() => {
        if (running) void turns.cancel(running.id).catch((error) => ui.toast(String(error), "danger"));
      }}
    />
  </div>
  <Inspector sessionId={id} />
</div>
```

`openInspector` was already wired to `useInspectorStore` in Task 14. Do not change it again. Add one inspector toggle button to the existing page actions:

```tsx
<button
  className="acp-button"
  type="button"
  onClick={() => useInspectorStore.getState().setOpen(!useInspectorStore.getState().open)}
>
  {t("session.title")}
</button>
```

Modify `router.tsx`:

```tsx
import { ApprovalsView } from "./views/ApprovalsView";
import { EscalationsView } from "./views/EscalationsView";

children: [
  { index: true, element: <HomeView /> },
  { path: "sessions", element: <SessionsView /> },
  { path: "sessions/:id", element: <Suspense fallback={<p>Loading…</p>}><SessionView /></Suspense> },
  { path: "inbox/approvals", element: <ApprovalsView /> },
  { path: "inbox/escalations", element: <EscalationsView /> },
  { path: "*", element: <NotFoundView /> },
],
```

Add styles:

```css
.acp-session-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 360px;
  gap: 16px;
  min-height: 0;
}

.acp-session-layout.inspector-closed {
  grid-template-columns: minmax(0, 1fr);
}

.acp-session-chat {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.acp-inspector {
  border-left: 1px solid #e2e8f0;
  padding-left: 16px;
  min-width: 0;
  overflow: auto;
}

.acp-inspector-tabs {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.acp-inspector-tabs button.active {
  background: #dbeafe;
}

.acp-inspector-body {
  padding-top: 12px;
}

.acp-inspector-list,
.acp-inbox-list {
  list-style: none;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.acp-native-actions {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 8px 0;
}

.acp-native-action {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid #fde68a;
  background: #fffbeb;
  border-radius: 8px;
}

@media (max-width: 1280px) {
  .acp-session-layout {
    grid-template-columns: 1fr;
  }

  .acp-inspector {
    border-left: 0;
    border-top: 1px solid #e2e8f0;
    padding-left: 0;
    padding-top: 12px;
  }
}
```

- [ ] **Step 6: Write the inbox test**

Create `tests/component/inbox.spec.tsx`:

```tsx
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { ApprovalList } from "../../src/app/features/inbox/ApprovalList";
import { useApprovalsStore } from "../../src/state/approvals";

describe("ApprovalList", () => {
  it("approves an item and removes it", async () => {
    useApprovalsStore.setState({
      items: [{ id: "a1", session_id: "s1", kind: "tool", status: "pending", expires_at: new Date(Date.now() + 60000).toISOString() }],
      filterStatus: "pending",
      loaded: true,
      loading: false,
      deciding: [],
      error: null,
      load: vi.fn().mockResolvedValue(undefined),
      decide: vi.fn().mockImplementation(async () => {
        useApprovalsStore.setState({ items: [] });
      }),
    });
    render(
      <AppProviders>
        <ApprovalList />
      </AppProviders>,
    );
    await userEvent.click(screen.getByRole("button", { name: "批准" }));
    expect(useApprovalsStore.getState().items).toHaveLength(0);
  });
});
```

- [ ] **Step 7: Run tests and typecheck**

```bash
npx vitest run tests/component/inspector.spec.tsx tests/component/inbox.spec.tsx
npm run typecheck
```

Expected: PASS.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 16: Agents, Events, Settings, NotFound

**Files:**
- Create: `webui/src/app/views/AgentsView.tsx`
- Create: `webui/src/app/views/EventsView.tsx`
- Create: `webui/src/app/views/SettingsView.tsx`
- Create: `webui/src/app/features/events/redact.ts`
- Modify: `webui/src/app/router.tsx`
- Create: `webui/tests/component/events.spec.tsx`
- Create: `webui/tests/component/settings.spec.tsx`

**Interfaces:**
- Consumes: `useAgentsStore`, `useEventsStore`, `useAuthStore`, `useUiStore`, `useI18nValue`.
- Produces: `/agents`, `/events`, `/settings`; `redactEvent(value)`.

- [ ] **Step 1: Write the failing redaction test**

Create `tests/component/events.spec.tsx`:

```tsx
import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { EventsView } from "../../src/app/views/EventsView";
import { redactEvent } from "../../src/app/features/events/redact";
import { useEventsStore } from "../../src/state/events";

describe("events", () => {
  it("redacts secrets recursively", () => {
    expect(redactEvent({ Authorization: "Bearer x", nested: { token: "t", ok: "y" } })).toEqual({
      Authorization: "[redacted]",
      nested: { token: "[redacted]", ok: "y" },
    });
  });

  it("filters and pauses the inspector", async () => {
    useEventsStore.setState({
      buffer: [
        { id: "e1", seq: 1, type: "turn.completed", occurred_at: "2026-12-13T00:00:00Z", data: {} },
        { id: "e2", seq: 2, type: "approval.requested", occurred_at: "2026-12-13T00:00:01Z", data: {} },
      ],
      visible: [],
      paused: false,
      httpLog: [],
      deadLetters: [],
      dedupDropped: 0,
      bufferDropped: 0,
      unknownCount: 0,
      cursor: 2,
      resyncToken: 0,
      lastResync: null,
      initialized: true,
    });
    render(
      <AppProviders>
        <EventsView />
      </AppProviders>,
    );
    await userEvent.type(screen.getByLabelText("按类型过滤"), "approval");
    expect(screen.getByText("approval.requested")).toBeInTheDocument();
    expect(screen.queryByText("turn.completed")).not.toBeInTheDocument();
  });
});
```

- [ ] **Step 2: Run the test to verify it fails**

```bash
npx vitest run tests/component/events.spec.tsx
```

Expected: FAIL with "Cannot find module '../../src/app/views/EventsView'".

- [ ] **Step 3: Implement redaction and the events view**

Create `src/app/features/events/redact.ts`:

```ts
const SECRET_KEYS = new Set(["authorization", "token", "secret", "password", "api_key", "apikey"]);

export function redactEvent(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(redactEvent);
  if (!value || typeof value !== "object") return value;
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value as Record<string, unknown>)) {
    out[key] = SECRET_KEYS.has(key.toLowerCase()) ? "[redacted]" : redactEvent(item);
  }
  return out;
}
```

Create `src/app/views/EventsView.tsx`:

```tsx
import { useState } from "react";
import { useI18nValue } from "../Providers";
import { redactEvent } from "../features/events/redact";
import { useEventsStore } from "../../state/events";
import { useUiStore } from "../../state/ui";

export function EventsView() {
  const { t, formatDate } = useI18nValue();
  const events = useEventsStore();
  const ui = useUiStore();
  const [filter, setFilter] = useState("");
  const [frozen, setFrozen] = useState<typeof events.buffer | null>(null);

  const items = (frozen ?? events.buffer).filter((event) =>
    event.type.toLowerCase().includes(filter.toLowerCase()),
  );

  function togglePause() {
    if (events.paused) {
      setFrozen(null);
    } else {
      setFrozen(events.buffer);
    }
    events.togglePause();
  }

  return (
    <section className="acp-page">
      <header className="acp-page-head">
        <h1>{t("events.title")}</h1>
        <div className="acp-page-actions">
          <button className="acp-button" type="button" onClick={togglePause}>
            {events.paused ? t("events.resume") : t("events.pause")}
          </button>
          <button className="acp-button" type="button" onClick={() => { setFrozen(null); events.clearBuffer(); }}>{t("events.clear")}</button>
        </div>
      </header>
      <input
        className="acp-session-search"
        aria-label={t("events.filter")}
        placeholder={t("events.filter")}
        value={filter}
        onChange={(event) => setFilter(event.target.value)}
      />
      <p className="acp-meta">
        cursor {events.cursor} · dedup {events.dedupDropped} · dropped {events.bufferDropped} · unknown {events.unknownCount}
      </p>
      <ul className="acp-inspector-list">
        {items.slice(0, 200).map((event) => (
          <li key={event.id}>
            <strong>{event.type}</strong>
            <span className="acp-mono">#{event.seq} · {formatDate(event.occurred_at)}</span>
            <pre>{JSON.stringify(redactEvent(event.data), null, 2)}</pre>
            <button
              className="acp-button"
              type="button"
              onClick={() => void navigator.clipboard.writeText(JSON.stringify(redactEvent(event), null, 2)).then(() => ui.toast(t("common.copy"), "success"))}
            >
              {t("common.copy")}
            </button>
          </li>
        ))}
      </ul>
      {events.deadLetters.length > 0 ? (
        <>
          <h2>{t("events.deadLetters")}</h2>
          <pre>{JSON.stringify(events.deadLetters, null, 2)}</pre>
        </>
      ) : null}
      <h2>{t("events.httpLog")}</h2>
      <ul className="acp-inspector-list">
        {events.httpLog.map((entry) => (
          <li key={entry.id}>
            <span className="acp-mono">{entry.method} {entry.path} → {entry.status} · {entry.durationMs}ms</span>
          </li>
        ))}
      </ul>
    </section>
  );
}
```

- [ ] **Step 4: Implement Agents and Settings**

Create `src/app/views/AgentsView.tsx`:

```tsx
import { useEffect } from "react";
import { useI18nValue } from "../Providers";
import { useAgentsStore } from "../../state/agents";

export function AgentsView() {
  const { t } = useI18nValue();
  const agents = useAgentsStore();

  useEffect(() => {
    void agents.load();
  }, [agents]);

  return (
    <section className="acp-page">
      <h1>{t("nav.agents")}</h1>
      {agents.error ? <p role="alert">{agents.error.title}</p> : null}
      <ul className="acp-inspector-list">
        {agents.items.map((agent) => (
          <li key={agent.id} className="acp-card">
            <div>
              <strong>{agent.name || agent.key}</strong>
              <span className="acp-mono">{agent.id}</span>
            </div>
            <p className="acp-meta">
              {agent.status ?? t("common.unknown")} · {agent.access_mode ?? t("common.unknown")} · {agent.adapter ?? t("common.unknown")}
            </p>
            {agent.last_error ? <p className="acp-error">{agent.last_error}</p> : null}
            <strong>capabilities</strong>
            <ul>
              {Object.keys(agent.capabilities ?? {}).map((key) => (
                <li key={key}>{key}</li>
              ))}
            </ul>
            <pre>{JSON.stringify(agent.capabilities ?? {}, null, 2)}</pre>
          </li>
        ))}
      </ul>
      {agents.items.length === 0 && agents.loading ? <p>{t("common.loading")}</p> : null}
      {agents.items.length === 0 && !agents.loading ? <p>{t("common.empty")}</p> : null}
    </section>
  );
}
```

Create `src/app/views/SettingsView.tsx`:

```tsx
import { useI18nValue } from "../Providers";
import { useAuthStore } from "../../state/auth";
import { useUiStore } from "../../state/ui";

export function SettingsView() {
  const { t, locale, setLocale } = useI18nValue();
  const auth = useAuthStore();
  const ui = useUiStore();

  return (
    <section className="acp-page">
      <h1>{t("settings.title")}</h1>
      <dl className="acp-identity">
        <dt>{t("connect.workspace")}</dt><dd>{auth.workspace}</dd>
        <dt>{t("connect.environment")}</dt><dd>{auth.environment}</dd>
        <dt>{t("connect.scopes")}</dt><dd>{auth.scopes.join(", ")}</dd>
        <dt>{t("settings.version")}</dt><dd>{__APP_VERSION__}</dd>
      </dl>
      <label className="acp-check">
        <span>{t("common.language")}</span>
        <select value={locale} onChange={(event) => setLocale(event.target.value as "zh-CN" | "en-US")}>
          <option value="zh-CN">中文</option>
          <option value="en-US">English</option>
        </select>
      </label>
      <label className="acp-check">
        <span>{t("common.theme")}</span>
        <select value={ui.theme} onChange={(event) => ui.setTheme(event.target.value as "light" | "dark" | "system")}>
          <option value="system">system</option>
          <option value="light">light</option>
          <option value="dark">dark</option>
        </select>
      </label>
      <button className="acp-button danger" type="button" onClick={() => auth.logout()}>{t("common.logout")}</button>
    </section>
  );
}
```

Declare `__APP_VERSION__` in `src/env.d.ts`:

```ts
declare const __APP_VERSION__: string;
```

Create `tests/component/settings.spec.tsx`:

```tsx
import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppProviders } from "../../src/app/Providers";
import { SettingsView } from "../../src/app/views/SettingsView";
import { useAuthStore } from "../../src/state/auth";
import { useUiStore } from "../../src/state/ui";

describe("SettingsView", () => {
  it("switches language and re-renders the heading", async () => {
    useAuthStore.setState({
      workspace: "ws",
      environment: "env",
      scopes: ["sessions:read"],
    });
    useUiStore.setState({ locale: "zh-CN" });
    render(
      <AppProviders>
        <SettingsView />
      </AppProviders>,
    );
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "语言" }), "en-US");
    expect(useUiStore.getState().locale).toBe("en-US");
    expect(screen.getByRole("heading", { name: "Settings" })).toBeInTheDocument();
  });
});
```

- [ ] **Step 5: Add routes and run tests**

Modify `src/app/router.tsx`:

```tsx
import { AgentsView } from "./views/AgentsView";
import { EventsView } from "./views/EventsView";
import { SettingsView } from "./views/SettingsView";

children: [
  { index: true, element: <HomeView /> },
  { path: "sessions", element: <SessionsView /> },
  { path: "sessions/:id", element: <Suspense fallback={<p>Loading…</p>}><SessionView /></Suspense> },
  { path: "inbox/approvals", element: <ApprovalsView /> },
  { path: "inbox/escalations", element: <EscalationsView /> },
  { path: "agents", element: <AgentsView /> },
  { path: "events", element: <EventsView /> },
  { path: "settings", element: <SettingsView /> },
  { path: "*", element: <NotFoundView /> },
],
```

Run:

```bash
npx vitest run tests/component/events.spec.tsx
npm run typecheck
npx vite build --config vite.react.config.ts
```

Expected: PASS and build succeeds.

- [ ] **Step 6: Commit checkpoint**

Only if authorized.

---

### Task 17: Cutover and Remove Vue

**Files:**
- Modify: `webui/index.html`
- Modify: `webui/package.json`
- Modify: `webui/vite.config.ts`
- Modify: `webui/vitest.config.ts`
- Delete: `webui/react.html`
- Delete: `webui/vite.react.config.ts`
- Delete: `webui/src/App.vue`, `src/components/`, `src/views/`, `src/stores/`, `src/lib/`, `src/main.ts`, `src/router.ts`, `src/styles.css`, `src/types.ts`, `src/env.d.ts`
- Delete: `webui/tests/unit/`, `tests/component/*.spec.ts`, `tests/e2e/`, `tests/setup.ts`

**Interfaces:**
- Consumes: React app from Tasks 9-16.
- Produces: default `npm run dev`/`npm run build` serve the React app; Vue dependencies and sources removed.

- [ ] **Step 1: Switch the HTML entry**

Replace `index.html`:

```html
<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <meta name="referrer" content="no-referrer" />
    <meta name="description" content="ACP Prod independent web console" />
    <title>ACP Prod WebUI</title>
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/src/app/main.tsx"></script>
  </body>
</html>
```

- [ ] **Step 2: Finalize configs**

`vite.config.ts`:

```ts
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  base: "/",
  define: {
    __APP_VERSION__: JSON.stringify("1.0.0"),
  },
  server: {
    port: 5173,
    proxy: {
      "/v1": {
        target: process.env.ACP_PROD_DEV_URL || "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: "dist",
    sourcemap: true,
    rollupOptions: {
      output: {
        manualChunks: {
          openui: ["@openuidev/react-lang", "@openuidev/react-ui"],
        },
      },
    },
  },
});
```

`vitest.config.ts`:

```ts
import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  define: {
    __APP_VERSION__: JSON.stringify("test"),
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "tests/core/**/*.spec.ts",
      "tests/i18n/**/*.spec.ts",
      "tests/openui/**/*.spec.ts",
      "tests/state/**/*.spec.ts",
      "tests/component/**/*.spec.tsx",
      "tests/contract/**/*.spec.ts",
    ],
    setupFiles: ["tests/setup.react.ts"],
    restoreMocks: true,
  },
});
```

`package.json` scripts and deps:

```json
{
  "scripts": {
    "dev": "vite",
    "build": "tsc --noEmit && vite build",
    "preview": "vite preview",
    "typecheck": "tsc --noEmit",
    "test": "vitest run",
    "test:unit": "mkdir -p acceptance && vitest run --reporter=json --outputFile=acceptance/vitest.json",
    "test:e2e": "mkdir -p acceptance && playwright test",
    "acceptance": "node tools/acceptance.mjs"
  },
  "dependencies": {
    "@openuidev/react-headless": "0.20.3",
    "@openuidev/react-lang": "1.3.0",
    "@openuidev/react-ui": "0.20.3",
    "lucide-react": "^0.562.0",
    "react": "^19.2.0",
    "react-dom": "^19.2.0",
    "react-router-dom": "^7.9.6",
    "zod": "^4.1.12",
    "zustand": "^4.5.7"
  },
  "devDependencies": {
    "@playwright/test": "^1.49.1",
    "@testing-library/jest-dom": "^6.9.1",
    "@testing-library/react": "^16.3.0",
    "@testing-library/user-event": "^14.6.1",
    "@types/node": "^22.10.2",
    "@types/react": "^19.2.5",
    "@types/react-dom": "^19.2.3",
    "@vitejs/plugin-react": "^5.0.4",
    "axe-core": "^4.10.3",
    "jsdom": "^25.0.1",
    "typescript": "~5.6.2",
    "vite": "^6.0.3",
    "vitest": "^2.1.8"
  }
}
```

- [ ] **Step 3: Delete Vue sources and tests**

Run:

```bash
cd webui
rm -rf src/App.vue src/components src/views src/stores src/lib src/main.ts src/router.ts src/styles.css src/types.ts
rm -rf tests/unit tests/contract tests/setup.ts
rm -f tests/component/approval-card.spec.ts tests/component/composer.spec.ts tests/component/escalation-card.spec.ts tests/component/turn-block.spec.ts
rm -f react.html vite.react.config.ts
rm -rf dist-react
npm install
```

Expected: `src/` contains `app/`, `core/`, `i18n/`, `openui/`, `state/`, `styles/`; package-lock no longer contains Vue/Pinia/vue-router/@vue.

- [ ] **Step 4: Verify the final app**

Run:

```bash
npm run typecheck
npm test
npm run build
```

Expected: typecheck passes, all tests pass, `dist/` contains `index.html` and `assets/` with hashed files.

- [ ] **Step 5: Verify the embedded build path**

Run:

```bash
cd ..
ls app/webui/dist >/dev/null && echo "embedded dist exists"
```

If `app/webui/dist` is a copy, refresh it with `scripts/build-app.sh` only after the final build; do not edit `app/webui/handler.go`.

- [ ] **Step 6: Commit checkpoint**

Only if authorized.

---

### Task 18: E2E, Fake Server Fixtures, and Language Switch

**Files:**
- Modify: `webui/tools/fake-server.mjs`
- Modify: `webui/playwright.config.ts`
- Modify: `webui/tests/e2e/helpers.ts`
- Create: `webui/tests/e2e/generative.spec.ts`
- Create: `webui/tests/e2e/i18n.spec.ts`
- Port: `tests/e2e/connect.spec.ts`, `sessions.spec.ts`, `turns.spec.ts`, `realtime.spec.ts`, `inbox.spec.ts`, `responsive.spec.ts`

**Interfaces:**
- Consumes: final React app, fake server.
- Produces: E2E coverage for connect, sessions, turns, realtime, inbox, generative UI, i18n, responsive.

- [ ] **Step 1: Add OpenUI turn fixtures to the fake server**

In `simulateTurn`, replace the `const chunks = ...` + `chunks.forEach(...)` block with:

```js
if (text.includes("OPENUI_DEMO")) {
  record.output =
    'root = Card([MarkDownRenderer("Generative UI"), ApprovalCard("ap_1", "permission", "run_tests", "Demo approval", "high")])';
} else if (text.includes("OPENUI_BROKEN")) {
  record.output = "not a program";
} else {
  const chunks = text.includes("XSS")
    ? ['<img src=x onerror="window.__acpXss=1">']
    : ["这是", "模拟的", "流式回复。"];
  chunks.forEach((chunk, index) => {
    setTimeout(() => {
      if (record.status === "cancelled") return;
      record.output += chunk;
      eventEnvelope("turn.output.delta", { index, text: chunk }, sessionId, turnId);
    }, 260 + index * 120);
  });
}
```

Ensure `ap_1` is pending in `createState` (it already is).

- [ ] **Step 2: Update the Playwright config**

`playwright.config.ts`:

```ts
import { defineConfig, devices } from "@playwright/test";

export default defineConfig({
  testDir: "./tests/e2e",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 30_000,
  expect: { timeout: 8_000 },
  reporter: [
    ["list"],
    ["json", { outputFile: "acceptance/playwright.json" }],
  ],
  use: {
    baseURL: "http://127.0.0.1:4173",
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  webServer: {
    command: "node tools/fake-server.mjs --port 4173 --static dist --quiet",
    url: "http://127.0.0.1:4173/healthz",
    reuseExistingServer: false,
    timeout: 30_000,
  },
  projects: [
    { name: "chrome", use: { ...devices["Desktop Chrome"], channel: "chrome" } },
  ],
});
```

- [ ] **Step 3: Update E2E helpers**

`tests/e2e/helpers.ts`:

```ts
import { expect, test, type Page } from "@playwright/test";

export async function connect(page: Page, options: { remember?: boolean } = {}): Promise<void> {
  await page.goto("/");
  await expect(page.getByLabel("Bearer token")).toBeVisible();
  await page.getByLabel("Bearer token").fill("demo-token");
  if (options.remember) await page.getByRole("checkbox").check();
  await page.getByRole("button", { name: "连接" }).click();
  await expect(page.getByRole("heading", { name: "总览" })).toBeVisible();
}

export async function openSession(page: Page, id: string): Promise<void> {
  await page.goto(`/sessions/${id}`);
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
}
```

- [ ] **Step 4: Write the generative E2E test**

Create `tests/e2e/generative.spec.ts`:

```ts
import { expect, test } from "@playwright/test";
import { connect, openSession } from "./helpers";

test("FR-UI-GEN1 FR-UI-GEN2 FR-UI-GEN3 renders OpenUI, approves from the native strip, and falls back for invalid output", async ({ page }) => {
  await connect(page, { remember: true });
  await openSession(page, "sess_wait");

  await page.getByRole("textbox", { name: "发送" }).fill("OPENUI_DEMO");
  await page.getByRole("button", { name: "发送" }).click();

  await expect(page.getByText("Generative UI")).toBeVisible({ timeout: 10_000 });
  await expect(page.getByTestId("native-actions").getByRole("button", { name: "批准" })).toBeVisible();

  await page.getByTestId("native-actions").getByRole("button", { name: "批准" }).click();
  await expect(page.getByText("ap_1")).toBeHidden({ timeout: 10_000 });

  await page.getByRole("textbox", { name: "发送" }).fill("OPENUI_BROKEN");
  await page.getByRole("button", { name: "发送" }).click();
  await expect(page.getByText("not a program")).toBeVisible({ timeout: 10_000 });
});
```

- [ ] **Step 5: Write the i18n E2E test**

Create `tests/e2e/i18n.spec.ts`:

```ts
import { expect, test } from "@playwright/test";
import { connect } from "./helpers";

test("NFR-UI-I18N1 switches to English and persists the choice", async ({ page }) => {
  await connect(page, { remember: true });
  await page.getByRole("link", { name: "设置" }).click();
  await page.getByRole("combobox", { name: "语言" }).selectOption("en-US");
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();
  await page.reload();
  await expect(page.getByRole("heading", { name: "Settings" })).toBeVisible();
});
```

- [ ] **Step 6: Port the existing E2E specs**

Update each retained spec to the React selectors and the new helpers:

- `connect.spec.ts`: use `connect(page)` and assert the overview heading, identity, logout.
- `sessions.spec.ts`: use the sidebar links and `新建会话` dialog; assert deep link `/sessions/sess_run` reloads.
- `turns.spec.ts`: use the composer `发送` textbox and `发送` button; assert running, cancel, empty-output notice, and no fake text.
- `realtime.spec.ts`: use the topbar connection status; trigger `/__test__/resync` and assert the resync notice/refresh.
- `inbox.spec.ts`: use `/inbox/approvals` and `/inbox/escalations`; approve/deny; reply.
- `responsive.spec.ts`: assert no horizontal scroll at 360/768/1440 and the mobile sidebar drawer.

Keep the original scenario names and `FR-UI-*` comments/titles where possible so the acceptance mapper still finds them. The acceptance mapper reads test titles; do not remove the FR identifiers.

- [ ] **Step 7: Run E2E**

```bash
npm run build
npx playwright test
```

Expected: PASS. If the OpenUI card does not render, check the fake server output string and `detectOpenUI`; use the browser console/page errors to correct the program, not the detection rules.

- [ ] **Step 8: Commit checkpoint**

Only if authorized.

---

### Task 19: Docs, Bundle Gate, and Final Acceptance

**Files:**
- Modify: `webui/README.md`
- Modify: `webui/docs/01-reference-acp-ui.md`
- Modify: `webui/docs/02-requirements.md`
- Modify: `webui/docs/03-architecture.md`
- Modify: `webui/docs/06-ux-design.md`
- Modify: `webui/docs/07-security-ops.md`
- Modify: `webui/docs/08-acceptance.md`
- Modify: `webui/docs/10-risks-decisions.md`
- Modify: `webui/contracts/ui-api-map.md`
- Modify: `webui/DELIVERY.md`
- Modify: `webui/log.md`
- Modify: `webui/index.md`
- Create: `webui/tools/check_bundle.mjs`
- Modify: `webui/tools/acceptance.mjs`

**Interfaces:**
- Consumes: completed app and tests.
- Produces: updated docs chain, bundle gate, and a full acceptance run.

- [ ] **Step 1: Add the bundle gate**

Create `tools/check_bundle.mjs`:

```js
#!/usr/bin/env node
import { readFileSync } from "node:fs";
import path from "node:path";
import { gzipSync } from "node:zlib";

const DIST = path.resolve("dist");
const LIMIT = 350 * 1024;
const html = readFileSync(path.join(DIST, "index.html"), "utf8");
const refs = [...html.matchAll(/(?:src|href)="([^"]+\.js)"/g)].map((match) => match[1]);
const files = [...new Set(refs)].map((ref) => path.join(DIST, ref.replace(/^\//, "")));

let total = 0;
for (const file of files) {
  total += gzipSync(readFileSync(file)).length;
}
console.log(`initial js gzip: ${total} bytes across ${files.length} files (limit ${LIMIT})`);
if (total > LIMIT) {
  console.error("bundle budget exceeded");
  process.exit(1);
}
```

Add to `tools/acceptance.mjs` after the build gate:

```js
const bundle = run("bundle", "node tools/check_bundle.mjs");
```

and include `bundle` in the failure calculation alongside the other gates.

- [ ] **Step 2: Update the docs chain**

Apply these concrete edits:

- `README.md`: replace the Vue/Pinia stack description with React 19 + Vite + Zustand + OpenUI; replace the screen list with the three-pane workbench and the eight routes; add the generative UI toggle and fallback behavior.
- `docs/01-reference-acp-ui.md`: keep the acp-ui interaction reference; add an OpenUI reference section with `@openuidev/react-lang` and `@openuidev/react-ui` versions and the Renderer/prompt model.
- `docs/02-requirements.md`: add `FR-UI-GEN1`, `FR-UI-GEN2`, `FR-UI-GEN3` rows with P0 and W3; keep all existing FR/NFR IDs.
- `docs/03-architecture.md`: replace Vue/Pinia layering with `app/core/i18n/openui/state/styles`; document lazy loading, dual-stack cutover, and the prompt injection pipeline.
- `docs/06-ux-design.md`: keep W-00..W-15 IDs; update W-01/W-02/W-03/W-04/W-05/W-06/W-12/W-15 descriptions to the three-pane workbench, inspector, native action strip, and generative cards.
- `docs/07-security-ops.md`: update the rendering/threat model for React/OpenUI: URL whitelist, no raw HTML, action allowlist, CSP unchanged, token handling unchanged.
- `docs/08-acceptance.md`: add the three GEN rows, E2E-13, the bundle gate, and the updated NFR status (I18N now PASS; COMPAT1/PERF2 remain blocked).
- `docs/10-risks-decisions.md`: add ADR-UI-16..20 exactly as in the spec, including the supersedes notes for ADR-UI-02 and ADR-UI-06.
- `contracts/ui-api-map.md`: add the generative actions to the screen/action map and keep endpoint closure.
- `DELIVERY.md`: replace the v1.0 snapshot with the React/OpenUI snapshot; record test counts and NFR exceptions.
- `log.md`/`index.md`: add the refactor entry and the new spec/plan links.

- [ ] **Step 3: Run the design checker**

```bash
cd ..
uv run --no-project webui/tools/check_design.py
```

Expected: 12/12 PASS. If D4/D5 fail, add the missing acceptance rows; if D6 fails, keep all W-* IDs in `06` and `08`.

- [ ] **Step 4: Run the full acceptance**

```bash
cd webui
npm run typecheck
npm test
npm run build
npx playwright test
node tools/check_bundle.mjs
npm run acceptance
```

Expected: all gates pass; the only documented failures are NFR-UI-COMPAT1 and NFR-UI-PERF2, recorded in `DELIVERY.md`. If `npm run acceptance` runs the real-runtime smoke, it requires `ACP_PROD_BASE_URL` and `ACP_PROD_TOKEN`; skip it when those are absent and say so in the report.

- [ ] **Step 5: Run repository checks**

```bash
cd /Users/mac/hive
make check
make test
```

If `make check` fails because of unrelated existing changes, report the exact failing rule and do not claim a pass.

- [ ] **Step 6: Final commit checkpoint**

Only if authorized:

```bash
git add webui
git commit -m "refactor(webui): rebuild as React 19 + OpenUI generative workbench"
```

---

## Self-Review

### Spec coverage

| Spec section | Task |
| --- | --- |
| React 19 + OpenUI stack | 1, 17 |
| Framework-agnostic core | 2 |
| zh-CN/en-US | 3, 18, 19 |
| Auth/UI stores | 4 |
| Realtime/SSE/events | 5 |
| Domain stores | 6 |
| Detection/prompt injection | 7, 13 |
| OpenUI library/actions/context | 8, 14 |
| Three-pane shell/routing | 9 |
| Connect | 10 |
| Home/attention | 11 |
| Sessions sidebar/create | 12 |
| Chat/composer/turn lifecycle | 13 |
| OpenUI rendering/fallback/action strip | 14 |
| Inspector/inbox | 15 |
| Agents/events/settings | 16 |
| Cutover/removal | 17 |
| E2E/fake fixtures | 18 |
| Bundle gate/docs/acceptance | 19 |

### Placeholder scan

No unfinished placeholder markers remain. Every implementation step includes code or an exact copy/port instruction with a file path.

### Type consistency

- `TurnView` fields used by `TurnBlock` match `src/core/types.ts` (`inputText`, `output`, `thinking`, `tools`, `plan`, `usage`, `error`, `stopReason`, `source`, `queuedAt`).
- `detectOpenUI` returns `{ kind, lang | text }`, consumed by `AssistantMessage`.
- `AcpUiActions` is implemented by `SessionView` and consumed by `acpLibrary` components.
- `createToolProvider` returns a `Record<string, (args: unknown) => Promise<unknown>>`, matching `OpenUIMessage`'s `toolProvider` prop.
- `useInspectorStore` uses `InspectorTab`, shared by `SessionView` and `Inspector`.
- `useAuthStore.getState().client()` returns `ApiClient`, matching `createToolProvider`.


