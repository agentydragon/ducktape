import type { PolicyBinding, PolicySet } from "../../../policy/api/policy_service_pb";
import type { BindingStateKind } from "../ui/status_mark";
import { matchesPolicySetReference } from "./metadata";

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
  const references = binding.spec?.policySetRefs ?? [];
  const diagnostics = binding.egressDiagnostics;
  const egressNotes = diagnostics
    ? diagnostics.resolvedSets
        .filter((entry) => {
          const name = entry.identity?.name ?? "";
          const set = sets.get(name);
          return (
            entry.ruleIndices.length > 0 &&
            references.some((reference) => reference.name === name && reference.uid === entry.identity?.uid) &&
            matchesPolicySetVersion(entry, set)
          );
        })
        .map((set) => `PolicySet ${set.identity?.name}: ${set.ruleIndices.length} egress rules resolve`)
    : ["Egress catalog diagnostics unavailable"];
  const missingSets = diagnostics
    ? diagnostics.missingSets.filter(
        (name) => references.some((reference) => reference.name === name) && !sets.has(name)
      )
    : references.filter((reference) => !sets.has(reference.name)).map((reference) => reference.name);
  const refusals = [
    ...(references.length === 0 ? ["PolicyBinding has no pinned PolicySet references"] : []),
    ...references.flatMap((reference) => {
      if (!reference.name) return ["PolicyBinding has an empty PolicySet reference"];
      const set = sets.get(reference.name);
      if (!reference.uid) return [`PolicySet ${reference.name} reference has no UID`];
      if (set && !matchesPolicySetReference(reference, set)) {
        return [`PolicySet ${reference.name} was recreated; explicitly rebind the current PolicySet UID`];
      }
      return [];
    }),
    ...missingSets.map((name) => `PolicySet ${name} is missing`),
    ...(
      diagnostics?.invalidSets.filter((entry) => {
        const name = entry.identity?.name ?? "";
        const set = sets.get(name);
        return (
          references.some((reference) => reference.name === name && reference.uid === entry.identity?.uid) &&
          matchesPolicySetVersion(entry, set)
        );
      }) ?? []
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
      ? references
          .filter((reference) => {
            const { name } = reference;
            const set = sets.get(name);
            if (!reference.uid) return false;
            if (!set) return !diagnostics.missingSets.includes(name);
            if (!matchesPolicySetReference(reference, set)) return false;
            return (
              !diagnostics.resolvedSets.some(
                (entry) =>
                  entry.identity?.name === name &&
                  entry.identity?.uid === reference.uid &&
                  matchesPolicySetVersion(entry, set)
              ) &&
              !diagnostics.invalidSets.some(
                (entry) =>
                  entry.identity?.name === name &&
                  entry.identity?.uid === reference.uid &&
                  matchesPolicySetVersion(entry, set)
              )
            );
          })
          .map(({ name }) => `PolicySet ${name}: egress resolution unavailable for this version`)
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
