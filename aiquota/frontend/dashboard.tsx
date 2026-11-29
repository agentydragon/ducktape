/**
 * The standalone dashboard page at aiquota.allegedly.works: a title, the stream status and the board itself.
 *
 * QuotaBoard owns quota rendering; this component supplies the standalone page controls.
 */

import { Title } from "@mantine/core";
import { type JSX } from "react";

import type { AllQuotasView } from "./schema";
import { QuotaBoard } from "./board";

export function Dashboard({
  quotas,
  now,
  error,
  connecting,
  stopped,
}: {
  quotas: AllQuotasView | null;
  now: number;
  error: string | null;
  connecting: boolean;
  stopped: boolean;
}): JSX.Element {
  return (
    <main id="app">
      <header className="aiquota-page-heading">
        <Title order={1}>AI quota</Title>
        <div className="aiquota-page-status">
          <span className="aiquota-connection" role="status">
            {connecting ? "Connecting to live updates…" : error ? "Live updates unavailable" : "Live updates connected"}
          </span>
        </div>
      </header>
      {(stopped || error) && (
        <p className="aiquota-connection-help">
          {stopped
            ? "The stream has closed. A new connection will be started automatically; data freshness is shown on each provider."
            : "The last quota view remains visible. The browser is retrying the live stream; use Reconnect to start a new connection. Data freshness is shown on each provider."}
        </p>
      )}
      {error && <p className="aiquota-notice">{error}</p>}
      {quotas ? (
        <QuotaBoard quotas={quotas} now={now} />
      ) : (
        <p className="aiquota-empty">{error ? "No snapshot loaded." : "Loading quota data…"}</p>
      )}
    </main>
  );
}
