module

public import EsmSplit.CoreJS.Eval
public import EsmSplit.CoreJS.GlobalResolution

public section

namespace CoreJS.GlobalResolution

variable {W : World}

/-- A host that declines both requests supplies no evidence of absence.
The direct read retains its reference; the explicit typeof decline retains
the world's reason and any state change it reported. -/
theorem declined (env : Env) (name : Name) (s : State W) (why : String) (next : W.σ)
    (unanswered : W.hostRef (.binding name) s.world.state = none)
    (decline : W.globalTypeof name s.world.state = some (.unknown why, next)) :
    evalExpr 2 env (.prim (.globalRef name) []) s = .unknown (.unansweredHostRef (.binding name)) s ∧
    evalExpr 2 env (.prim (.globalTypeof name) []) s =
      .unknown (.world why) { s with world := { s.world with state := next } } := by
  constructor
  · exact readBinding_unanswered (callFn 2) env name s unanswered
  · change observeGlobalTypeof name s = _
    simp [observeGlobalTypeof, worldAnswer, World.respond, World.observeBindingType, unanswered, decline, fromWorld]

end CoreJS.GlobalResolution

end
