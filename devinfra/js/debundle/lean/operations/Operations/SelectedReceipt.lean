module

public import Operations.BatchSelection
public import Operations.InstalledStartup
public import Operations.PreparedReadback

public section

namespace EsmSplit.Approaches.Operations.BatchSelection

open CoreJS ModuleFiles

/-- Identify the callback's reinstalled program with the winning plain
installation. The winner stays in Prop: no second application of the batch. -/
theorem selectedReceipt {s : GraphState} {existing moves rows order a}
    (seen : s.inspectBatch existing moves rows order false = .ok a)
    (full : a.resume.get = .ok .allOutcomes)
    {ps input tree w fuel}
    (physical : PreparedReadback.Evidence input s a.parts a.program tree)
    (run : InstalledStartup.Receipt ps input s (PreparedReadback.view s a.parts) tree w fuel) :
    s.FromBatchPlan existing moves rows order false a.parts ∧
    run.program = a.candidate ∧
    ∃ next, Picked s existing moves rows order (.ok (false, next)) ∧
      s.apply (.batch moves rows order) existing = .ok next ∧
      next.parts = a.parts ∧ next.layout.strength = .allOutcomes ∧
      next.layout.installed = run.program := by
  obtain ⟨next, picked, applied, parts, strength⟩ := plain_full seen full
  obtain ⟨built, plan⟩ := GraphState.inspectBatch_parts seen
  have installed := (GraphState.inspectBatch_checked seen).1
  have same := Except.ok.inj (run.installed.symm.trans (physical.installed installed))
  have selected := GraphState.apply_batch_installation applied
  rw [parts, ← built] at selected
  exact ⟨plan, same, next, picked, applied, parts, strength,
    (Except.ok.inj (selected.symm.trans installed)).trans same.symm⟩

end EsmSplit.Approaches.Operations.BatchSelection

end
