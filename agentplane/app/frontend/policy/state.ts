import type { PolicyBinding, PolicySet } from "../../../policy/v1/policy_service_pb";
import type { BindingStateKind } from "../ui/status_mark";

export interface BindingState {
  kind: BindingStateKind;
  title: string;
  reasons: string[];
}

const retiredReaderConditions = new Set(["ActionsReady", "EgressReady"]);

/** Conditions belong to policy readers, and only apply to the binding generation they observed. */
export function bindingState(binding: PolicyBinding, sets: ReadonlyMap<string, PolicySet>): BindingState {
  // Old PolicyService replicas can still send their persisted observations during a rolling update.
  const conditions = (binding.status?.conditions ?? []).filter(
    (condition) => !retiredReaderConditions.has(condition.type)
  );
  const diagnostics = binding.egressDiagnostics;
  const egressNotes = diagnostics
    ? diagnostics.resolvedSets
        .filter((set) => set.ruleIndices.length > 0)
        .map((set) => `PolicySet ${set.identity?.name}: ${set.ruleIndices.length} egress rules resolve`)
    : ["Egress catalog diagnostics unavailable"];
  const refusals = [
    ...(diagnostics?.missingSets ?? (binding.spec?.policySets ?? []).filter((name) => !sets.has(name))).map(
      (name) => `PolicySet ${name} is missing`
    ),
    ...(diagnostics?.invalidSets ?? []).map((set) => `PolicySet ${set.identity?.name}: ${set.reason}`),
    ...conditions
      .filter((condition) => condition.status === "False" && condition.observedGeneration === binding.generation)
      .map((condition) => `${condition.type}: ${condition.message || condition.reason}`),
  ];
  if (refusals.length > 0)
    return { kind: "refused", title: "Binding has issues", reasons: [...refusals, ...egressNotes] };
  const waiting = [
    ...(!diagnostics && conditions.length === 0 ? ["No current binding diagnostics"] : []),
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
