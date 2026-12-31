import { Group, Stack, Text, Title } from "@mantine/core";
import type { JSX } from "react";

import { IdentityLink } from "../references/links";
import { BINDING_GRANT_HELP, BindingsPlaceholder, BindingsTable } from "../policy/table";
import { usePolicyResources } from "../policy/watch";
import { HelpTooltip } from "../../../util/frontend/help_tooltip";
import type { Identity } from "../../proto/identity_pb";
import { LastSeen } from "../ui/last_seen";

/** Observe the policy resources naming the currently live, bound Identity. */
export function CallerGrants({ identity }: { identity: Identity }): JSX.Element {
  const policy = usePolicyResources({ case: "identityUid", value: identity.uid }, identity.uid);
  // The selector is fixed, so the policy watch always has a status.
  const status = policy.status!;
  return (
    <Stack component="section" aria-label={`Grants for ${identity.name}`} gap="sm" py="sm">
      <Title order={5}>
        Grants for <IdentityLink uid={identity.uid} recordedName={identity.name} />
      </Title>
      <Text size="sm" c="dimmed">
        Policy bindings shared by clients and workloads using this Identity. Kubernetes RBAC is not included.
      </Text>
      <Stack gap="sm">
        <Group gap={4}>
          <Title order={6}>Bindings</Title>
          <HelpTooltip topic="Bindings" description={BINDING_GRANT_HELP} />
        </Group>
        {policy.resources ? (
          <LastSeen status={status}>
            <BindingsTable bindings={policy.resources.bindings} policySets={policy.resources.sets} onRevoke={null} />
          </LastSeen>
        ) : (
          <BindingsPlaceholder status={status} />
        )}
      </Stack>
    </Stack>
  );
}
