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
