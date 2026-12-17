module

public import Operations.JointPlacementMachine
public import EsmSplit.CoreJS.Schedule

public section

namespace EsmSplit.Approaches.Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Recover evaluator agreement on the full rows from the same checked tail. -/
theorem Saved.extendRuns {worlds : World → Prop} {work : MachineFamily.Prepared p q}
    (cert : Saved worlds work)
    (eval : ∀ w, worlds w → ∀ d n, runUnits n work.left
      (linkState w d work.pair.before.ready) = runUnits n work.right
      (linkState w d work.pair.before.ready)) :
    ∀ w, worlds w → ∀ d n,
      runUnits n work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits n work.rows.after.units (linkState w d work.pair.before.ready) := by
  let us := work.rows.before.units
  let vs := work.rows.after.units
  intro w hw d n
  have tail := cert.prefixLift.schedule.tail.same
  have ran := eval w hw d n
  rw [work.left_active, work.right_active, work.rows.before.active_eq, work.rows.after.active_eq] at ran
  rw [work.rows.before.active_eq, work.rows.after.active_eq] at tail
  change runUnits n us _ = runUnits n vs _
  rw [← List.take_append_drop work.count us, ← List.take_append_drop work.count vs,
    runUnits_append, runUnits_append, runUnits_same n tail, M.bind_apply, M.bind_apply, ran]

/-- Extend a checked exchange to the full linked rows in both interpreters.
The original first machine step is checked even when the active prefix agrees. -/
def finishFor (worlds : World → Prop) (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    (eval : ∀ w, worlds w → ∀ d n, runUnits n work.left
      (linkState w d work.pair.before.ready) = runUnits n work.right
      (linkState w d work.pair.before.ready))
    (machine : MachineFamily.PrefixRuns worlds work.pair.before.ready work.left work.right) :
    Option (PLift (MachineFamily.CheckedFor worlds p q ∧ ∀ w, worlds w → ∀ d n,
      runUnits n work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits n work.rows.after.units (linkState w d work.pair.before.ready))) := do
  let cert ← finishMachineFor worlds work saved machine
  return ⟨⟨cert.checked, cert.extendRuns eval⟩⟩

end EsmSplit.Approaches.Operations.JointPlacement

end
