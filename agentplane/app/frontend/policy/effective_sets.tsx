import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Button, Stack, Table, Text, Tooltip } from "@mantine/core";
import { type JSX, useEffect, useId, useRef, useState } from "react";

import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import { useCredentialMetadata } from "../egress/credential_watch";
import { matchesPolicySetVersion } from "./state";
import { POLICY_SET_BUTTON_STYLES, PolicySetPreview, PolicySetRules } from "./table";
import { TimeAgo, useNow } from "../ui/time_ago";

export function identityBindingsPath(name: string): string {
  return `/identities/${encodeURIComponent(name)}?tab=bindings`;
}

type EgressResolution =
  { kind: "resolved"; ruleIndices: number[] } | { kind: "invalid"; reason: string } | { kind: "unavailable" };

function bindingEgressResolution(binding: PolicyBinding, policySet: PolicySet): EgressResolution {
  const diagnostics = binding.egressDiagnostics;
  if (!diagnostics) return { kind: "unavailable" };
  const invalid = diagnostics.invalidSets.find(
    (entry) => entry.identity?.name === policySet.identity?.name && matchesPolicySetVersion(entry, policySet)
  );
  if (invalid) return { kind: "invalid", reason: invalid.reason };
  const resolved = diagnostics.resolvedSets.find(
    (entry) => entry.identity?.name === policySet.identity?.name && matchesPolicySetVersion(entry, policySet)
  );
  return resolved ? { kind: "resolved", ruleIndices: [...resolved.ruleIndices] } : { kind: "unavailable" };
}

function sameResolution(left: EgressResolution, right: EgressResolution): boolean {
  if (left.kind !== right.kind) return false;
  if (left.kind === "unavailable" || right.kind === "unavailable") return true;
  if (left.kind === "invalid" && right.kind === "invalid") return left.reason === right.reason;
  return (
    left.kind === "resolved" &&
    right.kind === "resolved" &&
    left.ruleIndices.length === right.ruleIndices.length &&
    left.ruleIndices.every((index, offset) => index === right.ruleIndices[offset])
  );
}

function aggregateEgressResolution(bindings: PolicyBinding[], policySet: PolicySet): EgressResolution {
  const reports = bindings.map((binding) => bindingEgressResolution(binding, policySet));
  const first = reports[0];
  return first && first.kind !== "unavailable" && reports.every((report) => sameResolution(first, report))
    ? first
    : { kind: "unavailable" };
}

function resolutionSummary(resolution: EgressResolution): string {
  if (resolution.kind === "invalid") return "Egress rules are invalid for the active bindings that reference this set.";
  if (resolution.kind === "unavailable") return "Egress resolution unavailable for this PolicySet version or binding.";
  return `${resolution.ruleIndices.length} egress ${resolution.ruleIndices.length === 1 ? "rule" : "rules"} resolve`;
}

/** Shows known sets referenced by current bindings. Actual access is decided by each policy reader. */
export function EffectivePolicySets({ bindings, sets }: { bindings: PolicyBinding[]; sets: PolicySet[] }): JSX.Element {
  const now = useNow();
  const tableId = useId();
  const tableRef = useRef<HTMLTableElement>(null);
  const [openSet, setOpenSet] = useState<string | null>(null);
  const credentials = useCredentialMetadata();
  useEffect(() => {
    if (!openSet) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && event.target instanceof Node && tableRef.current?.contains(event.target)) {
        setOpenSet(null);
      }
    };
    document.addEventListener("keydown", closeOnEscape, true);
    return () => document.removeEventListener("keydown", closeOnEscape, true);
  }, [openSet]);

  const setsByName = new Map(sets.map((set) => [set.identity?.name ?? "", set]));
  const expiryBySet = new Map<string, number>();
  const bindingsBySet = new Map<string, PolicyBinding[]>();
  for (const binding of bindings) {
    const spec = binding.spec;
    if (!spec) continue;
    const expiry = spec.expiresAt ? timestampDate(spec.expiresAt).getTime() : Infinity;
    if (expiry <= now) continue;
    for (const name of new Set(spec.policySets)) {
      if (!setsByName.has(name)) continue;
      expiryBySet.set(name, Math.max(expiryBySet.get(name) ?? 0, expiry));
      const activeBindings = bindingsBySet.get(name) ?? [];
      activeBindings.push(binding);
      bindingsBySet.set(name, activeBindings);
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
    <Table ref={tableRef} aria-label="Effective policy sets">
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Policy set</Table.Th>
          <Table.Th>Expires</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {[...expiryBySet]
          .sort(([left], [right]) => left.localeCompare(right))
          .flatMap(([name, expiry]) => {
            const policySet = setsByName.get(name);
            if (!policySet) return [];
            const resolution = aggregateEgressResolution(bindingsBySet.get(name) ?? [], policySet);
            const selected = openSet === name;
            const detailsId = `${tableId}-${encodeURIComponent(name)}`;
            const egressLabel = (index: number) =>
              resolution.kind === "unavailable"
                ? "resolution unavailable for this PolicySet version or binding"
                : resolution.kind === "invalid"
                  ? "does not grant egress"
                  : resolution.ruleIndices.includes(index)
                    ? "resolves for egress"
                    : "does not grant egress";
            const rows = [
              <Table.Tr key={name}>
                <Table.Th scope="row" fw={500} style={{ overflowWrap: "anywhere" }}>
                  <Tooltip
                    label={
                      <Stack gap={2}>
                        <PolicySetPreview policySet={policySet} egressLabel={egressLabel} />
                        {policySet.spec?.rules.some((rule) => rule.type === "egress") && (
                          <Text size="xs" c="dimmed">
                            {resolutionSummary(resolution)}
                          </Text>
                        )}
                      </Stack>
                    }
                    withArrow
                    multiline
                    w={360}
                    disabled={selected}
                    events={{ hover: true, focus: true, touch: false }}
                  >
                    <Button
                      size="compact-sm"
                      variant="subtle"
                      px={4}
                      styles={POLICY_SET_BUTTON_STYLES}
                      aria-expanded={selected}
                      aria-controls={selected ? detailsId : undefined}
                      onClick={() => setOpenSet((current) => (current === name ? null : name))}
                    >
                      {name}
                    </Button>
                  </Tooltip>
                </Table.Th>
                <Table.Td>
                  <Text size="sm" c="dimmed">
                    {expiry === Infinity ? "No expiry" : <TimeAgo value={expiry} />}
                  </Text>
                </Table.Td>
              </Table.Tr>,
            ];
            if (selected) {
              rows.push(
                <Table.Tr key={`${name}-rules`}>
                  <Table.Td colSpan={2}>
                    <Stack
                      id={detailsId}
                      role="region"
                      aria-label={`Rules for ${name}`}
                      gap="sm"
                      style={{ userSelect: "text" }}
                    >
                      {policySet.spec?.rules.some((rule) => rule.type === "egress") && (
                        <Text size="xs" c="dimmed">
                          {resolutionSummary(resolution)}. Egress diagnostics do not verify credentials, proxy
                          propagation, or access for a particular request.
                        </Text>
                      )}
                      {resolution.kind === "invalid" && (
                        <Text size="sm" c="red">
                          {resolution.reason}
                        </Text>
                      )}
                      <PolicySetRules policySet={policySet} credentials={credentials} egressLabel={egressLabel} />
                    </Stack>
                  </Table.Td>
                </Table.Tr>
              );
            }
            return rows;
          })}
      </Table.Tbody>
    </Table>
  );
}
