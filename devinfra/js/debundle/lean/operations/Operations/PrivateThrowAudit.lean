module

public import Operations.PrivateThrow
public import Operations.SharedPrefix
public import EsmSplit.CoreJS.EvalLiteralValue
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.ThrowEquivalent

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
  cases arg <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at hit <;> subst hit <;> rfl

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

private theorem Rows.runs {s : State w} (h : Rows s us vs) (k : Nat) :
    Paired (runUnits (k+2) us s) (runUnits (k+2) vs s) := by
  cases h with
  | @swap i j arg rhs name v x reader writer c vs thrown written bound _ frame target =>
    rw [← runUnits_same (k+2) target.same]
    have write : runUnit (k+2) writer j (.decl .const name rhs) s =
        .ok .normal {s.assign c x with region := 0} := by
      simp only [runUnit, inRegion_result, execStmt, evalExpr_literalValue written, pure_bind, initVar, bound]
      rfl
    have stop (t : State w) : runUnit (k+2) reader i (.throw arg) t =
        .throw v {t with region := i+1} := by
      cases arg <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at thrown <;> subst thrown <;> rfl
    simp only [runUnits, M.bind_apply, write, stop]
    exact frame.paired

theorem Checked.holds {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q := by
  apply pair.upToStop_of_above h.initial 2
  intro w _ d k
  obtain ⟨v, s, t, left, right, same⟩ := (h.rows.atEntry w d).runs k
  dsimp only
  rw [left, right]
  have raw (u out host view) : (Res.throw v s : Res w Unit).ThrowsWith u out host view ↔
      (Res.throw v t : Res w Unit).ThrowsWith u out host view := by
    by_cases eq : u = v
    · subst u
      simp [Res.ThrowsWith, ← snapshot_empty, same]
    · simp [Res.ThrowsWith, Ne.symm eq]
  refine ⟨by simp, raw, fun out host view => ?_⟩
  simp only [Res.stopsWith_iff, Res.UnknownWith, reduceCtorEq, false_and, exists_false, false_or]
  exact exists_congr fun kind => exists_congr fun msg => raw (.error kind msg) out host view

end EsmSplit.Approaches.Operations.PrivateThrow
end
