import type { PolicyBinding, PolicySet } from "../../policy/api/policy_service_pb";
import type { BindingStateKind } from "../ui/status_mark";
import { unsupportedEnvironmentOwner } from "./metadata";

export interface BindingState {
  kind: BindingStateKind;
  title: string;
  reasons: string[];
}

export function matchesPolicySetVersion(
  diagnostic: { identity?: { uid?: string }; generation: bigint },
  policySet: PolicySet | undefined
): boolean {
  return (
    policySet?.identity?.uid !== undefined &&
    policySet.identity.uid !== "" &&
    diagnostic.identity?.uid === policySet.identity.uid &&
    diagnostic.generation === policySet.generation
  );
}

/** Conditions belong to policy readers, and only apply to the binding generation they observed. */
export function bindingState(binding: PolicyBinding, setsByUid: ReadonlyMap<string, PolicySet>): BindingState {
  const conditions = binding.status?.conditions ?? [];
  const uids = [...new Set((binding.spec?.policySetRefs ?? []).map((reference) => reference.uid))];
  const diagnostics = binding.egressDiagnostics;
  const pinnedVersion = (entry: { identity?: { uid?: string }; generation: bigint }) =>
    uids.some((uid) => matchesPolicySetVersion(entry, setsByUid.get(uid)));
  const egressNotes = diagnostics
    ? diagnostics.resolvedSets
        .filter((entry) => entry.ruleIndices.length > 0 && pinnedVersion(entry))
        .map((set) => `PolicySet ${set.identity?.name}: ${set.ruleIndices.length} egress rules resolve`)
    : ["Egress catalog diagnostics unavailable"];
  // Egress diagnostics name a missing set by the UID its reference pins.
  const missingSets = uids.filter(
    (uid) => !setsByUid.has(uid) && (!diagnostics || diagnostics.missingSets.includes(uid))
  );
  const refusals = [
    ...(unsupportedEnvironmentOwner(binding) ? ["Unsupported Environment ownership"] : []),
    ...(uids.length === 0 ? ["PolicyBinding has no pinned PolicySet references"] : []),
    ...missingSets.map((uid) => `No PolicySet has UID ${uid}`),
    ...(diagnostics?.invalidSets.filter(pinnedVersion) ?? []).map(
      (set) => `PolicySet ${set.identity?.name}: ${set.reason}`
    ),
    ...conditions
      .filter((condition) => condition.status === "False" && condition.observedGeneration === binding.generation)
      .map((condition) => `${condition.type}: ${condition.message || condition.reason}`),
  ];
  if (refusals.length > 0)
    return { kind: "refused", title: "Binding has issues", reasons: [...refusals, ...egressNotes] };
  const waiting = [
    ...(!diagnostics && conditions.length === 0 ? ["No current binding diagnostics"] : []),
    ...(diagnostics
      ? uids
          .filter((uid) => {
            const set = setsByUid.get(uid);
            if (!set) return !diagnostics.missingSets.includes(uid);
            return (
              !diagnostics.resolvedSets.some((entry) => matchesPolicySetVersion(entry, set)) &&
              !diagnostics.invalidSets.some((entry) => matchesPolicySetVersion(entry, set))
            );
          })
          .map(
            (uid) =>
              `PolicySet ${setsByUid.get(uid)?.identity?.name ?? uid}: egress resolution unavailable for this version`
          )
      : []),
    ...conditions.flatMap((condition) =>
      condition.status === "Unknown"
        ? [`${condition.type}: ${condition.message || condition.reason}`]
        : condition.observedGeneration !== binding.generation
          ? [
              `${condition.type} judged generation ${condition.observedGeneration || "?"}; the binding is at ${binding.generation}`,
            ]
          : []
    ),
  ];
  if (waiting.length > 0)
    return { kind: "pending", title: "Diagnostics pending", reasons: [...waiting, ...egressNotes] };
  return {
    kind: "ready",
    title: "No binding issues reported",
    reasons: [...egressNotes, ...conditions.map((c) => `${c.type}: ${c.message || c.reason}`)],
  };
}
