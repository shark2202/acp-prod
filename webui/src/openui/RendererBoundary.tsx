import { Renderer, type ActionEvent, type Library, type OpenUIError } from "@openuidev/react-lang";
import { Component, type ErrorInfo, type ReactNode, useState } from "react";

class RendererErrorBoundary extends Component<
  { children: ReactNode; onError: () => void },
  { failed: boolean }
> {
  override state = { failed: false };

  static getDerivedStateFromError() {
    return { failed: true };
  }

  override componentDidCatch(_error: Error, _info: ErrorInfo): void {
    this.props.onError();
  }

  override render() {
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
