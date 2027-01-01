import { createTheme, MantineThemeProvider, ScrollArea } from "@mantine/core";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { ThemeProvider } from "../shell/theme";

// Mantine hides a scrollbar `scrollHideDelay` (1 s) after the pointer leaves it or scrolling stops. At 0 a
// capture shows the settled page instead of racing that timer.
const settledScrollbars = createTheme({
  components: {
    ScrollArea: ScrollArea.extend({ defaultProps: { scrollHideDelay: 0 } }),
    ScrollAreaAutosize: ScrollArea.Autosize.extend({ defaultProps: { scrollHideDelay: 0 } }),
  },
});

export function mount(element: ReactNode): void {
  const container = document.getElementById("app");
  if (!container) throw new Error("missing #app");
  createRoot(container).render(
    <ThemeProvider>
      <MantineThemeProvider theme={settledScrollbars}>{element}</MantineThemeProvider>
    </ThemeProvider>
  );
}
