module

public import Operations.Machine.Coercion
public import EsmSplit.CoreJS.Equivalence.StateMatch

public section

namespace EsmSplit.Approaches.Operations.SourceMethod

open CoreJS ModuleFiles LiveClosureSource

variable {W : World}

/-- A resolved ordinary descriptor supplies the method without running a
getter. This holds for both machine and recursive call dispatch. -/
theorem methodRead {s : State W} {a : Addr} {v : Val} (call : Call W)
    (plain : proxyLookup s a (.str "toString") = none)
    (law : ImplicitSource.Reads a s (.str "toString") v) :
    getProp call (.obj a) (.str "toString") s = .ok v s := by
  change getFrom call a (.obj a) (.str "toString") s = _
  rw [getFrom_of_noProxy call _ plain]
  exact law call

/-- Both callers can use an ordinary lookup for any dispatcher. Only
startup can fall back to checking an actual getter or proxy execution. -/
def ordinary? (s : State W) (a : Addr) :
    Option {v // ∀ call : Call W, getProp call (.obj a) (.str "toString") s = .ok v s} := do
  match plain : proxyLookup s a (.str "toString") with
  | none =>
    let ⟨v, law⟩ ← ImplicitSource.read? a s (.str "toString")
    return ⟨v, fun call => methodRead call plain law⟩
  | some _ => none

/-- A call frame requires the actual intrinsic, without a fallback. -/
def intrinsic? (s : State W) (addr : Addr) :
    Option (PLift (∀ call : Call W, getProp call (.obj addr) (.str "toString") s =
      .ok (.obj functionToString) s)) := do
  let ⟨.obj a, law⟩ ← ordinary? s addr | none
  let ⟨eq⟩ ← SyntaxMatch.scalarEq a functionToString
  return ⟨fun call => eq ▸ law call⟩

/-- Verify an individual computation, retaining the exact successful state. -/
def returns? (m : M World.probe Val) (s : State World.probe) (v : Val) (t : State World.probe) :
    Option (PLift (m s = .ok v t)) := do
  match ran : m s with
  | .ok a u =>
    let ⟨value⟩ ← SyntaxMatch.scalarEq a v
    let ⟨same⟩ ← StateMatch.probe u t
    return ⟨by rw [value, same] at ran; exact ran⟩
  | _ => none

/-- Retain the effectful check for proxies and getters. Only the ordinary
path avoids comparing the complete state after a known inert read. -/
def checked? (call : Call World.probe) (a : Addr) (s : State World.probe) :
    Option (PLift (getProp call (.obj a) (.str "toString") s = .ok (.obj functionToString) s)) :=
  match ordinary? s a with
  | some ⟨.obj addr, law⟩ =>
    if h : addr = functionToString then some ⟨h ▸ law call⟩ else none
  | some _ => none
  | none => returns? (getProp call (.obj a) (.str "toString")) s (.obj functionToString) s

variable {p : CallableReceiver.Plan} {tree : Readback}

@[expose] def expression (name : Name) : Expr := .callMethod (.var name) (.str "toString") []

/-- [EvaluateCall](https://tc39.es/ecma262/#sec-evaluatecall) keeps the
original base as thisValue. A getter uses the budget at lookup and the
final dispatcher runs in the state left by that lookup. -/
@[expose] def invokeWith (lookupFuel : Nat) (call : Call W) (base : Val) : M W Val := do
  let method ← getProp (Machine.call lookupFuel) base (.str "toString")
  call method base []

/-- A standalone probe supplies the same bound to both operations. -/
def invoke (view : View p tree) (n : Nat) (a : Addr) : M W Val :=
  invokeWith n (dispatchWith view n) (.obj a)

/-- Keep the actual lookup successor, including on a stale intrinsic or
an override. A successful lookup alone cannot authorize source text. -/
theorem invoke_of_lookup (view : View p tree) {n : Nat} {a : Addr} {s t : State W} {method : Val}
    (looked : getProp (Machine.call n) (.obj a) (.str "toString") s = .ok method t) :
    invoke view n a s = dispatchWith view n method (.obj a) [] t := by
  simp only [invoke, invokeWith, M.bind_apply, looked]

/-- A successful intrinsic call authenticates the original receiver in
the heap left by the lookup. In particular it preserves any getter write. -/
theorem invoke_exact (view : View p tree) {n : Nat} {a : Addr} {s t u : State W} {v : Val}
    (looked : getProp (Machine.call (n + 1)) (.obj a) (.str "toString") s = .ok (.obj functionToString) t)
    (ran : invoke view (n + 1) a s = .ok v u) :
    u = t ∧ ∃ o f closed fields, ∃ (key : Nat × Nat)
      (e : CallableSource.Evidence p.input p.initial p.final tree key.1 key.2),
      t.objAt a = some o ∧ o.proxy = none ∧ o.code = some (.closure f closed fields) ∧
      f.kind = .normal ∧ f.sourceSite = some key ∧ view.input.entries.lookup key = some e.text ∧
      v = .str e.text := by
  rw [invoke_of_lookup view looked] at ran
  obtain ⟨same, _, o, f, closed, fields, key, e, _, _, _, live, plain, code, kind, site, row, text⟩ :=
    dispatch_exact view ran
  exact ⟨same, o, f, closed, fields, key, e, live, plain, code, kind, site, row, text⟩

end EsmSplit.Approaches.Operations.SourceMethod

end
