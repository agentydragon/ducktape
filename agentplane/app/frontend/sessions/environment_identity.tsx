import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Alert, Stack, Table, Text, Title } from "@mantine/core";
import type { JSX } from "react";

import type { PolicyBinding } from "../../../policy/v1/policy_service_pb";
import { Disclosure, DisclosureBody } from "../../../../util/frontend/disclosure";
import { BindingsTable } from "../policy/table";
import { useIdentities, usePolicyResources } from "../policy/watch";
import { TimeAgo, useNow } from "../ui/time_ago";

function BoundPolicySets({ bindings }: { bindings: PolicyBinding[] }): JSX.Element {
  const now = useNow();
  const expiriesBySet = new Map<string, Set<number | null>>();
  for (const { spec } of bindings) {
    if (!spec) continue;
    const expiry = spec.expiresAt ? timestampDate(spec.expiresAt).getTime() : null;
    for (const name of spec.policySets) {
      const expiries = expiriesBySet.get(name) ?? new Set<number | null>();
      expiries.add(expiry);
      expiriesBySet.set(name, expiries);
    }
  }
  if (expiriesBySet.size === 0) {
    return (
      <Text size="sm" c="dimmed">
        No policy sets are bound to this identity.
      </Text>
    );
  }
  return (
    <Table aria-label="Bound policy sets">
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Policy set</Table.Th>
          <Table.Th>Binding expiry</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {[...expiriesBySet]
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([name, expiries]) => (
            <Table.Tr key={name}>
              <Table.Th scope="row" fw={500} style={{ overflowWrap: "anywhere" }}>
                {name}
              </Table.Th>
              <Table.Td>
                {[...expiries]
                  .sort((a, b) => (a ?? Infinity) - (b ?? Infinity))
                  .map((expiry) => (
                    <Text key={expiry ?? "none"} size="sm" c={expiry !== null && expiry <= now ? "red" : "dimmed"}>
                      {expiry === null ? (
                        "No expiry"
                      ) : (
                        <>
                          {expiry <= now ? "Expired" : "Expires"} <TimeAgo value={expiry} />
                        </>
                      )}
                    </Text>
                  ))}
              </Table.Td>
            </Table.Tr>
          ))}
      </Table.Tbody>
    </Table>
  );
}

/** Read-only identity and grants attached to the selected Sandbox. */
export function EnvironmentIdentity({
  identityName,
}: {
  /** Undefined while the environment is unavailable, null when its descriptor says it has no identity. */
  identityName: string | null | undefined;
}): JSX.Element {
  if (identityName === undefined) return <Text role="status">Loading environment identity…</Text>;
  if (identityName === null) {
    return (
      <Stack component="section" aria-label="Environment identity" gap="xs">
        <Title order={5}>Identity</Title>
        <Text size="sm" c="dimmed">
          No identity is assigned to this environment.
        </Text>
      </Stack>
    );
  }
  return <NamedEnvironmentIdentity identityName={identityName} />;
}

function NamedEnvironmentIdentity({ identityName }: { identityName: string }): JSX.Element {
  const identityState = useIdentities();
  const identity = identityState.identities?.find((item) => item.identity?.name === identityName);
  const policyState = usePolicyResources(
    identity ? { case: "identity", value: identityName } : undefined,
    identity?.identity?.uid
  );

  return (
    <Stack component="section" aria-label="Environment identity" gap="xs">
      <Title order={5}>Identity</Title>
      {identityState.error ? (
        <Alert color="red" role="alert" title="Could not load the environment identity">
          {identityState.error}
        </Alert>
      ) : !identityState.identities ? (
        <Text role="status">Loading identity {identityName}…</Text>
      ) : !identity ? (
        <Alert color="red" role="alert" title="Environment identity is missing">
          Identity {identityName} is no longer available.
        </Alert>
      ) : policyState.error ? (
        <Alert color="red" role="alert" title="Could not load identity bindings">
          {policyState.error}
        </Alert>
      ) : !policyState.resources ? (
        <Text role="status">Loading bindings for {identityName}…</Text>
      ) : (
        <>
          <Text size="sm">
            {identityName}
            {identity.spec?.description ? ` · ${identity.spec.description}` : ""}
          </Text>
          <BoundPolicySets bindings={policyState.resources.bindings} />
          {policyState.resources.bindings.length > 0 && (
            <Disclosure summary="Binding details" key={identity.identity?.uid}>
              <DisclosureBody>
                <BindingsTable
                  bindings={policyState.resources.bindings}
                  policySets={policyState.resources.sets}
                  onRevoke={null}
                  subjectKind="identity"
                />
              </DisclosureBody>
            </Disclosure>
          )}
        </>
      )}
    </Stack>
  );
}
