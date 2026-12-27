module

public import CoreJS.Runtime.ECMAScript.SpecRealm.Heap
public import CoreJS.Runtime.HostCall.Properties
public import CoreJS.Runtime.Property.Basic

@[expose] public section

/-! Property access across modeled objects, boxed primitives, and opaque host identities. -/

namespace CoreJS

variable {W : World}

/-- A member of a primitive prototype, or else what `Object.prototype` has. -/
abbrev protoPropWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (owner : String) (names : List String) (base : Val) :
    PropertyKey → m Val
  | .str k =>
    if names.contains k then pure (.host (IntrinsicIdentity.member owner k).handle)
    else getFromWith sync call objectProto base (.str k)
  | .symbol sym => getFromWith sync call objectProto base (.symbol sym)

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
      -- String exotic own properties win. Inherited getters receive the primitive.
      let value ← getFromWith sync call SpecRealm.stringPrototype base k
      -- Ambient String can still be an opaque host identity. Exposing the
      -- heap constructor here would let one intrinsic compare unequal to
      -- itself, or let an alias bypass a promised static member read.
      if k == .str "constructor" && value == .obj (SpecRealm.addr "%String%") then
        sync (unknown "primitive String constructor identity is not unified with ambient String")
      else pure value
  | .bigint _ => sync (unknown "BigInt prototype lookup")
  | .num _ =>
    protoPropWith sync call "Number.prototype" (SpecRealm.memberNames "%Number.prototype%") base (← sync (toKey key))
  | .bool _ =>
    protoPropWith sync call "Boolean.prototype" (SpecRealm.memberNames "%Boolean.prototype%") base (← sync (toKey key))
  | .symbol _ =>
    sync (unknown "a property of a symbol primitive")
  | .error .. =>
    sync (unknown "a property of an engine error")
  | .probe _ => sync (unknown "a checker symbol is inspected")
  | .host name =>
    match ← sync (toKey key) with
    | .str k =>
      sync (hostMember name k)
    | .symbol sym =>
      if sym == .wellKnown .toStringTag && name == CollectionKind.weakMap.identity then
        let absent ← sync (functionTagAbsent name)
        if absent then getFromWith sync call functionProto base (.symbol sym)
        else sync (unknown s!"a symbol property of host value {name}")
      else sync (unknown s!"a symbol property of host value {name}")

/-- State-only instantiation for existing callers. -/
def getProp (call : Call W) (base key : Val) : M W Val :=
  getPropWith (fun x => x) call base key

/-- [IntegerIndexedElementSet](https://tc39.es/ecma262/#sec-integerindexedelementset).
Convert the value before checking whether the canonical integer index is
valid. An invalid index is then a successful no-op; a valid index writes
through the view's backing store. `[[DefineOwnProperty]]` has separate
descriptor checks and does not use this path. -/
def IntegerView.setElement (view : IntegerView) (index : IntegerIndex) (value : Val) : M W Unit := do
  let n ← lift (toNumber value)
  if let some i := view.validIntegerIndex? index then
    discard (writeHostProperty view.backing (toString i) (.prim (.num n)))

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
      | none, _ | _, .ordinary => setFromWith call a base k v
      | some view, index => view.setElement index v
  | .str s =>
    let k ← toKey key
    if (stringOwn s k).isSome then
      throwErr .type s!"cannot assign to read only property {k}"
    else
      unknown "a property is set on a primitive"
  | .bigint _ | .num _ | .bool _ | .symbol _ =>
    unknown "a property is set on a primitive"
  | .error .. =>
    unknown "a property of an engine error"
  | .probe _ => unknown "a checker symbol is inspected"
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
  | .probe _ => unknown "a checker symbol is inspected"
  | .host name =>
    match ← toKey key with
    | .str k => observeHostIn name k
    | k => hasHostSymbol name k
  | _ =>
    throwErr .type "cannot use 'in' to search in a primitive"

end CoreJS

end
