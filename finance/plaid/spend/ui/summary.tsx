import { Anchor, Badge, Card, Group, Stack, Text, Title } from "@mantine/core";
import type { MouseEvent } from "react";

import { Money } from "./spend_display";
import type { SpendView } from "./schema";
import type { EventStreamState } from "../../../../dashboard/frontend/event_stream";
import { useSpendData } from "./use_spend_data";

export function SpendSummary({
  stream,
  onNavigate,
}: { stream?: EventStreamState<SpendView>; onNavigate?: () => void } = {}) {
  const { view, connectionState, error, health } = useSpendData({
    activeTab: "spending",
    selectedEstimatePeriodId: null,
    transactionPeriodId: "rolling_30d",
    stream,
  });
  const spend = view?.spending;
  const allowance = spend?.status === "complete" ? spend.allowance : null;
  return (
    <Card component="section" withBorder radius="md" aria-labelledby="spending-summary">
      <Stack gap="sm">
        <Group justify="space-between" align="center">
          <Title id="spending-summary" order={2} size="h3">
            Spending
          </Title>
          <Badge color={connectionState === "Spend source healthy" ? "teal" : "gray"} variant="dot" aria-live="polite">
            {connectionState}
          </Badge>
        </Group>
        {error && <Text role="status">{error}</Text>}
        {allowance?.status === "active" && allowance.note && (
          <Text c="yellow" fw={600} size="sm">
            Allowance needs review. These figures are provisional.
          </Text>
        )}
        {allowance?.status === "active" ? (
          <Group gap="xl">
            <div>
              <Text size="sm" c="dimmed">
                Available allowance
              </Text>
              <Text size="xl" fw={700}>
                <Money value={allowance.available_minor_units} currency={allowance.currency} />
              </Text>
            </div>
            {allowance.forecast.projected_cycle_end_minor_units != null && (
              <div>
                <Text size="sm" c="dimmed">
                  Projected at cycle end
                </Text>
                <Text size="xl" fw={700}>
                  <Money value={allowance.forecast.projected_cycle_end_minor_units} currency={allowance.currency} />
                </Text>
              </div>
            )}
          </Group>
        ) : (
          <Text>
            {spend?.status === "partial"
              ? "Recorded spending has partial coverage."
              : spend?.status === "unavailable"
                ? "Spending totals are unavailable."
                : spend?.status === "unconfigured"
                  ? "Spending allowance is not configured."
                  : allowance?.status === "pending_activation"
                    ? "Spending allowance has not started."
                    : health?.waiting
                      ? "Waiting for the first spending source reading…"
                      : error
                        ? "No spending view loaded."
                        : "Loading spending data…"}
          </Text>
        )}
        {health?.observed_at && (
          <Text size="xs" c="dimmed">
            Source checked {new Date(health.observed_at).toLocaleString()}
          </Text>
        )}
        <Anchor
          href="/spending"
          onClick={(event: MouseEvent<HTMLAnchorElement>) => {
            if (!onNavigate || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
              return;
            event.preventDefault();
            onNavigate();
          }}
        >
          Open spending details
        </Anchor>
      </Stack>
    </Card>
  );
}
