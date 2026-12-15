module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Construction
public import EsmSplit.CoreJS.Runtime.Object.Properties
public import EsmSplit.CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

/-! Own-key reflection and descriptor results for Object and Reflect. -/

namespace CoreJS

variable {W : World}

/-- `Reflect.set` validates the target before converting the key, defaults the
receiver only when it is omitted, and returns the Boolean result of `[[Set]]`,
including modeled Proxy traps. -/
abbrev reflectedSetWith {m : Type → Type} [Monad m]
    (sync : {α : Type} → M W α → m α) (call : Call W) (args : List Val) : m Val := do
  let target := args.headD .undef
  match target with
  | .obj a => do
    let key ← sync (toKey (args[1]?.getD .undef))
    let receiver := args[3]?.getD target
    let value := args[2]?.getD .undef
    return .bool (← sync (setFromWithResult call a receiver key value))
  | .host name => sync (unknown s!"Reflect.set reaches opaque host object {name}")
  | .error _ _ => sync (unknown "Reflect.set reaches an engine error")
  | _ => sync (throwErr .type "Reflect.set target must be an object")

/-- `Reflect.get` follows ECMA-262's target check, property-key conversion,
receiver default, and `[[Get]]` ordering. Only modeled heap objects have a
local `[[Get]]`; opaque host objects stop at the operation boundary. -/
abbrev reflectedGetWith {m : Type → Type} [Monad m] (sync : {α : Type} → M W α → m α)
    (call : Val → Val → List Val → m Val) (args : List Val) : m Val := do
  let target := args.headD .undef
  match target with
  | .obj a => do
    let key ← sync (toKey (args[1]?.getD .undef))
    let receiver := args[2]?.getD target
    getFromWith sync call a receiver key
  | .host name => sync (unknown s!"Reflect.get reaches opaque host object {name}")
  | .error .. => sync (unknown "Reflect.get reaches an engine error")
  | _ => sync (throwErr .type "Reflect.get target must be an object")

inductive OwnKeyKind where
  | all | names | symbols

def OwnKeyKind.ofIntrinsic? : String → Option OwnKeyKind
  | IntrinsicName.reflectOwnKeys => some .all
  | Object.getOwnPropertyNamesHandle => some .names
  | Object.getOwnPropertySymbolsHandle => some .symbols
  | _ => none

def OwnKeyKind.value (kind : OwnKeyKind) (key : PropertyKey) : Option Val :=
  match key with
  | .str name => if kind matches .symbols then none else some (.str name)
  | symbol => if kind matches .names then none else symbol.symbolValue?

def OwnKeyKind.values (kind : OwnKeyKind) (object : Obj) : List Val :=
  -- For the symbol suffix, indexes do not affect the answer. In particular,
  -- no synthetic typed-array indexes need to be materialized.
  let keys := if kind matches .symbols then object.props.map Prod.fst else object.orderedOwnKeys
  keys.filterMap kind.value

/-- The three reflection intrinsics share Proxy dispatch. Ordinary calls,
primitive boxing and opaque arguments keep their existing routes. -/
def withKeyReflection (call : Call W) (callee target : Val) (fallback : M W Val) : M W Val := do
  let .host name := callee | fallback
  let some kind := OwnKeyKind.ofIntrinsic? name | fallback
  let some proxy ← inspectProxy target | fallback
  let keys ← proxyOwnKeys call proxy
  constructArray (keys.filterMap kind.value)

/-- Reflect.ownKeys requires an object. The two Object methods instead box
primitives, of which only strings have own keys. -/
def reflectedOwnKeys (kind : OwnKeyKind) (target : Val) : M W Val :=
  match target with
  | .obj a => do
    let o ← getForKeyOrder (← defaultProxyTarget a "ownKeys")
    constructArray (kind.values o)
  | .host _ | .error .. => unknown "own-key reflection requires the opaque object's internal methods"
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | primitive =>
    match kind, primitive with
    | .all, _ => throwErr .type "Reflect.ownKeys requires an object"
    | .names, .str string =>
      constructArray (((List.range string.length).map fun i => .str (toString i)) ++ [.str "length"])
    | _, _ => constructArray []

/-- `FromPropertyDescriptor` creates writable, enumerable and configurable fields on a
fresh ordinary object. `shown` is the current name when the property is display-dependent. -/
def Property.descriptorObject (p : Property) (shown : Val) : Obj :=
  let fields := match p with
    | .data v writable .. => [("value", v), ("writable", .bool writable)]
    | .accessor getter setter .. => [("get", getter), ("set", setter)]
    | .unobserved => [] -- readOwnProperty stops before conversion.
    | .named _ writable .. => [("value", shown), ("writable", .bool writable)]
  let fields := fields ++ [("enumerable", .bool p.enumerable), ("configurable", .bool p.configurable)]
  { proto := some objectProto, props := fields.map fun (k, v) => (.str k, .data v true true true) }

def fromPropertyDescriptor : Option Property → M W Val
  | none => pure .undef
  | some p => do
    let shown ← p.descriptorDisplay
    let addr ← alloc (p.descriptorObject shown)
    pure (.obj addr)

/-- String boxing exposes UTF-16 code units and a non-enumerable length. -/
def readStringOwnProperty (s : JSString) (k : PropertyKey) : M W (Option Property) := do
  match stringOwn s k with
  | some v => return some (.data (← lift v) false (k != .str "length") false)
  | none => return none

def readHostOwnProperty (owner : String) (key : PropertyKey) : M W (Option Property) := do
  match ← errorOwnString owner key with
  | some message => pure (message.map fun text => .data (.str text) true false true)
  | none => unknown s!"host value {owner} is inspected"

/-- An own descriptor read consults no prototype and calls no getter. -/
def getOwnPropertyDescriptor (receiver key : Val) : M W Val := do
  match receiver with
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    let k ← toKey key
    fromPropertyDescriptor (← getOwnProperty a k)
  | .str s =>
    let k ← toKey key
    fromPropertyDescriptor (← readStringOwnProperty s k)
  | .host name => fromPropertyDescriptor (← readHostOwnProperty name (← toKey key))
  | .error .. => unknown "an engine error is inspected"
  | _ =>
    let _ ← toKey key
    pure .undef

/-- Check an own property without reading its value or traversing the prototype.
Property-key conversion precedes the receiver check, as in `Object.prototype.hasOwnProperty`. -/
def hasOwnProperty (receiver key : Val) : M W Val := do
  let k ← toKey key
  match receiver with
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .obj a =>
    return .bool (← getOwnProperty a k).isSome
  | .str s => return .bool (stringOwn s k).isSome
  | .host name => return .bool (← readHostOwnProperty name k).isSome
  | .error .. => unknown "an engine error is inspected"
  | _ => pure (.bool false)

/-- [Object.hasOwn](https://tc39.es/ecma262/#sec-object.hasown) performs
`ToObject` before `ToPropertyKey`. For a non-nullish argument, boxing has
no observable effect and the wrapper cannot escape. Reuse the prototype
method's own descriptor check, including string indices and symbol keys.
Effectful key conversion and active descriptor traps stop at that boundary. -/
def objectHasOwn (receiver key : Val) : M W Val :=
  if isNullish receiver then throwErr .type "cannot convert undefined or null to object"
  else hasOwnProperty receiver key

/-- Copy own descriptions to result entries in the order of the key snapshot. -/
def ownDescriptorEntries (read : PropertyKey → M W (Option Property)) :
    List PropertyKey → M W (List (PropertyKey × Property))
  | [] => pure []
  | key :: rest => do
    match ← read key with
    | none => ownDescriptorEntries read rest
    | some property =>
      let descriptor ← fromPropertyDescriptor (some property)
      return (key, .data descriptor true true true) :: (← ownDescriptorEntries read rest)

/-- Read the descriptors of own properties, including the virtual properties of boxed strings. -/
def ownDescriptors : Val → M W (List (PropertyKey × Property))
  | receiver@(.obj a) => do
    ownDescriptorEntries (readOwnProperty a) (← ownKeys receiver)
  | .str s =>
    let keys := (List.range s.length).map (fun i => PropertyKey.str (toString i)) ++ [.str "length"]
    ownDescriptorEntries (readStringOwnProperty s) keys
  | .undef | .null => throwErr .type "cannot convert undefined or null to object"
  | .host name => unknown s!"host value {name} is inspected"
  | .error .. => unknown "an engine error is inspected"
  | _ => pure []

/-- Enumerate own descriptors without reading their values through getters or prototypes.
The result entries are data properties, even for the key `__proto__`. -/
def getOwnPropertyDescriptors (receiver : Val) : M W Val := do
  let props ← ownDescriptors receiver
  Val.obj <$> alloc { proto := some objectProto, props }

end CoreJS

end
