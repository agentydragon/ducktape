module

public import EsmSplit.CoreJS.Runtime.Host.Properties
public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

/-! Property access across modeled objects, boxed primitives, and opaque host identities. -/

namespace CoreJS

variable {W : World}

/-- A member of a primitive prototype, or else what `Object.prototype` has. -/
abbrev protoPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (owner : String) (names : List String) (base : Val) :
    PropertyKey → m Val
  | .str k =>
    if names.contains k then pure (.host (IntrinsicName.prototypeMethod owner k))
    else getFromWith sync call objectProto base (.str k)
  | .wellKnownSymbol sym =>
    if sym == .iterator && owner == "String.prototype" then
      sync (unknown "String.prototype[Symbol.iterator] is a host method")
    else getFromWith sync call objectProto base (.wellKnownSymbol sym)
  | .symbol identity => getFromWith sync call objectProto base (.symbol identity)
  | .registeredSymbol key => getFromWith sync call objectProto base (.registeredSymbol key)

def protoProp (call : Call W) (owner : String) (names : List String) (base : Val)
    (key : PropertyKey) : M W Val :=
  protoPropWith (fun x => x) call owner names base key

/-- `base[key]` in the caller's effect. Only the actual accessor invocation
can re-enter the evaluator; its result flows out with that effect intact. -/
abbrev getPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (base key : Val) : m Val := do
  match base with
  | .undef | .null =>
    sync (throwErr .type "cannot read properties of undefined or null")
  | .obj a =>
    getFromWith sync call a base (← sync (toKey key))
  | .str s =>
    let k ← sync (toKey key)
    match stringOwn s k with
    | some v =>
      sync (lift v)
    | none =>
      protoPropWith sync call "String.prototype" stringProtoNames base k
  | .bigint _ => sync (unknown "BigInt prototype lookup")
  | .num _ =>
    protoPropWith sync call "Number.prototype" numberProtoNames base (← sync (toKey key))
  | .bool _ =>
    protoPropWith sync call "Boolean.prototype" booleanProtoNames base (← sync (toKey key))
  | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    sync (unknown "a property of a symbol primitive")
  | .error .. =>
    sync (unknown "a property of an engine error")
  | .host name =>
    match ← sync (toKey key) with
    | .str k =>
      sync (hostMember name k)
    | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
      sync (unknown s!"a symbol property of host value {name}")

/-- State-only instantiation for existing callers. -/
def getProp (call : Call W) (base key : Val) : M W Val :=
  getPropWith (fun x => x) call base key

/-- `base[key] = v` in strict code. A setter runs with `base` as `this`. -/
def setProp (call : Call W) (base key v : Val) : M W Unit := do
  match base with
  | .undef | .null =>
    throwErr .type "cannot set properties of undefined or null"
  | .obj a =>
    let k ← toKey key
    match ← inspectProxy base with
    | some _ => setFromWith call a base k v
    | none =>
      let o ← getNonProxyObj a
      match o.integerView, integerIndex k with
      | some view, some index =>
        let n ← lift (toNumber v)
        if let some i := index.filter (· < view.length) then
          discard (writeHostProperty view.backing (toString i) (.num n))
      | _, _ => setFromWith call a base k v
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot assign to read only property {k}"
    else
      unknown "a property is set on a primitive"
  | .bigint _ | .num _ | .bool _ | .wellKnownSymbol _ | .symbol _ | .registeredSymbol _ =>
    unknown "a property is set on a primitive"
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str key => setHostProperty name key v
    | _ => unknown s!"a symbol property of host value {name} is written"

/-- `key in base`. -/
def hasProp (key base : Val) : M W Val := do
  match base with
  | .obj a =>
    pure (.bool (← lookupProp a (← toKey key)).isSome)
  | .error .. =>
    unknown "a property of an engine error"
  | .host name =>
    match ← toKey key with
    | .str k => observeHostIn name k
    | _ => unknown s!"a symbol property of host value {name}"
  | _ =>
    throwErr .type "cannot use 'in' to search in a primitive"

end CoreJS

end
