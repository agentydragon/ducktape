import { Badge, Group, Title } from "@mantine/core";
import { type JSX } from "react";

import type { AllQuotasView } from "./schema";
import { QuotaBoard } from "./board";

export function Dashboard({
  quotas,
  now,
  error,
  connecting,
  stopped,
  embedded = false,
}: {
  quotas: AllQuotasView | null;
  now: number;
  error: string | null;
  connecting: boolean;
  stopped: boolean;
  embedded?: boolean;
}): JSX.Element {
  const Region = embedded ? "section" : "main";
  return (
    <Region id="app" className="aiquota-scope aiquota-page">
      {embedded ? (
        <Group justify="space-between" mb="sm">
          <Title order={2} size="h3">
            AI quota
          </Title>
          <Badge color={connecting || error ? "gray" : "teal"} variant="dot" aria-live="polite">
            {connecting ? "Connecting" : error ? "Reconnecting" : "Live updates"}
          </Badge>
        </Group>
      ) : (
        <header className="aiquota-page-heading">
          <Title order={1}>AI quota</Title>
          <div className="aiquota-page-status">
            <span className="aiquota-connection" role="status">
              {connecting
                ? "Connecting to live updates…"
                : error
                  ? "Live updates unavailable"
                  : "Live updates connected"}
            </span>
          </div>
        </header>
      )}
      {(stopped || error) && (
        <p className="aiquota-connection-help">
          {stopped
            ? "The stream has closed. A new connection will be started automatically; data freshness is shown on each provider."
            : "The last quota view remains visible while the browser retries the live stream. Data freshness is shown on each provider."}
        </p>
      )}
      {error && <p className="aiquota-notice">{error}</p>}
      {quotas ? (
        <QuotaBoard quotas={quotas} now={now} />
      ) : (
        <p className="aiquota-empty">{error ? "No snapshot loaded." : "Loading quota data…"}</p>
      )}
    </Region>
  );
}
