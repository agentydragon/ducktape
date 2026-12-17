module

public import Operations.RecordRotationAudit
public import Operations.RecordScalar
public import Operations.LexicalExchange

public section

namespace EsmSplit.Approaches.Operations.RecordScalar

open CoreJS CoreJS.LinkedBehavior

private theorem Marker.eval {m dest v} (f : Marker m dest v) (s : State World.probe)
    (w : World) (d : Display) (fuel : Nat) :
    runUnit fuel m.env m.id m.stmt (linkState w d s) =
      if fuel < 2 then .fuel else .ok .normal (linkState w d (written s dest v)) := by
  cases f with
  | @mk i env x e dest v bound literal =>
    match fuel with
    | 0 | 1 => rfl
    | n+2 =>
      simp only [LinkedUnit.id, LinkedUnit.env, LinkedUnit.stmt, runUnit, CoreJS.inRegion,
        execStmt, evalExpr_literalValue literal, pure_bind, modifyState, M.bind_apply,
        initVar, bound, show ¬n+2 < 2 by omega, ↓reduceIte]
      rfl

private theorem First.eval {s r m} (h : First s r m) (w : World) (d : Display) (n : Nat) :
    runUnits n [r,m] (linkState w d s) = runUnits n [m,r] (linkState w d s) := by
  cases h with
  | mk marker first second =>
    rw [runUnits_atCost_pair (a := r) (b := m) (first.eval w d n) (marker.eval _ w d n),
      runUnits_atCost_pair (a := m) (b := r) (marker.eval _ w d n) (second.eval w d n), Nat.max_comm]

theorem Witness.runs {s us vs} (h : Witness s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  induction h with
  | swap seen ordered =>
    rw [← runUnits_same n ordered.same]
    exact seen.elim (fun f => f.eval w d n) (fun f => (f.eval w d n).symm)
  | @afterPrefix s pre us rest vs budget tail ordered ih =>
    rw [← runUnits_same n ordered.same, runUnits_append, runUnits_append, M.bind_apply, M.bind_apply,
      LexicalExchange.lexicalRun budget.lexical]
    by_cases low : n < 2 ∧ pre.isEmpty = false
    · rw [ite_eq_left low]
    · rw [ite_eq_right low]; exact ih

end EsmSplit.Approaches.Operations.RecordScalar
end
