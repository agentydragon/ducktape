module

public import Operations.MachineStringAppendPlacement
public import Operations.LexicalExchange

public section

namespace EsmSplit.Approaches.Operations.MachineStringAppendPlacement

open CoreJS CoreJS.LinkedBehavior

/-- At depth three the evaluator reads and writes the same live binding
as the eight-tick machine. The literal addition needs no conversion call. -/
private theorem appendEval {env : Env} {x : Name} {c : Addr} {a b : String} {s : State w}
    (bound : env.vars.lookup x = some c) (live : s.cellAt c = some ⟨some (.str (.text a)), true⟩)
    (k : Nat) :
    execStmt (k+3) env (.expr (.assignOp (.var x) .add (.str (.text b)))) s =
      .ok .normal (s.assign c (.str (.text (a ++ b)))) := by
  have value := StringAppendSwap.appendValue bound live b k
  simp only [execStmt, M.bind_apply, value]
  rfl

private theorem Row.step {s u t} (row : Row s u t) (w : World) (d : Display) (n : Nat) :
    unitStep n u (linkState w d s) = if n < rowDepth u then .fuel else .ok .normal (linkState w d t) := by
  cases row with
  | seed lex r value => exact LexicalExchange.postWrite r lex value w d n
  | varSeed wrote =>
    match n with
    | 0 | 1 => rfl
    | k+2 => exact wrote w d
  | @closure id env kind x f dest v t lex bound made =>
    match n with
    | 0 | 1 => cases kind <;> rfl
    | k+2 =>
      change _ = if k+2 < 2 then .fuel else _
      rw [ite_eq_right (show ¬k+2 < 2 by omega)]
      have alloc := makeFunc_from_probe made w d
      change makeFunc env f f.display {linkState w d s with region := id+1} = _ at alloc
      cases kind with
      | var => contradiction
      | let_ | «const» =>
        simp only [unitStep, LinkedUnit.env, LinkedUnit.id, runUnit, inRegion_result,
          execStmt, evalExpr, M.bind_apply, alloc, initVar, bound]
        rfl
  | @retained id env code decls funs free fs mid _ made =>
    match n with
    | 0 => rfl
    | k+1 =>
      have hit := wi_initClosures (display := d) w code (opaqueCells env decls funs free) env decls fs
        (funs.length+1) {s with region := id+1}
      rw [made, transportResult] at hit
      change initClosures _ _ _ _ _ _ {linkState w d s with region := id+1} = _ at hit
      simp only [unitStep, LinkedUnit.env, LinkedUnit.id, runUnit, inRegion_result,
        execStmt, M.bind_apply, hit]
      rfl
  | append write =>
    cases write with
    | @append id env x c a b bound live =>
      match n with
      | 0 | 1 | 2 => rfl
      | k+3 =>
        change _ = if k+3 < 3 then .fuel else _
        rw [ite_eq_right (show ¬k+3 < 3 by omega)]
        change CoreJS.inRegion id (execStmt (k+3) env _) (linkState w d s) = _
        rw [inRegion_result, appendEval (s := {linkState w d s with region := id+1}) bound live]
        rfl

private theorem Trace.run {s us t} (trace : Trace s us t) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = if n < depth us then .fuel else .ok () (linkState w d t) := by
  induction trace with
  | nil => simp [depth, runUnits]; rfl
  | @cons _ u _ us _ head tail ih =>
    rw [runUnits_cons_apply, head.step]
    by_cases h : n < rowDepth u
    · have blocked : n < depth (u :: us) := Nat.lt_of_lt_of_le h (Nat.le_max_left _ _)
      rw [ite_eq_left h, ite_eq_left blocked]
    · simp only [depth, ite_eq_right h, ih, show (n < max (rowDepth u) (depth us)) ↔ n < depth us by omega]

theorem Comparison.runs {s us vs} (comparison : Comparison s us vs) (w : World) (d : Display) (n : Nat) :
    runUnits n us (linkState w d s) = runUnits n vs (linkState w d s) := by
  obtain ⟨next, left, right⟩ := comparison.rows
  rw [left.run, right.run, comparison.sameDepth]

end EsmSplit.Approaches.Operations.MachineStringAppendPlacement
end
