module

@[expose] public section

/-! The realm ECMA-262 specifies: every intrinsic object CreateIntrinsics makes (§ 9.3.2, clauses 20–28 and
Annex B.2) and the properties SetDefaultGlobalBindings gives the global object (§ 19).

The rows, `objects` and `globalProperties`, are in `SpecRealm/Table.lean`, which Bazel generates from the pinned
spec text with [`intrinsics/lean.mjs`](../../../../../intrinsics/README.md). -/

namespace CoreJS.SpecRealm

/-- An intrinsic by the spec's notation, `%Array.prototype%`. The spec names no accessor function:
`get %Map.prototype.size%` is the get function of `Map.prototype.size`. -/
abbrev Id := String

/-- A property key. A symbol key is a well-known symbol, by its `Symbol` member name: `iterator`. -/
inductive Key where
  | str (s : String)
  | symbol (wellKnown : String)
  deriving DecidableEq, Repr

inductive Value where
  | intrinsic (id : Id)
  | string (s : String)
  /-- A Number, by its IEEE 754 binary64 bits. -/
  | number (bits : UInt64)
  | boolean (b : Bool)
  | undefined
  | symbol (wellKnown : String)
  /-- The realm's [[GlobalEnv]].[[GlobalThisValue]]. -/
  | globalThis
  deriving DecidableEq, Repr

/-- An own property. Every built-in function a property holds is an intrinsic of its own. -/
inductive Property where
  | data (key : Key) (value : Value) (writable enumerable configurable : Bool)
  | accessor (key : Key) (get set : Option Id) (enumerable configurable : Bool)
  deriving DecidableEq, Repr

/-- What an intrinsic is besides an ordinary object. -/
inductive Kind where
  | ordinary
  /-- A built-in function object (§ 10.3) with own `"length"` and `"name"` (non-writable, non-enumerable,
  configurable unless `configurable` is false, as for %ThrowTypeError%). -/
  | function (name : String) (length : Nat) (configurable : Bool)
  /-- An Array exotic object of length 0 (%Array.prototype%). -/
  | array
  /-- A String exotic object whose [[StringData]] is the empty String (%String.prototype%). -/
  | string
  /-- [[BooleanData]] (%Boolean.prototype%). -/
  | boolean (b : Bool)
  /-- [[NumberData]], by its bits (%Number.prototype%). -/
  | number (bits : UInt64)
  /-- An immutable prototype exotic object (%Object.prototype%, § 10.4.7). -/
  | immutablePrototype
  deriving DecidableEq, Repr

structure Object where
  id : Id
  proto : Option Id
  extensible : Bool
  kind : Kind
  properties : List Property
  deriving Repr

/-- [OrdinaryGet](https://tc39.es/ecma262/#sec-ordinaryget) returns the value
of an own data property. Only non-writable, non-configurable Number properties
retain their initial value from [CreateIntrinsics](https://tc39.es/ecma262/#sec-createintrinsics). -/
def fixedNumber? (realm : List Object) (owner : Id) (key : String) : Option UInt64 := do
  let receiver ← realm.find? (·.id == owner)
  receiver.properties.findSome? fun
    | .data (.str name) (.number bits) false _ false => if name == key then some bits else none
    | _ => none

end CoreJS.SpecRealm

end
