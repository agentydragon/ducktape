import { MantineProvider } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { HashRouter } from "react-router";

import { createPropsQueryClient } from "../src/lib/queryClient";
import { RunModalContext } from "../src/lib/runModalContext";

/** Mounts `element` in `#shot`, the part of the page the specs capture, inside the app's providers. */
export function mount(element: ReactNode, wrapperClassName?: string): void {
  const app = document.getElementById("app");
  if (!app) throw new Error("missing #app");
  createRoot(app).render(
    <QueryClientProvider client={createPropsQueryClient()}>
      <MantineProvider defaultColorScheme="auto">
        <HashRouter>
          <RunModalContext.Provider value={{ open: () => undefined }}>
            <div className={wrapperClassName}>
              <div id="shot">{element}</div>
            </div>
          </RunModalContext.Provider>
        </HashRouter>
      </MantineProvider>
    </QueryClientProvider>
  );
}
