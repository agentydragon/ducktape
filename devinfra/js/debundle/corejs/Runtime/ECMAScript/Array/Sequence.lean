module

public import CoreJS.Runtime.ECMAScript.LengthOfArrayLike

@[expose] public section

/-! [reverse](https://tc39.es/ecma262/#sec-array.prototype.reverse) and
[join](https://tc39.es/ecma262/#sec-array.prototype.join) on modeled objects,
including borrowed methods. LengthOfArrayLike runs once, before traversal and
separator conversion. Its getters and calls can mutate the receiver or throw.
Reverse handles present index pairs; join handles primitive elements and
separators. Each indexed read and write goes through the normal evaluator. -/

namespace CoreJS.ArraySequence

inductive Method where
  | reverse
  | join (separator : WVal)

inductive Pending where
  | length (receiver : WVal) (method : Method) (pending : LengthOfArrayLike.Pending)
  | reverseHasLower (receiver : WVal) (length index : Nat)
  | reverseLower (receiver : WVal) (length index : Nat)
  | reverseHasUpper (receiver lower : WVal) (length index : Nat)
  | reverseUpper (receiver lower : WVal) (length index : Nat)
  | reverseSetUpper (receiver lower : WVal) (length index : Nat)
  | reverseNext (receiver : WVal) (length index : Nat)
  | joinItem (receiver : WVal) (separator result : JSString) (length index : Nat)

abbrev Next := Request × Option Pending

def propertyName (key : String) : WVal := .prim (.str key)

def reverseFrom (receiver : WVal) (length index : Nat) : Next :=
  if index < length / 2 then
    (.has (propertyName (toString index)) receiver, some (.reverseHasLower receiver length index))
  else (.done receiver, none)

def start (name : HostIdentity) (receiver : WVal) (args : List WVal) : Option Next := do
  let method : Method ← match name with
    | IntrinsicName.arrayPrototypeReverse => some .reverse
    | IntrinsicName.arrayPrototypeJoin => some (.join (args.headD (.prim .undef)))
    | _ => none
  match receiver with
  | .handle _ => return LengthOfArrayLike.start receiver (.length receiver method)
  | .prim .null | .prim .undef => return (.throw (.error .type "nullish array method receiver"), none)
  | _ => none

def afterLength (receiver : WVal) (method : Method) (length : Nat) : Next :=
  if length > 4294967295 then (.unknown "unsupported array length", none)
  else match method with
  | .reverse => reverseFrom receiver length 0
  | .join separator =>
    let sep := match separator with
      | .prim .undef => some (JSString.text ",")
      | .prim p => (toStr p.val).toOption
      | _ => none
    match sep with
    | none => (.unknown "Array.join requires a primitive separator", none)
    | some sep =>
      if length == 0 then (.done (.prim (.str "")), none)
      else (.get receiver (propertyName "0"), some (.joinItem receiver sep "" length 0))

def resume (pending : Pending) (v : WVal) : Next :=
  match pending with
  | .length receiver method p =>
    LengthOfArrayLike.resume (.length receiver method) (afterLength receiver method) p v
  | .reverseHasLower receiver length index =>
    if v matches .prim (.bool true) then
      (.get receiver (propertyName (toString index)), some (.reverseLower receiver length index))
    else (.unknown "Array.reverse requires present paired indices", none)
  | .reverseLower receiver length index =>
    (.has (propertyName (toString (length - index - 1))) receiver,
      some (.reverseHasUpper receiver v length index))
  | .reverseHasUpper receiver lower length index =>
    if v matches .prim (.bool true) then
      (.get receiver (propertyName (toString (length - index - 1))),
        some (.reverseUpper receiver lower length index))
    else (.unknown "Array.reverse requires present paired indices", none)
  | .reverseUpper receiver lower length index =>
    (.set receiver (propertyName (toString index)) v,
      some (.reverseSetUpper receiver lower length index))
  | .reverseSetUpper receiver lower length index =>
    (.set receiver (propertyName (toString (length - index - 1))) lower,
      some (.reverseNext receiver length (index + 1)))
  | .reverseNext receiver length index => reverseFrom receiver length index
  | .joinItem receiver separator result length index =>
    let item := match v with
      | .prim .undef | .prim .null => some (JSString.text "")
      | .prim p => (toStr p.val).toOption
      | _ => none
    match item with
    | none => (.unknown "Array.join requires primitive elements", none)
    | some item =>
      let result := if index == 0 then item else result ++ separator ++ item
      let next := index + 1
      if next < length then
        (.get receiver (propertyName (toString next)), some (.joinItem receiver separator result length next))
      else (.done (.prim (.str result)), none)

end CoreJS.ArraySequence

end
