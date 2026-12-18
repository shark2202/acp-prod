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
