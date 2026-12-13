import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import type { BindingStateKind } from "../ui/status_mark";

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
export function bindingState(binding: PolicyBinding, sets: ReadonlyMap<string, PolicySet>): BindingState {
  const conditions = binding.status?.conditions ?? [];
  const diagnostics = binding.egressDiagnostics;
  const egressNotes = diagnostics
    ? diagnostics.resolvedSets
        .filter((entry) => {
          const set = sets.get(entry.identity?.name ?? "");
          return entry.ruleIndices.length > 0 && matchesPolicySetVersion(entry, set);
        })
        .map((set) => `PolicySet ${set.identity?.name}: ${set.ruleIndices.length} egress rules resolve`)
    : ["Egress catalog diagnostics unavailable"];
  const refusals = [
    ...(
      diagnostics?.missingSets.filter((name) => !sets.has(name)) ??
      (binding.spec?.policySets ?? []).filter((name) => !sets.has(name))
    ).map((name) => `PolicySet ${name} is missing`),
    ...(
      diagnostics?.invalidSets.filter((entry) =>
        matchesPolicySetVersion(entry, sets.get(entry.identity?.name ?? ""))
      ) ?? []
    ).map((set) => `PolicySet ${set.identity?.name}: ${set.reason}`),
    ...conditions
      .filter((condition) => condition.status === "False" && condition.observedGeneration === binding.generation)
      .map((condition) => `${condition.type}: ${condition.message || condition.reason}`),
  ];
  if (refusals.length > 0)
    return { kind: "refused", title: "Binding has issues", reasons: [...refusals, ...egressNotes] };
  const waiting = [
    ...(!diagnostics && conditions.length === 0 ? ["No current binding diagnostics"] : []),
    ...(diagnostics
      ? (binding.spec?.policySets ?? [])
          .filter((name) => {
            const set = sets.get(name);
            return (
              (!set && !diagnostics.missingSets.includes(name)) ||
              (set &&
                !diagnostics.resolvedSets.some(
                  (entry) => entry.identity?.name === name && matchesPolicySetVersion(entry, set)
                ) &&
                !diagnostics.invalidSets.some(
                  (entry) => entry.identity?.name === name && matchesPolicySetVersion(entry, set)
                ))
            );
          })
          .map((name) => `PolicySet ${name}: egress resolution unavailable for this version`)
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
