module

public import CoreJS.Value.Number
public import CoreJS.State.Basic
public import CoreJS.Runtime.HostCall.Interaction
public import CoreJS.Runtime.ECMAScript.Collections.Intrinsics
public import CoreJS.Runtime.ECMAScript.Error.Basic
public import CoreJS.Runtime.ECMAScript.Promise.Intrinsics
public import CoreJS.Runtime.ECMAScript.Array.Prototype
public import CoreJS.Runtime.ECMAScript.Object.Prototype

@[expose] public section

/-! Conversions on modeled values that run no JavaScript. -/

namespace CoreJS

def needsPrimitive {α : Type} : Except Abort α :=
  .error (.unknown "an object is converted to a primitive")

def inspectsHost {α : Type} (name : HostIdentity) : Except Abort α :=
  .error (.unknown s!"host value {name} is inspected")

/-- Type of a known intrinsic identity, independent of which binding or
property produced it. Opaque identities still require a world observation. -/
def intrinsicType? : HostIdentity → Option TypeofTag
  | (.intrinsic .«%Number%») | (.intrinsic .«%String%») | IntrinsicName.symbol | IntrinsicName.symbolFor | IntrinsicName.symbolKeyFor
  | IntrinsicName.array | Array.isArrayHandle | IntrinsicName.regExp
  | IntrinsicName.function | IntrinsicName.object | Object.createHandle
  | Object.definePropertiesHandle | Object.definePropertyHandle | Object.freezeHandle | Object.hasOwnHandle
  | Object.getOwnPropertyDescriptorsHandle | Object.getOwnPropertyNamesHandle
  | Object.getOwnPropertySymbolsHandle | IntrinsicName.reflectOwnKeys
  | Object.isExtensibleHandle | Object.isFrozenHandle | Object.isSealedHandle
  | Object.preventExtensionsHandle | Object.sealHandle
  | IntrinsicName.reflectIsExtensible | IntrinsicName.reflectPreventExtensions
  | (.intrinsic .«%Set.prototype.add%») | (.intrinsic .«%Set.prototype.has%»)
  | IntrinsicName.throwTypeError | Promise.identity | Error.identity => some .function
  | IntrinsicName.math | IntrinsicName.reflect => some .object
  | id => if staticFunctionIdentities.contains id then some .function
    else (CollectionKind.ofHostHandle? id).map fun _ => .function

def isIntrinsicFunction (name : HostIdentity) : Bool :=
  decide (intrinsicType? name = some .function)

def toBoolean (v : Val) (hostObject : HostIdentity → Option HostObjectIdentity := fun _ => none) : Except Abort Bool :=
  match v with
  | .undef | .null => pure false
  | .bool b => pure b
  | .bigint n => pure (n != 0)
  | .num n => pure (!(n == 0.0 || n.isNaN))
  | .str s => pure (!s.isEmpty)
  | .symbol _ | .obj _ | .error .. => pure true
  | .checkerSymbol _ _ => .error (.unknown probeInspection)
  | .host name =>
    if isIntrinsicFunction name then pure true else
    match hostObject name with
    | some object => pure (!object.htmlDda)
    | none => inspectsHost name

def toNumber : Val → Except Abort Float
  | .undef => pure Num.nan
  | .null => pure 0.0
  | .bool b => pure (if b then 1.0 else 0.0)
  | .bigint _ => .error (.unknown "numeric conversion of BigInt")
  | .num n => pure n
  | .str s => pure ((Num.ofString <$> s.toString?).getD Num.nan)
  | .symbol _ => .error (.error .type "cannot convert a symbol to a number")
  | .obj _ | .error .. => needsPrimitive
  | .checkerSymbol _ _ => .error (.unknown probeInspection)
  | .host name => inspectsHost name

/-- ToLength for primitive inputs. Clamp ToIntegerOrInfinity to the array-like length range. -/
def toLength (arg : Primitive) : Except Abort Nat := do
  let n ← toNumber arg.val
  let maxLength := 9007199254740991
  return if n >= Float.ofNat maxLength then maxLength else (Num.truncInt n).toNat

/-- Clamp a relative index against the length after primitive ToIntegerOrInfinity. -/
def relativeIndex (length : Nat) (arg : Primitive) : Except Abort Nat := do
  let n ← toNumber arg.val
  if n.isInf then return if n < 0 then 0 else length
  let index := Num.truncInt n
  return if index < 0 then (Int.ofNat length + index).toNat else min length index.toNat

def toStr : Val → Except Abort JSString
  | .undef => pure "undefined"
  | .null => pure "null"
  | .bool b => pure (if b then "true" else "false")
  | .bigint n => pure (toString n : String)
  | .num n => pure (Num.toString n : String)
  | .str s => pure s
  | .symbol _ => .error (.error .type "cannot convert a symbol to a string")
  | .obj _ | .error .. => needsPrimitive
  | .checkerSymbol _ _ => .error (.unknown probeInspection)
  | .host name => inspectsHost name

/-- SameValueZero on primitives whose values are represented directly. -/
def Primitive.sameValueZero : Primitive → Primitive → Bool
  | .undef, .undef | .null, .null => true
  | .bool a, .bool b => a == b
  | .bigint a, .bigint b => a == b
  | .num a, .num b => a == b || (a.isNaN && b.isNaN)
  | .str a, .str b => a == b
  | _, _ => false

def isNullish : Val → Bool
  | .undef | .null => true
  | _ => false

end CoreJS

end
