import { Group, Text, Title } from "@mantine/core";
import { type JSX } from "react";

import { formatAge } from "../../shared/presentation.js";
import { useLiveNow } from "../live_time";
import type { AllQuotasView, ProviderView } from "./schema";
import { balanceStaleSince, presentWindow, providerStaleSince } from "./timing";

function QuotaRow({ provider, now }: { provider: ProviderView; now: number }): JSX.Element {
  const reportedWindow = provider.display_windows?.[provider.summary_index ?? 0];
  const balances = provider.balances ?? [];
  const fallback = provider.error_summary || provider.status || "No reading available";
  const staleSince = providerStaleSince(provider, now);
  const balanceSummary = balances
    .map((balance) => {
      const balanceSince = balanceStaleSince(balance, now);
      const value = [balance.label, balance.value].filter(Boolean).join(" ");
      return balanceSince === null ? value : `${value} · Balance stale · ${formatAge((now - balanceSince) / 1000)}`;
    })
    .join(" · ");
  const presentation = reportedWindow ? presentWindow(reportedWindow, now, staleSince !== null) : null;
  const window = presentation?.window ?? null;
  const resetPending = presentation?.resetPending ?? false;

  return (
    <Group justify="space-between" align="baseline" gap="xs">
      <Title order={3} size="sm" fw={600}>
        {provider.label || provider.provider}
      </Title>
      <Text size="sm" c="dimmed">
        {window
          ? [
              reportedWindow.label,
              reportedWindow.used + "% used",
              resetPending
                ? "awaiting updated usage"
                : window.reset_at
                  ? "resets in " + window.reset
                  : "reset time unknown",
            ].join(" · ")
          : balanceSummary || fallback}
        {provider.display.source === "last_success" && " · last successful reading"}
        {staleSince !== null && ` · Data stale · ${formatAge((now - staleSince) / 1000)}`}
      </Text>
    </Group>
  );
}

/** Compact overview rows using the same reset and freshness rules as the full quota board. */
export function QuotaSummary({ view }: { view: AllQuotasView }): JSX.Element {
  const now = useLiveNow();
  if (!view.providers.length) return <Text c="dimmed">No quota accounts configured.</Text>;
  return (
    <>
      {view.providers.map((provider) => (
        <QuotaRow key={provider.provider + ":" + (provider.account_id ?? "")} provider={provider} now={now} />
      ))}
    </>
  );
}
