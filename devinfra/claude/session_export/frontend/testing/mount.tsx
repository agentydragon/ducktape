import { MantineProvider } from "@mantine/core";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";

const FIXED_NOW = Date.parse("2026-09-30T18:45:00Z");
Date.now = () => FIXED_NOW;

/** The fixture imports `@mantine/core/styles.css` before any component, as `main.tsx` does. */
export function mount(element: ReactNode): void {
  const container = document.getElementById("app");
  if (!container) throw new Error("Visual test page is missing #app");
  createRoot(container).render(<MantineProvider defaultColorScheme="auto">{element}</MantineProvider>);
}
