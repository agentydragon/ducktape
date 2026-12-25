import { Group, Stack, Text, Title } from "@mantine/core";
import type { JSX } from "react";

import { BINDING_GRANT_HELP, BindingsTable } from "../policy/table";
import { usePolicyResources } from "../policy/watch";
import { HelpTooltip } from "../../../../util/frontend/help_tooltip";
import type { Identity } from "../../../proto/identity_pb";
import { LastSeen } from "../ui/last_seen";
import { Placeholder } from "../ui/placeholder";

/** Observe the policy resources naming the currently live, bound Identity. */
export function CallerGrants({ identity }: { identity: Identity }): JSX.Element {
  const policy = usePolicyResources({ case: "identityUid", value: identity.uid }, identity.uid);
  // The selector is fixed, so the policy watch always has a status.
  const status = policy.status!;
  return (
    <Stack component="section" aria-label={`Grants for ${identity.name}`} gap="sm" py="sm">
      <Title order={5}>Grants for {identity.name}</Title>
      <Text size="sm" c="dimmed">
        Policy bindings shared by clients and workloads using this Identity. Kubernetes RBAC is not included.
      </Text>
      {!policy.resources && (
        <Placeholder waitingFor={status.name} since={status.connection.since} shape="rows" count={2} />
      )}
      {policy.resources && (
        <LastSeen status={status}>
          <Stack gap="sm">
            <Group gap={4}>
              <Title order={6}>Bindings</Title>
              <HelpTooltip topic="Bindings" description={BINDING_GRANT_HELP} />
            </Group>
            <BindingsTable bindings={policy.resources.bindings} policySets={policy.resources.sets} onRevoke={null} />
          </Stack>
        </LastSeen>
      )}
    </Stack>
  );
}
