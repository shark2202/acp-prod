import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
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
  it("sends on Enter", async () => {
    const { onSend } = setup();
    const textarea = screen.getByRole("textbox");
    fireEvent.change(textarea, { target: { value: "hello" } });
    await act(async () => {
      fireEvent.keyDown(textarea, { key: "Enter", code: "Enter" });
    });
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
