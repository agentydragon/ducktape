import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Table, Text } from "@mantine/core";
import type { JSX } from "react";

import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import { TimeAgo, useNow } from "../ui/time_ago";

export function identityBindingsPath(name: string): string {
  return `/identities/${encodeURIComponent(name)}?tab=bindings`;
}

/** Shows known sets referenced by current bindings. Actual access is decided by each policy reader. */
export function EffectivePolicySets({ bindings, sets }: { bindings: PolicyBinding[]; sets: PolicySet[] }): JSX.Element {
  const now = useNow();
  const known = new Set(sets.map((set) => set.identity?.name));
  const expiryBySet = new Map<string, number>();
  for (const { spec } of bindings) {
    if (!spec) continue;
    const expiry = spec.expiresAt ? timestampDate(spec.expiresAt).getTime() : Infinity;
    if (expiry <= now) continue;
    for (const name of spec.policySets) {
      // The set stays bound until the last binding to it expires.
      if (known.has(name)) expiryBySet.set(name, Math.max(expiryBySet.get(name) ?? 0, expiry));
    }
  }
  if (expiryBySet.size === 0) {
    return (
      <Text size="sm" c="dimmed">
        No policy sets are currently bound to this identity.
      </Text>
    );
  }
  return (
    <Table aria-label="Effective policy sets">
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Policy set</Table.Th>
          <Table.Th>Expires</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {[...expiryBySet]
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([name, expiry]) => (
            <Table.Tr key={name}>
              <Table.Th scope="row" fw={500} style={{ overflowWrap: "anywhere" }}>
                {name}
              </Table.Th>
              <Table.Td>
                <Text size="sm" c="dimmed">
                  {expiry === Infinity ? "No expiry" : <TimeAgo value={expiry} />}
                </Text>
              </Table.Td>
            </Table.Tr>
          ))}
      </Table.Tbody>
    </Table>
  );
}
