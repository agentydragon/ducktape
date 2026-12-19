module

public import Operations.PrivateThrow
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.SuspendingEquivalence

public section

namespace EsmSplit.Approaches.Operations.PrivateThrow
open CoreJS CoreJS.LinkedBehavior CoreJS.LinkedBehavior.JobObservation

/-- Evidence refers to the exact returned states, including pending work. -/
structure Paired (a b : Res w Unit) : Prop where
  observed : ∃ v s t, a = .throw v s ∧ b = .throw v t ∧ snapshot s v = snapshot t v

theorem ExitFrame.paired (frame : ExitFrame v s t) : Paired (.throw v s) (.throw v t) := by
  obtain ⟨_, h, hv⟩ := frame
  exact ⟨v, s, t, rfl, rfl, h.snapshot_eq hv⟩

/-- Only the fresh linked entry uses the new world's initial host state.
The two pure rows preserve the entry queue and callback errors on either path. -/
private theorem Rows.atEntry {s : State World.probe} (rows : Rows s us vs) (w : World) (d : Display) :
    Rows (linkState w d s) us vs := by
  cases rows with
  | swap thrown written bound fresh frame target =>
    obtain ⟨A, h, hv⟩ := frame
    refine .swap thrown written bound fresh ?_ target
    refine ⟨A, ⟨rfl, rfl, rfl, rfl, h.handed, ?_, ?_, ?_, h.objs, h.cells⟩, hv⟩
    · simp [linkState]
    · simp [linkState]
    · intro a b ha edge
      apply h.closed a b ha
      cases edge with
      | obj found mem => exact .obj found mem
      | cell found mem => exact .cell found mem

private theorem machineStop {arg : Expr} (hit : arg.literalValue? = some v)
    (t : State w) (i k : Nat) (reader : Env) :
    inRegion i (Machine.execStmt (k+4) reader (.throw arg)) t = .throw v {t with region := i+1} := by
  have stop : Machine.execStmt (k+4) reader (.throw arg) {t with region := i+1} =
      .throw v {t with region := i+1} := by
    change ((Machine.run (k+3) (.expr reader arg, [.throwStmt]) >>= Machine.Ret.flow?) _) = _
    rw [Machine.literalStep hit]
    rfl
  rw [inRegion_result, stop]

/-- The same row certificate applies under pending jobs. No entry-world
transport or empty-queue premise is involved in this machine result. -/
theorem Rows.machineFrom {s : State w} (h : Rows s us vs) (k : Nat) :
    Paired (Machine.runUnits (k+4) us s) (Machine.runUnits (k+4) vs s) := by
  cases h with
  | @swap i j arg rhs name v x reader writer c vs thrown written bound _ frame target =>
    rw [← target.runs w (k+2)]
    have write := SharedPrefix.literalWrite (s := s) (id := j) (kind := .const)
      (by decide) bound written (k+2)
    rw [ite_eq_right (by omega)] at write
    simp only [Machine.runUnits, M.bind_apply, machineStop thrown, write]
    exact frame.paired

theorem Rows.machine (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (Machine.runUnits (k+4) us (linkState w d s)) (Machine.runUnits (k+4) vs (linkState w d s)) :=
  (h.atEntry w d).machineFrom k

/-- Lift the framed exits through both checked links. Abrupt completion skips the
checkpoint, so its pending jobs are observed in the state that actually threw. -/
theorem Checked.exits {pair : CheckedProbePair p q} (h : Checked pair) (w : World) (d : Display) :
    ∃ v s t, Machine.Suspending.Ends w d p (.throw v s) ∧
      Machine.Suspending.Ends w d q (.throw v t) ∧ snapshot s v = snapshot t v := by
  obtain ⟨v,s,t,left,right,same⟩ := h.rows.machine w d 0
  refine ⟨v,s,t, ⟨4, ?_, by simp⟩, ⟨4, ?_, by simp⟩, same⟩
  · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.before w d, left]
  · simp only [Machine.runProgram, M.bind_apply, link_from_probe pair.after w d, ← h.initial, right]

theorem Checked.equivalent {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Machine.Suspending.Equivalent .upToStop (HostPromise.Worlds ps) p q := by
  constructor
  · intro w _ d final
    obtain ⟨_,_,_,left,right,_⟩ := h.exits w d
    constructor
    · intro normal
      cases normal.unique left
    · intro normal
      cases normal.unique right
  · intro exit w _ d obs
    obtain ⟨_,_,_,left,right,same⟩ := h.exits w d
    rw [Machine.Suspending.reaches_iff left, Machine.Suspending.reaches_iff right]
    simp only [Observes, same]

end EsmSplit.Approaches.Operations.PrivateThrow
end
