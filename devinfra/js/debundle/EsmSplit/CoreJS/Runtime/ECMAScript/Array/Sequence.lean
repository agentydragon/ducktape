module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! Restricted Array.prototype.reverse and join protocols. Reverse handles
present index pairs; join handles primitive elements and separators. Each
indexed read and write goes through the normal evaluator. -/

namespace CoreJS.ArraySequence

inductive Pending where
  | reverseLength (receiver : WVal)
  | reverseHasLower (receiver : WVal) (length index : Nat)
  | reverseLower (receiver : WVal) (length index : Nat)
  | reverseHasUpper (receiver lower : WVal) (length index : Nat)
  | reverseUpper (receiver lower : WVal) (length index : Nat)
  | reverseSetUpper (receiver lower : WVal) (length index : Nat)
  | reverseNext (receiver : WVal) (length index : Nat)
  | joinLength (receiver separator : WVal)
  | joinItem (receiver : WVal) (separator result : JSString) (length index : Nat)

abbrev Next := Request × Option Pending

def propertyName (key : String) : WVal := .prim (.str key)

def reverseFrom (receiver : WVal) (length index : Nat) : Next :=
  if index < length / 2 then
    (.has (propertyName (toString index)) receiver, some (.reverseHasLower receiver length index))
  else (.done receiver, none)

def start (name : String) (receiver : WVal) (args : List WVal) : Option Next :=
  match name, receiver with
  | IntrinsicName.arrayPrototypeReverse, .handle _ =>
    some (.get receiver (propertyName "length"), some (.reverseLength receiver))
  | IntrinsicName.arrayPrototypeJoin, .handle _ =>
    some (.get receiver (propertyName "length"), some (.joinLength receiver (args.headD (.prim .undef))))
  | _, _ => none

def resume (pending : Pending) (v : WVal) : Next :=
  match pending with
  | .reverseLength receiver =>
    match v with
    | .prim (.num n) =>
      let length := n.toUInt64.toNat
      if n == Float.ofNat length && length <= 4294967295 then
        reverseFrom receiver length 0
      else (.unknown "Array.reverse requires an integer length", none)
    | _ => (.unknown "Array.reverse requires a modeled length", none)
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
  | .joinLength receiver separator =>
    let bounds := match v, separator with
      | .prim (.num n), .prim p => do
        let length := n.toUInt64.toNat
        guard (n == Float.ofNat length && length <= 4294967295)
        let sep ← match p with
          | .undef => some (JSString.text ",")
          | _ => (toStr p.val).toOption
        return (length, sep)
      | _, _ => none
    match bounds with
    | some (0, _) => (.done (.prim (.str "")), none)
    | some (length, sep) =>
      (.get receiver (propertyName "0"), some (.joinItem receiver sep "" length 0))
    | none => (.unknown "Array.join requires an integer length and primitive separator", none)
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
