module

public import EsmSplit.CoreJS.Runtime

@[expose] public section

/-! The observable traversal performed by `Array.prototype.includes` on a
modeled Array. Each indexed read is a `Get`, so a hole can be supplied by the
prototype chain. -/

namespace CoreJS.ArrayIncludes

structure Traversal where
  receiver : WVal
  search : WVal
  length : Nat := 0
  index : Nat := 0

inductive Pending where
  | brand (traversal : Traversal)
  | length (traversal : Traversal)
  | item (traversal : Traversal)

abbrev Next := Request × Option Pending

def start (receiver : WVal) (args : List WVal) : Option Next := do
  let [search] := args | none
  let traversal : Traversal := { receiver, search, length := 0, index := 0 }
  return (.call (.host IntrinsicName.arrayIsArray) (.prim .undef) [receiver], some (.brand traversal))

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

def resume (pending : Pending) (result : Told) : Next :=
  match pending, result with
  | _, .threw value => (.throw value, none)
  | .brand traversal, .value (.prim (.bool true)) =>
    (.get traversal.receiver (.prim (.str "length")), some (.length traversal))
  | .brand _, .value (.prim (.bool false)) =>
    (.unknown "Array.includes requires a modeled Array receiver", none)
  | .length traversal, .value (.prim (.num size)) =>
    if size == Float.ofNat size.toUInt64.toNat && size >= 0 && size <= 4294967295 then
      next { traversal with length := size.toUInt64.toNat }
    else
      (.unknown "unsupported Array.includes length", none)
  | .item traversal, .value value =>
    match sameValueZero value traversal.search with
    | some true => (.done (.prim (.bool true)), none)
    | some false => next { traversal with index := traversal.index + 1 }
    | none => (.unknown "unsupported identity in Array.includes", none)
  | _, _ => (.unknown "unexpected Array.includes observation", none)

end CoreJS.ArrayIncludes

end
