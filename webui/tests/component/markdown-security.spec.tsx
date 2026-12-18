import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MarkDownRenderer } from "@openuidev/react-ui";

describe("markdown sanitization", () => {
  it("FR-UI-TURN8 removes script tags", () => {
    const { container } = render(<MarkDownRenderer textMarkdown={"<script>alert(1)</script>\n\nhello"} />);
    expect(container.querySelector("script")).toBeNull();
    expect(screen.getByText("hello")).toBeInTheDocument();
  });

  it("FR-UI-TURN8 removes event-handler attributes", () => {
    const { container } = render(<MarkDownRenderer textMarkdown={'<img src=x onerror="alert(1)">'} />);
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("[onerror]")).toBeNull();
  });

  it("FR-UI-TURN8 rejects javascript: links", () => {
    const { container } = render(<MarkDownRenderer textMarkdown="[click](javascript:alert(1))" />);
    const href = container.querySelector("a")?.getAttribute("href") ?? null;
    expect(href === null || !href.includes("javascript:")).toBe(true);
  });

  it("FR-UI-TURN8 renders safe markdown", () => {
    const { container } = render(<MarkDownRenderer textMarkdown={"**bold** `code`\n\n- one\n- two"} />);
    expect(container.querySelector("strong")?.textContent).toBe("bold");
    expect(container.querySelector("code")?.textContent).toBe("code");
    expect(container.querySelectorAll("li")).toHaveLength(2);
  });

  it("NFR-UI-SEC1 keeps raw HTML out of the rendered DOM", () => {
    const { container } = render(
      <MarkDownRenderer textMarkdown={'<iframe src="https://evil.test"></iframe>\n\n<svg onload="alert(1)"></svg>'} />,
    );
    expect(container.querySelector("iframe")).toBeNull();
    expect(container.querySelector("svg")).toBeNull();
  });
});
