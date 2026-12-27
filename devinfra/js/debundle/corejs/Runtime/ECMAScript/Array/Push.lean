module

public import CoreJS.Runtime.Dispatch

@[expose] public section

/-! The ordinary-array path through `Array.prototype.push`. Each indexed write
and the final length check remain CoreJS requests, so inherited setters and
property failures run in JavaScript order. Generic objects are conservatively
refused; only ordinary arrays with a supported writable length are modeled. -/

namespace CoreJS.ArrayPush

structure Push where
  array : WVal
  remaining : List WVal
  index : Nat := 0

inductive Stage where
  | brand
  | length
  | written
  | descriptor
  | writable
  | updatedLength

structure Pending where
  push : Push
  stage : Stage

abbrev Next := Request × Option Pending

/-- Start the modeled `Array.prototype.push` path. -/
def start (fn : HostIdentity) (array : WVal) (args : List WVal) : Option Next := do
  if fn != IntrinsicName.arrayPrototypePush then none
  return (.call (.host Array.isArrayHandle) (.prim .undef) [array],
    some ⟨{ array, remaining := args }, .brand⟩)

def next (push : Push) : Next :=
  match push.remaining with
  | value :: remaining =>
    if push.index < 4294967295 then
      (.set push.array (.prim (.str (toString push.index))) value,
        some ⟨{ push with remaining, index := push.index + 1 }, .written⟩)
    else (.unknown "Array.push exceeds the largest array length", none)
  | [] =>
    (.prim .getOwnPropertyDescriptor [push.array, .prim (.str "length")], some ⟨push, .descriptor⟩)

/-- Accept the result when the final writable length already matches the indexed writes. -/
def resume (pending : Pending) (value : WVal) : Next :=
  let push := pending.push
  match pending.stage, value with
  | .brand, .prim (.bool true) =>
    (.get push.array (.prim (.str "length")), some ⟨push, .length⟩)
  | .brand, _ => (.unknown "Array.push requires an ordinary array receiver", none)
  | .length, .prim (.num n) =>
    let index := n.toUInt64.toNat
    if n >= 0 && n == Float.ofNat index && index <= 4294967295 then
      next {push with index}
    else (.unknown "unsupported Array.push length", none)
  | .written, .prim .undef => next push
  | .descriptor, desc@(.handle _) =>
    (.get desc (.prim (.str "writable")), some ⟨push, .writable⟩)
  | .writable, .prim (.bool true) =>
    (.get push.array (.prim (.str "length")), some ⟨push, .updatedLength⟩)
  | .updatedLength, .prim (.num n) =>
    if n == Float.ofNat push.index then (.done value, none)
    else (.unknown "Array.push requires an additional array length change", none)
  | .writable, .prim (.bool false) =>
    (.unknown "Array.push requires a writable array length", none)
  | _, _ => (.unknown "unexpected Array.push observation", none)

end CoreJS.ArrayPush

end
