import "@mantine/core/styles.css";
import "../board.css";
import "../page.css";

import { MantineProvider } from "@mantine/core";
import type { ReactNode } from "react";
import { createRoot } from "react-dom/client";

import { deferred } from "../../../../util/frontend/testing/deferred";
import { useEventStream } from "../../event_stream";
import { App } from "../app";
import { ProviderCard } from "../board";
import { Dashboard } from "../dashboard";
import type { AllQuotasView } from "../schema";

function mount(element: ReactNode): void {
  createRoot(document.getElementById("app")!).render(
    <MantineProvider defaultColorScheme="auto">{element}</MantineProvider>
  );
}

/** The time the Python renderers use, so ages and countdowns match the other surfaces. */
const presentedAt = (quotas: AllQuotasView) => Date.parse(quotas.presentation_at ?? quotas.fetched_at);

function mountDashboard(quotas: AllQuotasView): void {
  mount(<Dashboard quotas={quotas} now={presentedAt(quotas)} error={null} connecting={false} stopped={false} />);
}

/** Mounts the only provider's card at the width it has beside another in the desktop dashboard. */
function mountCard(quotas: AllQuotasView): void {
  mount(
    <div className="aiquota-scope aiquota-board" style={{ width: 508, margin: "0 auto" }}>
      <ProviderCard provider={quotas.providers[0]} now={presentedAt(quotas)} />
    </div>
  );
}

const opened = deferred<FixtureEventSource>();
class FixtureEventSource extends EventTarget {
  static readonly CLOSED = 2;
  readyState = 1;
  onerror: (() => void) | null = null;

  constructor() {
    super();
    opened.resolve(this);
  }

  close(): void {
    this.readyState = FixtureEventSource.CLOSED;
  }
}

function LiveQuota() {
  return <App stream={useEventStream<AllQuotasView>("/api/quota/v1/events")} />;
}

/** Mounts the app at `now` on an event stream that waits for `sendView`. */
function mountLive(now: string): void {
  Date.now = () => Date.parse(now);
  window.EventSource = FixtureEventSource as unknown as typeof EventSource;
  mount(<LiveQuota />);
}

interface QuotaFixture {
  mountDashboard: typeof mountDashboard;
  mountCard: typeof mountCard;
  mountLive: typeof mountLive;
  sendView: (quotas: AllQuotasView) => Promise<void>;
  /** Reports a connection error that the browser retries. */
  interruptStream: () => Promise<void>;
}
declare global {
  interface Window {
    quota: QuotaFixture;
  }
}
window.quota = {
  mountDashboard,
  mountCard,
  mountLive,
  sendView: async (quotas) => {
    (await opened.promise).dispatchEvent(new MessageEvent("view", { data: JSON.stringify(quotas) }));
  },
  interruptStream: async () => (await opened.promise).onerror!(),
};
