module

public import CoreJS.Value.Number
public import CoreJS.State.Basic

@[expose] public section

/-! Array construction, array literal objects, and the array brand check. -/

namespace CoreJS

variable {W : World}

/-- An Array constructor result. A numeric single argument sets the length
without creating an indexed property; all other arguments create dense data
properties. Keeping length separate avoids allocating billions of holes. -/
def constructedArrayObject (length : Nat) (values : List Val) : Obj :=
  { proto := some arrayProto, kind := .array,
    props :=
      (values.zipIdx.map fun (v, i) =>
        (PropertyKey.str (toString i), Property.data v true true true)) ++
        [(PropertyKey.str "length",
            Property.data (.num (Float.ofNat length)) true false false)] }

/-- Layout for `Array(...)` and `new Array(...)`, or `none` for an invalid length.
The one-number form accepts exactly a uint32 length, including negative zero. -/
def constructedArray? : List Val → Option Obj
  | [.num n] =>
    let length := (Num.truncInt n).toNat
    if n == Float.ofNat length && length ≤ 4294967295 then some (constructedArrayObject length []) else none
  | args => if args.length ≤ 4294967295 then some (constructedArrayObject args.length args) else none

def constructArray (args : List Val) : M W Val :=
  match constructedArray? args with
  | some o => .obj <$> alloc o
  | none => Error.raiseNative .range "invalid array length"

/-- Follow live Proxy slots without consulting any handler. At the bound
require an ordinary target, so a deeper chain never reports a false brand. -/
def arrayBrand : Nat → Addr → M W Val
  | 0, a => do return .bool (← getNonProxyObj a).array
  | depth + 1, a => do
    match ← inspectProxy (.obj a) with
    | some proxy => arrayBrand depth proxy.target
    | none => return .bool (← getNonProxyObj a).array

/-- [IsArray](https://tc39.es/ecma262/#sec-isarray) covers the two Proxy
layers constructible in CoreJS. Opaque proxies belong to the host. -/
def arrayIsArray : Val → M W Val
  | .obj a => arrayBrand 2 a
  | .probe _ => unknown "a checker symbol is inspected"
  | .host name => unknown s!"cannot determine the array brand of host value {name}"
  | _ => pure (.bool false)

/-- The raw and cooked objects have Array.prototype, frozen own indices and frozen length.
The cooked object's non-enumerable raw property points to the separately frozen raw array. -/
def templateArrayObject (values : List Val) (raw : Option Val) : Obj :=
  let items :=
    values.zipIdx.map fun (v, i) => (PropertyKey.str (toString i), Property.data v false true false)
  let length :=
    (PropertyKey.str "length", Property.data (.num (Float.ofNat values.length)) false false false)
  let extra := raw.toList.map fun v => (PropertyKey.str "raw", Property.data v false false false)
  { proto := some arrayProto, kind := .array, extensible := false, props := items ++ [length] ++ extra }

/-- Array elisions increase length without defining the corresponding index. -/
def sparseArrayObject (holes : List Nat) (values : List Val) : Obj :=
  let items :=
    (values.zipIdx.filter fun (_, i) => !(holes.contains i)).map fun (v, i) =>
      (PropertyKey.str (toString i), Property.data v true true true)
  { proto := some arrayProto, kind := .array,
    props :=
      items ++
        [(PropertyKey.str "length",
            Property.data (.num (Float.ofNat values.length)) true false false)] }

end CoreJS

end
