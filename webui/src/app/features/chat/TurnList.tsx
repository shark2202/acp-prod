import { useEffect, useRef } from "react";
import { TurnBlock } from "./TurnBlock";
import type { TurnView } from "../../../core/types";

export function TurnList({ turns }: { turns: TurnView[] }) {
  const endRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    endRef.current?.scrollIntoView?.({ block: "end" });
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
