import { useEffect, useRef } from "react";
import type { ActionEvent } from "@openuidev/react-lang";
import type { TurnView } from "../../../core/types";
import { TurnBlock } from "./TurnBlock";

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
