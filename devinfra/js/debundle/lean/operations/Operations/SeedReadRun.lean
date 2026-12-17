module

public import EsmSplit.CoreJS.CapturedRun
public import EsmSplit.CoreJS.CellAssignment

public section

namespace EsmSplit.Approaches.Operations.SeedReadPivot
open CoreJS CoreJS.LinkedBehavior

theorem seedRun {s : State w} (bound : env.vars.lookup x = some c) (id n : Nat) (v : Float) :
    runUnit (n+2) env id (.decl .const x (.num v)) s =
      .ok .normal {s.assign c (.num v) with region := 0} := by
  simp only [runUnit, inRegion_result, execStmt, evalExpr, pure_bind, initVar, bound]
  rfl

theorem readRun {s : State w} (bound : env.vars.lookup x = some c)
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


end EsmSplit.Approaches.Operations.SeedReadPivot
end
