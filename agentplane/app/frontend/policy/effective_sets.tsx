import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Group, Text } from "@mantine/core";
import type { JSX } from "react";

import type { PolicyBinding, PolicySet } from "../../../policy/api/policy_service_pb";
import { useNow } from "../ui/time_ago";
import { groupPolicySetReferences, hasVisibleEgressResolution, matchesPolicySetReference } from "./metadata";
import { PolicySetBadge, type SetBinding } from "./set_badge";
import { matchesPolicySetVersion } from "./state";

export function identityBindingsPath(name: string, binding?: string): string {
  const query = new URLSearchParams({ tab: "bindings" });
  if (binding) query.set("binding", binding);
  return `/identities/${encodeURIComponent(name)}?${query}`;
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
export function EffectivePolicySets({
  identityName,
  bindings,
  sets,
}: {
  identityName: string;
  bindings: PolicyBinding[];
  sets: PolicySet[];
}): JSX.Element {
  const now = useNow();
  const byName = new Map(sets.map((set) => [set.identity?.name, set]));
  const bindingsBySet = new Map<string, (SetBinding & { binding: PolicyBinding })[]>();
  for (const binding of bindings) {
    const name = binding.identity?.name;
    const spec = binding.spec;
    if (!name || !spec) continue;
    const expiry = spec.expiresAt ? timestampDate(spec.expiresAt).getTime() : null;
    if (expiry !== null && expiry <= now) continue;
    const contributor = { name, expiry, binding, href: identityBindingsPath(identityName, name) };
    const referencesByName = groupPolicySetReferences(spec.policySetRefs ?? []);
    for (const [setName, reference] of referencesByName) {
      if (
        reference.conflicted ||
        !matchesPolicySetReference({ name: setName, uid: reference.uid }, byName.get(setName))
      )
        continue;
      const contributors = bindingsBySet.get(setName) ?? [];
      contributors.push(contributor);
      bindingsBySet.set(setName, contributors);
    }
  }
  if (bindingsBySet.size === 0) {
    return (
      <Text size="sm" c="dimmed">
        No policy sets are currently bound to this identity.
      </Text>
    );
  }
  return (
    <Group
      component="ul"
      role="list"
      aria-label="Effective policy sets"
      gap="xs"
      m={0}
      p={0}
      style={{ listStyle: "none" }}
    >
      {[...bindingsBySet]
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([name, contributors]) => {
          const policySet = byName.get(name);
          if (!policySet) return null;
          const resolution = aggregateEgressResolution(
            contributors.map(({ binding }) => binding),
            policySet
          );
          const egressLabel = (index: number) =>
            resolution.kind === "unavailable"
              ? "resolution unavailable for this PolicySet version or binding"
              : resolution.kind === "resolved" && resolution.ruleIndices.includes(index)
                ? "resolves for egress"
                : "does not grant egress";
          const diagnostic = policySet.spec?.rules.some((rule) => hasVisibleEgressResolution(rule.type))
            ? resolution.kind === "invalid"
              ? `${resolutionSummary(resolution)} ${resolution.reason}`
              : resolutionSummary(resolution)
            : undefined;
          // The set stays bound until its last binding expires.
          const expires = Math.max(...contributors.map(({ expiry }) => expiry ?? Infinity));
          return (
            <li key={name} style={{ minWidth: 0, maxWidth: "100%" }}>
              <PolicySetBadge
                name={name}
                policySet={policySet}
                egressLabel={egressLabel}
                diagnostic={diagnostic}
                expiry={expires === Infinity ? null : expires}
                bindings={contributors.sort((a, b) => a.name.localeCompare(b.name))}
              />
            </li>
          );
        })}
    </Group>
  );
}
