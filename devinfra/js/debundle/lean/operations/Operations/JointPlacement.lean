module

public import Operations.JointPlacementMachine
public import EsmSplit.CoreJS.CapturedRun
import EsmSplit.CoreJS.OrderedRows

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
  have append := OrderedRows.append (w := w) (runUnits n) (execStmt n) (fun _ _ => rfl) rfl
  change runUnits n us _ = runUnits n vs _
  rw [← List.take_append_drop work.count us, ← List.take_append_drop work.count vs,
    append, append, runUnits_same n tail, M.bind_apply, M.bind_apply, ran]

end EsmSplit.Approaches.Operations.JointPlacement

end
