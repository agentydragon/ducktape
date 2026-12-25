import { Badge, Group, Title } from "@mantine/core";
import { type JSX } from "react";

import type { AllQuotasView } from "./schema";
import { QuotaBoard } from "./board";
import {
  streamIsHealthyCurrent,
  streamStatusLabel,
  type StreamHealth,
  type StreamConnection,
} from "../../dashboard/frontend/event_stream";

export function Dashboard({
  quotas,
  now,
  error,
  connecting,
  stopped,
  embedded = false,
  health = null,
  connection,
}: {
  quotas: AllQuotasView | null;
  now: number;
  error: string | null;
  connecting: boolean;
  stopped: boolean;
  embedded?: boolean;
  health?: StreamHealth | null;
  connection?: StreamConnection;
}): JSX.Element {
  const Region = embedded ? "section" : "main";
  const activeConnection = connection ?? (connecting ? "connecting" : stopped ? "reconnecting" : "connected");
  const statusLabel = streamStatusLabel(
    { view: quotas, connection: activeConnection, error, health, revision: 0 },
    "Quota"
  );
  return (
    <Region id="app" className="aiquota-scope aiquota-page">
      {embedded ? (
        <Group justify="space-between" mb="sm">
          <Title order={2} size="h3">
            AI quota
          </Title>
          <Badge
            color={
              streamIsHealthyCurrent({ view: quotas, connection: activeConnection, error, health, revision: 0 })
                ? "teal"
                : "gray"
            }
            variant="dot"
            aria-live="polite"
          >
            {statusLabel}
          </Badge>
        </Group>
      ) : (
        <header className="aiquota-page-heading">
          <Title order={1}>AI quota</Title>
          <div className="aiquota-page-status">
            <span className="aiquota-connection" role="status">
              {statusLabel}
            </span>
          </div>
        </header>
      )}
      {(stopped || error) && (
        <p className="aiquota-connection-help">
          The last quota view remains visible while the browser retries the live stream; a closed stream is restarted
          automatically. Data freshness is shown on each provider.
        </p>
      )}
      {error && <p className="aiquota-notice">{error}</p>}
      {health && health.status !== "healthy" && (
        <p className="aiquota-connection-help" role="status">
          {health.source ? `${health.source}: ` : ""}
          {health.detail}
          {health.observed_at ? ` · Observed ${new Date(health.observed_at).toLocaleString()}` : ""}
        </p>
      )}
      {quotas ? (
        <QuotaBoard quotas={quotas} now={now} />
      ) : (
        <p className="aiquota-empty">
          {health?.waiting
            ? "Waiting for the first quota source reading…"
            : error
              ? "No snapshot loaded."
              : "Loading quota data…"}
        </p>
      )}
    </Region>
  );
}
