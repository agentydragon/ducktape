import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Text } from "@mantine/core";
import type { JSX } from "react";

import type { PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import { identityPath } from "../references/paths";
import { PillGroup } from "../ui/pill_group/group";
import { useNow } from "../ui/time_ago";
import { type EgressRuleResolution, hasVisibleEgressResolution, policySetsByUid } from "./metadata";
import { PolicySetBadge, type SetBinding } from "./set_badge";
import { matchesPolicySetVersion } from "./state";

export function identityBindingsPath(name: string, binding?: string): string {
  const query = new URLSearchParams({ tab: "bindings" });
  if (binding) query.set("binding", binding);
  return `${identityPath(name)}?${query}`;
}

type EgressResolution =
  { kind: "resolved"; ruleIndices: number[] } | { kind: "invalid"; reason: string } | { kind: "unavailable" };

function bindingEgressResolution(binding: PolicyBinding, policySet: PolicySet): EgressResolution {
  const diagnostics = binding.egressDiagnostics;
  if (!diagnostics) return { kind: "unavailable" };
  const invalid = diagnostics.invalidSets.find((entry) => matchesPolicySetVersion(entry, policySet));
  if (invalid) return { kind: "invalid", reason: invalid.reason };
  const resolved = diagnostics.resolvedSets.find((entry) => matchesPolicySetVersion(entry, policySet));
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

/** A known set that current bindings reference, as the Identity's policy views show it. */
export interface BoundSet {
  name: string;
  policySet: PolicySet;
  /** The unexpired bindings that reference it, in name order. */
  bindings: SetBinding[];
  egressResolution: (index: number) => EgressRuleResolution;
  /** A problem with the set's egress rules. */
  diagnostic: string | undefined;
  /** When its last binding expires; null while one never does. */
  expiry: number | null;
}

/** The known sets that the unexpired bindings reference, in name order. */
export function boundSets(
  identityName: string,
  bindings: readonly PolicyBinding[],
  sets: readonly PolicySet[],
  now: number
): BoundSet[] {
  const setsByUid = policySetsByUid(sets);
  const bindingsBySet = new Map<PolicySet, (SetBinding & { binding: PolicyBinding })[]>();
  for (const binding of bindings) {
    const name = binding.identity?.name;
    const spec = binding.spec;
    if (!name || !spec) continue;
    const expiry = spec.expiresAt ? timestampDate(spec.expiresAt).getTime() : null;
    if (expiry !== null && expiry <= now) continue;
    const contributor = { name, expiry, binding, href: identityBindingsPath(identityName, name) };
    for (const uid of new Set(spec.policySetRefs.map((reference) => reference.uid))) {
      const policySet = setsByUid.get(uid);
      if (!policySet) continue;
      const contributors = bindingsBySet.get(policySet) ?? [];
      contributors.push(contributor);
      bindingsBySet.set(policySet, contributors);
    }
  }
  return [...bindingsBySet]
    .map(([policySet, contributors]): BoundSet => {
      const resolution = aggregateEgressResolution(
        contributors.map(({ binding }) => binding),
        policySet
      );
      // The set stays bound until its last binding expires.
      const expires = Math.max(...contributors.map(({ expiry }) => expiry ?? Infinity));
      return {
        name: policySet.identity?.name ?? "",
        policySet,
        bindings: contributors
          .sort((a, b) => a.name.localeCompare(b.name))
          .map(({ name, expiry, href }) => ({ name, expiry, href })),
        egressResolution: (index) =>
          resolution.kind === "unavailable"
            ? "unavailable"
            : resolution.kind === "resolved" && resolution.ruleIndices.includes(index)
              ? "resolves"
              : "refused",
        diagnostic:
          resolution.kind === "invalid" && (policySet.spec?.grants ?? []).some(hasVisibleEgressResolution)
            ? `Egress rules are invalid for the active bindings that reference this set. ${resolution.reason}`
            : undefined,
        expiry: expires === Infinity ? null : expires,
      };
    })
    .sort((a, b) => a.name.localeCompare(b.name));
}

/** A bound set's badge, or with `link`, its name as a link; either opens its details. */
export function BoundSetBadge({ set, link = false }: { set: BoundSet; link?: boolean }): JSX.Element {
  return (
    <PolicySetBadge
      name={set.name}
      policySet={set.policySet}
      egressResolution={set.egressResolution}
      diagnostic={set.diagnostic}
      expiry={link ? undefined : set.expiry}
      bindings={set.bindings}
      link={link}
    />
  );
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
  const bound = boundSets(identityName, bindings, sets, useNow());
  if (bound.length === 0) {
    return (
      <Text size="sm" c="dimmed">
        No policy sets are currently bound to this identity.
      </Text>
    );
  }
  return (
    <PillGroup listLabel="Effective policy sets">
      {bound.map((set) => (
        <li key={set.name} style={{ minWidth: 0, maxWidth: "100%" }}>
          <BoundSetBadge set={set} />
        </li>
      ))}
    </PillGroup>
  );
}
