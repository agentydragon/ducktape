// The Haku Console shell with mocked API data. The spec answers the iframe's request with `MOCK_HAKU_UI`.
import { api } from "../client";
import { createMockApi } from "./mock_api";

import { QueryClientProvider } from "@tanstack/react-query";

import { createConsoleQueryClient } from "../query";
import { MantineProvider } from "@mantine/core";
import { Notifications } from "@mantine/notifications";
import { type ReactNode, useEffect } from "react";
import { createRoot } from "react-dom/client";

import { HakuUiEmbed } from "../haku_ui_embed";
import type { ConsoleNavigationView, ConsoleView } from "../routing";
import { ShellChrome, type ShellChromeProps } from "../shell_chrome";
import { hakuTheme } from "../theme";
import "../styles.css";

api.use(createMockApi());

const noop = () => {};
const noopNavigate = (_view: ConsoleNavigationView) => {};
const UI_ORIGIN = "https://haku-ui.test";

function ConsoleFixture({ view }: { view: ConsoleView }) {
  return <HakuUiEmbed uiUrl={`${UI_ORIGIN}/`} launchAvailable view={view} onNavigate={noopNavigate} />;
}

const chromeProps: ShellChromeProps = {
  view: "embed",
  onNavigate: noopNavigate,
  capabilityRequestsOpen: false,
  onCapabilityRequestsOpenChange: noop,
  geolocationApprovals: [],
  screenshotApprovals: [],
  decidingCapabilityRequestIds: [],
  onApproveGeolocation: noop,
  onDenyGeolocation: noop,
  onApproveScreenshot: noop,
  onDenyScreenshot: noop,
  geoGranted: true,
  tracking: true,
  onWithdrawGeolocation: noop,
  screenshotGranted: true,
  sharingScreen: true,
  onWithdrawScreenshot: noop,
  sessionExpiresAt: null,
  sessionExpiringSoon: false,
  onReauthenticate: noop,
};

function CapabilityRequestFixture() {
  useEffect(() => {
    const timeout = window.setTimeout(() => {
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: UI_ORIGIN,
          data: { type: "requestGeolocation", id: "visual-geolocation", options: { enableHighAccuracy: true } },
        })
      );
      window.dispatchEvent(
        new MessageEvent("message", {
          origin: UI_ORIGIN,
          data: { type: "requestScreenshot", id: "visual-screenshot" },
        })
      );
    }, 0);
    return () => window.clearTimeout(timeout);
  }, []);
  return <ConsoleFixture view="embed" />;
}

// The rail's session warning, which only appears inside the last few minutes of the session.
function SessionExpiringFixture() {
  return (
    <div className="haku-console-shell">
      <ShellChrome {...chromeProps} sessionExpiresAt={new Date(Date.now() + 4 * 60_000)} sessionExpiringSoon />
      <main className="haku-shell-content" />
    </div>
  );
}

/** Mounts `element` as `main.tsx` mounts the app. */
function mount(element: ReactNode): void {
  createRoot(document.getElementById("app")!).render(
    <MantineProvider defaultColorScheme="auto" theme={hakuTheme}>
      <Notifications position="top-right" />
      <QueryClientProvider client={createConsoleQueryClient()}>{element}</QueryClientProvider>
    </MantineProvider>
  );
}

const consoleFixture = {
  mountConsole: (view: ConsoleView): void => mount(<ConsoleFixture view={view} />),
  mountCapabilityRequests: (): void => mount(<CapabilityRequestFixture />),
  mountSessionExpiring: (): void => mount(<SessionExpiringFixture />),
};
declare global {
  interface Window {
    hakuConsole: typeof consoleFixture;
  }
}
window.hakuConsole = consoleFixture;
