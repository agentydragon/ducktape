module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Shared call dispatch for the recursive evaluator and the suspending machine.

The callers provide local-function execution and opaque-code execution at their
own evaluation step. This module owns the common callee resolution and host
dispatch, including the refusal for a generator object that would need to
resume.
-/

namespace CoreJS

variable {W : World}

/-- GeneratorStart (ECMA-262 § 27.5.3.1) for `Invocation.suspended`: the generator object inherits from the
callee's current `prototype` (OrdinaryCreateFromConstructor, § 10.1.13). A generator function's `prototype` is
a nonconfigurable data property, so reading it runs no code. When it holds no object, JavaScript falls back to
%GeneratorPrototype%; the model stops there. -/
def startGenerator (callee : Addr) (this : Val) (args : List Val) : M W Val := do
  let f ← getNonProxyObj callee
  match f.props.lookup (.str "prototype") with
  | some (.data (.obj proto) ..) =>
    pure (.obj (← alloc { proto := some proto, props := [], kind := .generator ⟨callee, this, args⟩ }))
  | _ => unknown "a generator function's prototype is not a modeled object"

/-- Whether `this` is a program generator object, which `%GeneratorPrototype%.next`, `return` and `throw`
would resume. -/
def State.programGenerator (s : State W) : Val → Bool
  | .obj a => (s.objAt a).any (·.generator.isSome)
  | _ => false

/-- The opaque code whose parts are the functions the world makes while it runs a host call (`Told.host`). The world
tells them apart from the program's opaque code of the same number by the parts it chooses, or by the callee. -/
def hostCode : Nat := 0

/-- A call of a host value: the world's step for a call `hostCall` answers, else a conversation in which the world is
handed the receiver and the arguments. -/
abbrev hostInvoke {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (name : String) (this : Val) (args : List Val) : m Val :=
  if name == Object.getOwnPropertyDescriptorsHandle then
    sync (getOwnPropertyDescriptors (args.headD .undef))
  else if name == Object.hasOwnHandle then
    sync (objectHasOwn (args.headD .undef) (args[1]?.getD .undef))
  else if let some op := CollectionCall.local? name this args then
    sync (op.run this args)
  else do
    let state ← sync getState
    if state.programGenerator this && IntrinsicName.resumesGenerator name then
      sync (unknown "resuming a generator requires suspension semantics")
    else
      -- The guard computes the replacement. Consume it before any intervening effect.
      let prepared := regexpWordReplacement? state name this args
      if hostAnswers state name this args prepared then sync (hostCallWith name this args prepared)
      else opaqueBody hostCode [] (.host name (← sync (toW this)) (← sync (args.mapM toW)) false)

/-- [Object(value)](https://tc39.es/ecma262/#sec-object-value) with the
active heap function itself as NewTarget. A host code name alone cannot
identify the spec intrinsic (the ambient heritage link has the same code).
The caller compares addresses before handing a derived target to the world.
All arguments have run, even when the first is returned unchanged. -/
def constructDirectObject (callee : Addr) (args : List Val) : M W Val :=
  if callee != SpecRealm.addr IntrinsicName.object then
    unknown "direct Object construction requires the intrinsic heap constructor"
  else
    let value := args.headD .undef
    if value == .undef || value == .null then do
      pure (.obj (← alloc { proto := some objectProto, props := [] }))
    else objectIdentity value

/-- An explicit Error realm exposes its intrinsic constructor as a heap object.
Preserve that exact identity on the return trip to native construction; an
arbitrary handed object cannot be distinguished from it by handle number. -/
def hostNewTarget (snapshot : Option ErrorRealmSnapshot) (name : String) (target : Val) : Val :=
  if snapshot.isSome &&
      ((name == Error.identity && target == .obj (snapshotConstructor snapshot chromiumErrorConstructor)) ||
       NativeErrorKind.all.any (fun k => name == k.identity &&
        target == .obj (snapshotConstructor snapshot (nativeErrorConstructor k)))) then
    .host name
  else target

/-- `new` of the host value `name`: a conversation in which the world is handed the new target as `this`, and the
arguments. -/
abbrev hostNew (opaqueBody : Nat → List (Option Addr) → Told → M W Val) (name : String) (newTarget : Val)
    (args : List Val) : M W Val := do
  hostConstructed name (← opaqueBody hostCode [] (.host name
    (← toW (hostNewTarget W.errorRealm name newTarget)) (← args.mapM toW) true))

/-- The dispatch table for a resolved call. Capability checks, object lookup
and host conversions are the same in each observation of the evaluator.
The callbacks supply execution at the caller's already decremented fuel. -/
def dispatchCallWithDeferred {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (localBody : Func → Env → Val → List Val → m Val)
    (deferred : Func → Env → Val → List Val → String → m Val)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (callee this : Val) (args : List Val) :
    m Val := do
  let callee ← sync (proxyCallTarget callee)
  match callee with
  | .obj a => do
    match (← sync (getNonProxyObj a)).code with
    | some .derived | some (.derivedFields ..) | some (.derivedBody ..) =>
      sync (Error.raiseType "class constructor cannot be invoked without 'new'")
    | some (.closure f closed _) =>
      if f.kind == .classCtor then
        sync (Error.raiseType "class constructor cannot be invoked without 'new'")
      else
        match f.opaqueBody with
        | some (_, _, _, .refused reason) =>
          deferred f closed this args reason
        | some (_, _, _, .suspended) =>
          sync (startGenerator a this args)
        | some (code, part, free, .world) =>
          opaqueBody code (free.map (closed.vars.lookup ·))
              (.run code part (← sync (toW callee))
                (← sync (toW (if f.kind.isArrow then closed.this else this)))
                (← sync (args.mapM toW)) false)
        | none =>
          localBody f closed this args
    | some (.host name) =>
      hostInvoke sync opaqueBody name this args
    | some (.opaque code part cells _) =>
      opaqueBody code cells
          (.run code part (← sync (toW callee)) (← sync (toW this)) (← sync (args.mapM toW)) false)
    | some (.awaitResume ..) | some (.awaitContinuation ..) =>
      sync (unknown "resuming an async function runs only as a job")
    | none =>
      sync (Error.raiseType "not a function")
  | .host name => hostInvoke sync opaqueBody name this args
  | _ => sync (Error.raiseType "not a function")

/-- The ordinary evaluator keeps the existing refusal for deferred closures. -/
abbrev dispatchCall {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (localBody : Func → Env → Val → List Val → m Val)
    (opaqueBody : Nat → List (Option Addr) → Told → m Val) (callee this : Val) (args : List Val) :
    m Val :=
  dispatchCallWithDeferred sync localBody
    (fun f _ _ _ reason => sync (unknown s!"deferred function {f.name}: {reason}")) opaqueBody
    callee this args

end CoreJS

end
