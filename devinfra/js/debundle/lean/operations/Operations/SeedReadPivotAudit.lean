module

public import Operations.SeedReadPivot
public import EsmSplit.CoreJS.LinkedPivotCheck
public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.ThrowEquivalent

public section

namespace EsmSplit.Approaches.Operations.SeedReadPivot

open CoreJS CoreJS.LinkedBehavior

private theorem seedRun {s : State w} (bound : env.vars.lookup x = some c) (id n : Nat) (v : Float) :
    runUnit (n+2) env id (.decl .const x (.num v)) s =
      .ok .normal {s.assign c (.num v) with region := 0} := by
  simp only [runUnit, inRegion_result, execStmt, evalExpr, pure_bind, initVar, bound]
  rfl

private theorem readRun {s : State w} (bound : env.vars.lookup x = some c)
    (live : s.cellAt c = some ⟨some v, m⟩) (id n : Nat) :
    runUnit (n+2) env id (.expr (.var x)) s = .ok .normal {s with region := 0} := by
  let start := {s with region := id+1}
  have hit : readVar env x start = .ok v start := by
    have cell : start.cellAt c = some ⟨some v,m⟩ := live
    simp only [readVar, bound, getState, M.bind_apply, cell]
    rfl
  have step : execStmt (n+2) env (.expr (.var x)) start = .ok .normal start := by
    change ((readVar env x >>= fun _ => pure Flow.normal) start) = _
    rw [M.bind_apply, hit]
    rfl
  simp only [runUnit, inRegion_result]
  rw [step]


/-- Interpret the retained frame on the recursive semantics. A completed read
only restores the region; a successful pivot preserves the foreign cell. -/
theorem Rows.runs (h : Rows s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  cases h with
  | @swap seed peer id writer reader env x y name v c b data vs write read cell owned frame budget target =>
    rw [← runUnits_same n target.same]
    match n with
    | 0 | 1 => rfl
    | n+2 =>
      let mid := linkState w d (reached s c v)
      have live : mid.cellAt c = some ⟨some (.num v), b.mutable⟩ := by
        change (s.assign c (.num v)).cellAt c = _
        rw [State.cellAt_assign_self, cell]
        rfl
      let pivot : LinkedUnit := (id, .decl .const name (.regexp data), env)
      have away : c.region ≠ id+1 := by
        have isolated := frame.scope (peer, .expr (.var y), reader) (by simp)
        apply (isolated.2 (.cell c) ?_).1
        simp [Stmt.free, Expr.free, Env.capture, Env.nodes, read]
      have seedStep := seedRun (s := linkState w d s) write seed n v
      simp only [runUnits_cons_apply (n+2) (seed, .decl .const x (.num v), writer),
        unitStep, LinkedUnit.env, LinkedUnit.stmt, LinkedUnit.id, seedStep]
      change runUnits (n+2) [(peer,.expr (.var y),reader),pivot] mid =
        runUnits (n+2) [pivot,(peer,.expr (.var y),reader)] mid
      have readStep : unitStep (n+2) (peer,.expr (.var y),reader) mid = .ok .normal mid :=
        readRun read live peer n
      rw [runUnits_cons_apply, readStep]
      simp only [runUnits_cons_apply (n+2) pivot]
      cases ran : unitStep (n+2) pivot mid with
      | ok f t =>
        have loc := localPivotOk_sound (W := w) owned (n+2)
        obtain ⟨H,C,rfl⟩ := loc.inRegion_put ran
        have kept : (mid.put (id+1) H C).cellAt c = mid.cellAt c := by
          rw [State.cellAt_put, ite_eq_right away]
        let final : State w := {mid.put (id+1) H C with region := 0}
        change runUnits (n+2) [] final = runUnits (n+2) [(peer,.expr (.var y),reader)] final
        have last : unitStep (n+2) (peer,.expr (.var y),reader) final = .ok .normal final :=
          readRun read (kept.trans live) peer n
        simp only [runUnits_cons_apply, last]
      | _ => rfl

/-- The [1] case keeps the former weak verdict even though these particular
three rows agree at all recursive budgets. Startup is still script-gated. -/
theorem Checked.holds {pair : CheckedProbePair p q} (h : Checked pair) (ps : List HostPromise) :
    Strength.upToStop.Holds (HostPromise.Worlds ps) p q := by
  have runs : ScheduleEquivalent .allOutcomes (HostPromise.Worlds ps) p q := by
    intro w _ d n
    rw [run_after_link n (pair.before.forWorld w d), run_after_link n (pair.after.forWorld w d)]
    change runUnits n _ (linkState w d pair.before.ready) = runUnits n _ (linkState w d pair.after.ready)
    rw [← h.initial]
    exact h.rows.runs w d n
  exact ⟨preserves_of_runs runs, stopEquivalent_of_runs runs⟩

end EsmSplit.Approaches.Operations.SeedReadPivot
end
