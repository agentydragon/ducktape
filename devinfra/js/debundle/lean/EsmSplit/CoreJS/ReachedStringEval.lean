module

public import EsmSplit.CoreJS.CellAssignment
public import EsmSplit.CoreJS.Eval

public section

namespace CoreJS

/-- A resolved compound assignment adds the two primitive strings and
writes the result back to the same cell. -/
theorem ReachedString.eval {env : Env} {x : Name} {c : Addr} {a : String} {s : State w}
    (reached : ReachedString s env x c a)
    (b : String) (n : Nat) :
    evalExpr (n + 2) env (.assignOp (.var x) .add (.str (.text b))) s =
      .ok (.str (.text (a ++ b))) (s.assign c (.str (.text (a ++ b)))) := by
  have read : readVar env x s = .ok (.str (.text a)) s := by
    simp only [readVar, reached.linked, M.bind_apply, getState, reached.live]
    rfl
  let value := Val.str (.text (a ++ b))
  have write : writeVar env x value s = .ok () (s.assign c value) := by
    simp only [writeVar, reached.linked, M.bind_apply, getState, reached.live]
    rfl
  simp only [evalExpr, evalTarget, pure_bind, getRef, putRef, M.bind_apply]
  simp only [pure, read]
  change (writeVar env x value >>= fun _ => pure value) s = _
  rw [M.bind_apply, write]
  rfl

end CoreJS

end
