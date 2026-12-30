import { Container, MantineProvider } from "@mantine/core";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { MemoryRouter } from "react-router";

// Shortly after the fixtures' latest activity.
Date.now = () => Date.parse("2026-10-28T17:00:00Z");

/** Mounts `element` at `path`. The runner asks for reduced motion, so menus and disclosures open at once. */
export function mount(element: ReactNode, path = "/"): void {
  createRoot(document.getElementById("app")!).render(
    <MantineProvider defaultColorScheme="auto" theme={{ respectReducedMotion: true }}>
      <MemoryRouter initialEntries={[path]}>{element}</MemoryRouter>
    </MantineProvider>
  );
}

/** The full-height frame that `App` puts around each page. */
export function PageFrame({ children }: { children: ReactNode }): ReactNode {
  return (
    <Container fluid p="md" style={{ height: "100dvh", boxSizing: "border-box" }}>
      {children}
    </Container>
  );
}
