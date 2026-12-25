import { Group, Text } from "@mantine/core";
import { Money } from "./spend_display";
import type { SpendView } from "./schema";

export function SpendSummary({ view }: { view: SpendView }) {
  const spend = view.spending;
  if (spend.status === "unconfigured") return <Text>Spending allowance is not configured.</Text>;
  if (spend.status === "unavailable") return <Text>Spending totals are unavailable.</Text>;
  if (spend.status === "partial") return <Text>Recorded spending has partial coverage.</Text>;
  const allowance = spend.allowance;
  if (allowance.status === "pending_activation") return <Text>Spending allowance has not started.</Text>;

  const forecast = allowance.forecast;
  return (
    <>
      <Group gap="xl">
        <div>
          <Text size="sm" c="dimmed">
            Available allowance
          </Text>
          <Text size="xl" fw={700}>
            <Money value={allowance.available_minor_units} currency={allowance.currency} />
          </Text>
        </div>
        {forecast.projected_cycle_end_minor_units != null && (
          <div>
            <Text size="sm" c="dimmed">
              Projected at cycle end
            </Text>
            <Text size="xl" fw={700}>
              <Money value={forecast.projected_cycle_end_minor_units} currency={allowance.currency} />
            </Text>
          </div>
        )}
      </Group>
      {forecast.daily_pace_minor_units != null && (
        <Text size="sm">
          Estimated pace <Money value={forecast.daily_pace_minor_units} currency={allowance.currency} /> per day
        </Text>
      )}
      {allowance.note && (
        <Text c="yellow" fw={600} size="sm">
          Allowance needs review. These figures are provisional.
        </Text>
      )}
    </>
  );
}
