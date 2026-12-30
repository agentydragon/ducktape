/**
 * Mounts one page where the app shell would put it: beneath the topbar, in the content column beside
 * a desktop sidebar's width. A suite supplies the page, the providers it reads and its mock routes.
 * Its fixture imports `@mantine/core/styles.css` first, as `main.tsx` does, so component styles override it.
 * Scenarios about the sidebar or navigation mount the whole app instead (`visual_app.tsx`).
 */
import "../shell/shell.css";

import { ActionIcon, Modal } from "@mantine/core";
import { QueryClientProvider } from "@tanstack/react-query";
import { type JSX, type ReactNode, useMemo, useState } from "react";
import { HashRouter } from "react-router";

import { ConnectionIndicator } from "../shell/connection_indicator";
import { TopbarContext } from "../shell/topbar";
import { useOffScreenChanges } from "../transport/change_views";
import { createAppQueryClient } from "../transport/query";
import { mount } from "./mount";

localStorage.clear();

function TopbarSpinner(): JSX.Element | null {
  return <ConnectionIndicator changes={useOffScreenChanges()} />;
}

function PageFrame({ fullBleed, children }: { fullBleed: boolean; children: ReactNode }): JSX.Element {
  const [title, setTitle] = useState<HTMLElement | null>(null);
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const slots = useMemo(() => ({ title, actions }), [title, actions]);
  const bleed = fullBleed ? " agentplane-shell-fullbleed" : "";
  return (
    <TopbarContext.Provider value={slots}>
      {/* The sidebar is 240px wide, and an overlay at phone width. */}
      <div className="agentplane-shell" style={{ paddingLeft: window.innerWidth <= 560 ? 0 : 240 }}>
        <div className={`agentplane-shell-main${bleed}`}>
          <div className="agentplane-topbar">
            {/* The room of the sidebar toggle, which this frame has no sidebar for. */}
            <ActionIcon variant="subtle" aria-hidden style={{ visibility: "hidden" }} />
            <div className="agentplane-topbar-title" ref={setTitle} />
            <div className="agentplane-topbar-trailing">
              <TopbarSpinner />
              <div className="agentplane-topbar-actions" ref={setActions} />
            </div>
          </div>
          <div className={`agentplane-shell-main-content${bleed}`}>{children}</div>
        </div>
      </div>
    </TopbarContext.Provider>
  );
}

/** Mounts `page` at `route`. A session or thread page is `fullBleed`: it lays out its own height. */
export function mountPage(route: string, page: ReactNode, { fullBleed = false }: { fullBleed?: boolean } = {}): void {
  window.location.hash = route;
  const queryClient = createAppQueryClient();
  mount(
    <QueryClientProvider client={queryClient}>
      <HashRouter>
        <PageFrame fullBleed={fullBleed}>{page}</PageFrame>
      </HashRouter>
    </QueryClientProvider>
  );
}

/** Mounts one Settings tab's content in the dialog's frame. */
export function mountSettingsTab(tab: ReactNode): void {
  mountPage(
    "/",
    <Modal opened onClose={() => undefined} title="Settings" size="xl">
      {tab}
    </Modal>
  );
}
