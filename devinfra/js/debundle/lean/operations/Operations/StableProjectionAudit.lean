module

public import Operations.StableRead

public section

namespace EsmSplit.Approaches.Operations.StableRead

open CoreJS CoreJS.LinkedBehavior

private theorem Replacement.eval {ps e r} (rhs : Replacement ps e r) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) (env : Env) :
    (evalExpr n env e : M w Val) = evalExpr n env r := by
  cases rhs with
  | descriptor d mem direct => exact read_eq (HostPromise.intrinsics_worlds hw d mem) direct env n
  | regexp read valid => exact regexp_eq (read w hw) valid env n

private theorem ProjectedRow.step {ps u v} (row : ProjectedRow ps u v) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) : (unitStep n u : M w Flow) = unitStep n v := by
  cases row with
  | keep => rfl
  | @decl id kind name env e r rhs =>
    cases n with
    | zero => rfl
    | succ n =>
      change inRegion _ (execStmt (n+1) env (.decl kind name e)) =
        inRegion _ (execStmt (n+1) env (.decl kind name r))
      cases kind <;> simp only [execStmt, rhs.eval hw n env]

private theorem rowsRun {ps a b} (rows : ProjectionRows ps a b) {w : World}
    (hw : HostPromise.Worlds ps w) (n : Nat) : (runUnits n a : M w Unit) = runUnits n b := by
  induction rows with
  | nil => rfl
  | cons first _ ih =>
    funext s
    simp only [runUnits_cons_apply, first.step hw n, ih]

theorem project_runs {ps : List HostPromise} {w : World} (hw : HostPromise.Worlds ps w)
    (n : Nat) (us : List LinkedUnit) : (runUnits n us : M w Unit) = runUnits n (projected ps us) :=
  rowsRun (projectedRows ps us) hw n

theorem Replay.runs {ps ready a b} (checked : Replay ps ready a b) :
    ExactProjectedSwap.RunsFor (HostPromise.Worlds ps) ready a b := by
  cases checked with
  | raw original => exact original
  | projected saved =>
    obtain ⟨_, _, left, right, middle⟩ := saved
    intro w hw d n
    rw [rowsRun left hw n, rowsRun right hw n]
    exact middle w hw d n

end EsmSplit.Approaches.Operations.StableRead

end
