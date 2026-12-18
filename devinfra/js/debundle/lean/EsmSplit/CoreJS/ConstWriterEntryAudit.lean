module

public import EsmSplit.CoreJS.ConstWriterEntry
public import EsmSplit.CoreJS.Eval

public section

namespace CoreJS.ConstWriterEntry

open LinkedBehavior

variable {p : Program}

theorem Source.evaluator (h : Source p) (w : World) (d : Display) (fuel : Nat) :
    runProgram w d fuel p = if fuel < 2 then .fuel else .ok () (h.after w d) := by
  simp only [runProgram, M.bind_apply, link_from_probe h.link, h.order]
  match fuel with
  | 0 | 1 => rfl
  | k+2 =>
    simp only [runUnits, runUnit, inRegion, execStmt, evalExpr, initVar, h.dest, modifyState,
      M.bind_apply, setCell, ite_eq_right (show ¬k+2 < 2 by omega)]
    rfl

/-- At the assignment site after function entry. This equality says nothing
about equality of closure objects containing different target syntax. -/
theorem assignment {w : World} {s : State w} {inner : Env} {x : Name} {a : Addr} {v : Val}
    (bound : inner.vars.lookup x = some a) (live : s.cellAt a = some ⟨some v, false⟩)
    (m : Float) (fuel : Nat) :
    evalExpr fuel inner (.assign (.var x) (.num m)) s =
      evalExpr fuel inner (.assign (.frozen x) (.num m)) s := by
  match fuel with
  | 0 | 1 => rfl
  | k+2 =>
    simp only [evalExpr, evalTarget, pure_bind, putRef]
    simp only [writeVar, bound, M.bind_apply, getState, live]

theorem Source.write (h : Source p) (w : World) (d : Display) (fuel : Nat) :
    let inner := { h.closed with this := Val.undef }
    evalExpr fuel inner (.assign (.var h.x) (.num h.m)) (h.after w d) =
      evalExpr fuel inner (.assign (.frozen h.x) (.num h.m)) (h.after w d) :=
  assignment (inner := { h.closed with this := Val.undef }) h.captures (h.initialized w d) h.m fuel

end CoreJS.ConstWriterEntry

end
