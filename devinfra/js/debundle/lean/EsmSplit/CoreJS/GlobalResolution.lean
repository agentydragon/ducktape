module

public import EsmSplit.CoreJS.Eval

public section

namespace CoreJS.GlobalResolution

variable {W : World}

/-- A miss in all three records establishes absence. Only the direct read
throws. Neither operation changes the state or invokes a getter. -/
theorem absent (env : Env) (global : GlobalEnv) (name : Name) (call : Call W)
    (s : State W) (obj : Obj)
    (localMiss : env.vars.lookup name = none)
    (globalMiss : global.declarative.lookup name = none)
    (ordinary : getNonProxyObj global.object s = .ok obj s)
    (missing : lookupProp global.object (.str name) s = .ok none s) :
    resolveGlobal env global name s = .ok .unresolvable s ∧
    (resolveGlobal env global name >>= readGlobal call name) s =
      .throw (.error .reference s!"{name} is not defined") s ∧
    (resolveGlobal env global name >>= typeofGlobal call name) s = .ok (.str "undefined") s := by
  have resolved : resolveGlobal env global name s = .ok .unresolvable s := by
    simp [resolveGlobal, localMiss, globalMiss, M.bind_apply, ordinary, missing, pure]
  refine ⟨resolved, ?_, ?_⟩ <;> rw [M.bind_apply, resolved] <;> rfl

/-- An initialized global cell can have the same type tag as a missing name. -/
theorem definedUndefined (env : Env) (global : GlobalEnv) (name : Name) (call : Call W)
    (s : State W) (cell : Addr) (writable : Bool)
    (localMiss : env.vars.lookup name = none)
    (found : global.declarative.lookup name = some cell)
    (value : s.cellAt cell = some ⟨some .undef, writable⟩) :
    resolveGlobal env global name s = .ok (.declarative cell) s ∧
    (resolveGlobal env global name >>= readGlobal call name) s = .ok .undef s ∧
    (resolveGlobal env global name >>= typeofGlobal call name) s = .ok (.str "undefined") s := by
  have resolved : resolveGlobal env global name s = .ok (.declarative cell) s := by
    simp [resolveGlobal, localMiss, found, pure]
  have read : readGlobal call name (.declarative cell) s = .ok .undef s := by
    simp [readGlobal, readVar, M.bind_apply, getState, value, pure]
  refine ⟨resolved, ?_, ?_⟩
  · rw [M.bind_apply, resolved]; exact read
  · simp only [M.bind_apply, resolved, typeofGlobal, read]
    rfl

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
  · change readObservedRef (.binding name) s = _
    simp only [readObservedRef, M.bind_apply, readHostRef, World.observeRef, unanswered]
  · change observeGlobalTypeof name s = _
    simp [observeGlobalTypeof, World.observeBindingType, unanswered, decline, fromWorld]

end CoreJS.GlobalResolution

end
