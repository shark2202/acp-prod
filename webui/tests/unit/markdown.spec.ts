import { describe, expect, it } from "vitest";
import { renderMarkdown, safeHref } from "../../src/lib/markdown";

describe("markdown sanitization", () => {
  it("FR-UI-TURN8 removes script tags", () => {
    const html = renderMarkdown("<script>alert(1)</script>\n\nhello");
    const root = document.createElement("div");
    root.innerHTML = html;
    expect(root.querySelector("script")).toBeNull();
    expect(html).toContain("hello");
  });

  it("FR-UI-TURN8 removes event-handler attributes", () => {
    const html = renderMarkdown('<img src=x onerror="alert(1)">');
    const root = document.createElement("div");
    root.innerHTML = html;
    expect(root.querySelector("img")).toBeNull();
    expect(root.querySelector("[onerror]")).toBeNull();
  });

  it("FR-UI-TURN8 rejects javascript: links", () => {
    const html = renderMarkdown("[click](javascript:alert(1))");
    const root = document.createElement("div");
    root.innerHTML = html;
    expect(root.querySelector("a")?.getAttribute("href") ?? null).toBeNull();
    expect(html).not.toContain("javascript:");
  });

  it("FR-UI-TURN8 renders safe markdown", () => {
    const html = renderMarkdown("**bold** `code`\n\n- one\n- two");
    expect(html).toContain("<strong>bold</strong>");
    expect(html).toContain("<code>code</code>");
    expect(html).toContain("<li>one</li>");
  });

  it("NFR-UI-SEC1 safeHref only allows http/https/mailto", () => {
    expect(safeHref("https://example.com")).toBe("https://example.com");
    expect(safeHref("mailto:a@example.com")).toBe("mailto:a@example.com");
    expect(safeHref("javascript:alert(1)")).toBeNull();
    expect(safeHref("data:text/html,xxx")).toBeNull();
  });
});
