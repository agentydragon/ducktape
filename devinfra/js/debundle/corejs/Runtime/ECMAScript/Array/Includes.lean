module

public import CoreJS.Runtime.Dispatch

@[expose] public section

/-! [Array.prototype.includes](https://tc39.es/ecma262/#sec-array.prototype.includes)
reads length once, then visits indexed properties with Get, including holes. For
objects ToObject is identity. A primitive string has its own length and every
in-range index, so these reads also agree with its boxed representation.
Converting an object-valued length or offset may invoke user code and stops
this path. A zero length returns before converting the offset. -/

namespace CoreJS.ArrayIncludes

structure Traversal where
  receiver : WVal
  search : WVal
  length : Nat := 0
  index : Nat := 0

inductive Pending where
  | length (traversal : Traversal) (fromIndex : WVal)
  | item (traversal : Traversal)

abbrev Next := Request × Option Pending

def start (receiver : WVal) (args : List WVal) : Next :=
  match receiver with
  | .prim .null | .prim .undef => (.throw (.error .type "Array.prototype.includes called on null or undefined"), none)
  | .prim (.str _) | .handle _ | .host _ | .error .. =>
    let traversal : Traversal := { receiver, search := args.headD (.prim .undef) }
    (.get receiver (.prim (.str "length")), some (.length traversal (args[1]?.getD (.prim .undef))))
  | _ => (.unknown "Array.includes requires boxing this receiver", none)

def indexKey (index : Nat) : WVal := .prim (.str (toString index))

def next (traversal : Traversal) : Next :=
  if traversal.index < traversal.length then
    (.get traversal.receiver (indexKey traversal.index), some (.item traversal))
  else
    (.done (.prim (.bool false)), none)

/-- SameValueZero for primitives and canonical CoreJS object handles. Host and
error identities are opaque, so comparing them remains unsupported. -/
def sameValueZero : WVal → WVal → Option Bool
  | .prim a, .prim b => some (a.sameValueZero b)
  | .handle a, .handle b => some (a == b)
  | .prim _, .handle _ | .handle _, .prim _ => some false
  | _, _ => none

def numericArgument (name : String) : WVal → Except Abort Primitive
  | .prim p => pure p
  | .wellKnownSymbol _ => throw (.error .type "cannot convert a symbol to a number")
  | _ => throw (.unknown s!"Array.includes requires primitive {name} conversion")

def beginTraversal (t : Traversal) (lengthValue fromIndex : WVal) : Except Abort Next := do
  let length ← toLength (← numericArgument "length" lengthValue)
  if length == 0 then return (.done (.prim (.bool false)), none)
  let index ← relativeIndex length (← numericArgument "fromIndex" fromIndex)
  return next { t with length, index }

def resume (pending : Pending) (result : Told) : Next :=
  match pending, result with
  | _, .threw value => (.throw value, none)
  | .length traversal fromIndex, .value length =>
    match beginTraversal traversal length fromIndex with
    | .ok step => step
    | .error (.error kind message) => (.throw (.error kind message), none)
    | .error (.resource bound) => (.resource bound, none)
    | .error (.unknown reason) => (.unknown reason, none)
  | .item traversal, .value value =>
    match sameValueZero value traversal.search with
    | some true => (.done (.prim (.bool true)), none)
    | some false => next { traversal with index := traversal.index + 1 }
    | none => (.unknown "unsupported identity in Array.includes", none)
  | _, _ => (.unknown "unexpected Array.includes observation", none)

end CoreJS.ArrayIncludes

end
