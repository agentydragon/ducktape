module

public import Operations.MachineSchedule
public import EsmSplit.CoreJS.Schedule

public section

namespace EsmSplit.Approaches.Operations.JointPlacement

open CoreJS CoreJS.LinkedBehavior

/-- Extend a checked exchange to the full linked rows in both interpreters.
The original first machine step is checked even when the active prefix agrees. -/
def finishFor (worlds : World → Prop) (work : MachineFamily.Prepared p q)
    (saved : Thunk (Option (PLift (MachineFamily.Boundary work.pair))))
    (eval : ∀ w, worlds w → ∀ d n, runUnits n (work.rows.before.units.take work.count)
      (linkState w d work.pair.before.ready) = runUnits n (work.rows.after.units.take work.count)
      (linkState w d work.pair.before.ready))
    (machine : ∀ w, worlds w → ∀ d n, Machine.runUnits (n+2) (work.rows.before.units.take work.count)
      (linkState w d work.pair.before.ready) = Machine.runUnits (n+2) (work.rows.after.units.take work.count)
      (linkState w d work.pair.before.ready)) :
    Option (PLift (MachineFamily.CheckedFor worlds p q ∧ ∀ w, worlds w → ∀ d n,
      runUnits n work.rows.before.units (linkState w d work.pair.before.ready) =
        runUnits n work.rows.after.units (linkState w d work.pair.before.ready))) := do
  let us := work.rows.before.units
  let vs := work.rows.after.units
  let ⟨boundary⟩ ← saved.get
  let evidence ← (MachineFamily.checkedSuffix work (some ⟨boundary⟩)).toOption
  let checked := evidence.down.left
  let .isTrue start := (inferInstance : Decidable
    (OrderedMachine.sameStart work.rows.before.full work.rows.after.full = true)) | none
  return ⟨⟨⟨boundary.exported, fun w hw d => checked.beforeAllAt boundary.empty
    (by rwa [work.rows.before.all_eq, work.rows.after.all_eq]) w d
    (by rw [work.rows.before.active_eq, work.rows.after.active_eq]; exact machine w hw d)⟩, by
      intro w hw d n
      have tail := checked.tail.same
      rw [work.rows.before.active_eq, work.rows.after.active_eq] at tail
      change runUnits n us _ = runUnits n vs _
      rw [← List.take_append_drop work.count us, ← List.take_append_drop work.count vs,
        runUnits_append, runUnits_append, runUnits_same n tail, M.bind_apply, M.bind_apply, eval w hw d n]⟩⟩

end EsmSplit.Approaches.Operations.JointPlacement

end
