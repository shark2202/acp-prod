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
