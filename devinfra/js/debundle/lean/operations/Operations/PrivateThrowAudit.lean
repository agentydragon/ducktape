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
private theorem frameAtEntry {s : State World.probe} {i : Nat} {c : Addr} {v x : Val}
    (frame : ExitFrame v {s with region := i+1} {s.assign c x with region := i+1})
    (w : World) (d : Display) :
    ExitFrame v {linkState w d s with region := i+1}
      {(linkState w d s).assign c x with region := i+1} := by
  obtain ⟨A, h, hv⟩ := frame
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

private theorem Rows.atEntry {s : State World.probe} (h : Rows s us vs) (w : World) (d : Display) :
    Rows (linkState w d s) us vs := by
  cases h with
  | swap thrown written bound fresh frame target =>
    exact .swap thrown written bound fresh (frameAtEntry frame w d) target

theorem Rows.machine (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (Machine.runUnits (k+4) us (linkState w d s)) (Machine.runUnits (k+4) vs (linkState w d s)) :=
  (h.atEntry w d).machineFrom k

private theorem Rows.runs (h : Rows s us vs) (w : World) (d : Display) (k : Nat) :
    Paired (runUnits (k+2) us (linkState w d s)) (runUnits (k+2) vs (linkState w d s)) := by
  cases h with
  | @swap i j arg rhs name v x reader writer c vs thrown written bound _ frame target =>
    rw [← runUnits_same (k+2) target.same]
    let start := linkState w d s
    have write : runUnit (k+2) writer j (.decl .const name rhs) start =
        .ok .normal {start.assign c x with region := 0} := by
      simp only [runUnit, inRegion_result, execStmt, evalExpr_literalValue written, pure_bind, initVar, bound]
      rfl
    have stop (t : State w) : runUnit (k+2) reader i (.throw arg) t =
        .throw v {t with region := i+1} := by
      cases arg <;> simp only [Expr.literalValue?, Option.some.injEq, reduceCtorEq] at thrown <;> subst thrown <;> rfl
    simp only [runUnits, M.bind_apply, write, stop, start]
    exact (frameAtEntry frame w d).paired

private theorem Paired.throws (h : Paired a b) (v out world view) :
    a.ThrowsWith v out world view ↔ b.ThrowsWith v out world view := by
  obtain ⟨u,s,t,rfl,rfl,same⟩ := h
  by_cases eq : v = u
  · subst v
    simpa [Res.ThrowsWith, ← snapshot_empty] using
      (show (snapshot s u = ⟨out,world,view,#[],fun _ => none⟩) ↔
        (snapshot t u = ⟨out,world,view,#[],fun _ => none⟩) by rw [same])
  · simp [Res.ThrowsWith, Ne.symm eq]

theorem Checked.holds {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q := by
  have bridge (w : World) (d : Display) (Q : Res w Unit → Prop) (noFuel : ¬ Q .fuel)
      (congr : ∀ {a b}, Paired a b → (Q a ↔ Q b)) :
      (∃ n, Q (runProgram w d n p)) ↔ ∃ n, Q (runProgram w d n q) := by
    apply observations_iff_of_agree_above 2 Q noFuel
    intro n enough
    obtain ⟨k,rfl⟩ : ∃ k, n = k+2 := ⟨n-2, by omega⟩
    rw [run_after_link _ (pair.before.forWorld w d), run_after_link _ (pair.after.forWorld w d)]
    change Q (runUnits _ _ (linkState w d pair.before.ready)) ↔ Q (runUnits _ _ (linkState w d pair.after.ready))
    rw [← h.initial]
    exact congr (h.rows.runs w d k)
  refine ⟨⟨?_,?_⟩,?_⟩
  · intro w _ d final
    apply bridge w d (fun r => r = .ok () final ∧ Res.ok () final ≠ .fuel) (by simp)
    rintro _ _ ⟨msg,s,t,rfl,rfl,_⟩
    simp
  · intro w _ d v out world view
    apply and_congr_right
    intro _
    apply bridge w d (fun r => r.ThrowsWith v out world view) (by simp [Res.ThrowsWith])
    exact fun h => h.throws v out world view
  · intro w _ d out world view
    apply bridge w d (fun r => r.StopsWith out world view) (by simp [Res.StopsWith])
    intro a b h
    simp only [Res.stopsWith_iff]
    apply or_congr
    · obtain ⟨u,s,t,rfl,rfl,_⟩ := h
      simp [Res.UnknownWith]
    · exact exists_congr fun kind => exists_congr fun msg => h.throws (.error kind msg) out world view

end EsmSplit.Approaches.Operations.PrivateThrow
end
