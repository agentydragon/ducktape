import { Container, MantineProvider } from "@mantine/core";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";

// The time the Python-built data was observed.
const FIXED_NOW = Date.parse("2026-10-15T00:00:00Z");
Date.now = () => FIXED_NOW;

/**
 * Mounts `element` in the dashboard's content column at `search`.
 *
 * The runner asks for reduced motion, so disclosures and tooltips open at once.
 */
export function mount(element: ReactNode, search = window.location.search): void {
  history.replaceState(null, "", search || window.location.pathname);
  const app = document.getElementById("app");
  if (!app) throw new Error("missing #app");
  createRoot(app).render(
    <MantineProvider defaultColorScheme="auto" theme={{ respectReducedMotion: true }}>
      <BrowserRouter>
        <Container component="main" size="lg" py="xl">
          {element}
        </Container>
      </BrowserRouter>
    </MantineProvider>
  );
}
