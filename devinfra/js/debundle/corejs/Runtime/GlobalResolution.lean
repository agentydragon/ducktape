module

public import CoreJS.Runtime.GlobalReference

public section

namespace CoreJS.GlobalResolution

variable {W : World}

/-- Resolve a direct binding read against a complete global environment when
available. Without the records, the host must answer: a declined request
cannot establish that the binding is unresolvable. -/
@[expose] def readBinding (call : Call W) (env : Env) (name : Name)
    (records : Option GlobalEnv) : M W Val :=
  match records with
  | some global => resolveGlobal env global name >>= readGlobal call name
  | none => readObservedRef (.binding name)

theorem readBinding_unresolvable (call : Call W) (env : Env) (name : Name)
    (global : GlobalEnv) (s resolved : State W)
    (miss : resolveGlobal env global name s = .ok .unresolvable resolved) :
    readBinding call env name (some global) s =
      .throw (.error .reference s!"{name} is not defined") resolved := by
  rw [readBinding, M.bind_apply, miss]
  rfl

theorem readBinding_unanswered (call : Call W) (env : Env) (name : Name)
    (s : State W) (miss : W.hostRef (.binding name) s.world.state = none)
    (unrepresented : W.bindingValue name s.world.state = none) :
    readBinding call env name none s = .unknown (.unansweredHostRef (.binding name)) s := by
  have missing : W.observeRef (.binding name) s.world.state = none := by simp [World.observeRef, miss, unrepresented]
  simp only [readBinding, readObservedRef, M.bind_apply, readHostRef_missing s missing]

theorem readBinding_undefined (call : Call W) (env : Env) (name : Name)
    (s : State W) (next : W.σ)
    (answer : W.hostRef (.binding name) s.world.state = some (.undef, next)) :
    readBinding call env name none s = .ok .undef { s with world := { s.world with state := next } } := by
  simp only [readBinding, readObservedRef, M.bind_apply, readHostRef_direct s answer]
  cases h : W.errorRealm.isSome <;> rfl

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
    simp [resolveGlobal, Env.declarativeCell?, localMiss, globalMiss, M.bind_apply, ordinary, missing, pure]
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
    simp [resolveGlobal, Env.declarativeCell?, localMiss, found, pure]
  have read : readGlobal call name (.declarative cell) s = .ok .undef s := by
    simp [readGlobal, readVar, M.bind_apply, getState, value, pure]
  refine ⟨resolved, ?_, ?_⟩
  · rw [M.bind_apply, resolved]; exact read
  · simp only [M.bind_apply, resolved, typeofGlobal, read]
    rfl

end CoreJS.GlobalResolution

end
