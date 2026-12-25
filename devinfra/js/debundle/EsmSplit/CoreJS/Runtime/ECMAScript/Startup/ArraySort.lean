module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Sort

@[expose] public section

/-! The startup profile recognizes supported deployment comparator shapes.
The core operations still validate their input snapshots and observed orders
against the live heap before writing the receiver. -/

namespace CoreJS.ECMAScriptStartup.ArraySort

open CoreJS

/-- Accept the profile's comparator: two parameters, matching own-property
reads, a strict greater-than test, and signed unit results. The false branch
returns -1 even when both keys are equal, so this comparator is inconsistent
under ECMA-262's comparator requirements. The specification therefore does
not guarantee an ascending order; the deployment profile selects its observed
ascending UTF-16 order as a witness and restricts this shortcut to distinct
own string keys. See
[Array.prototype.sort](https://tc39.es/ecma262/#sec-array.prototype.sort) and
[SortIndexedProperties](https://tc39.es/ecma262/#sec-sortindexedproperties). -/
def stringKeyComparator (fn : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort requires a pure two-parameter string-key comparator"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.cond (.binary .gt (.get (.var a) (.str first)) (.get (.var b) (.str second)))
        (.num positive) (.unary .neg (.num negative)))]) _ _) := fn.code | throw refusal
  unless left != right && left == a && right == b && first == second && positive == 1 && negative == 1 do
    throw refusal
  let some property := first.toString? | throw refusal
  pure property

/-- Recognize the profile's subtraction comparator over one finite tuple index. -/
def numericTupleComparator (obj : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort needs a pure numeric tuple comparator or a deployment observation"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.binary .sub (.get (.var a) (.num first)) (.get (.var b) (.num second)))]) _ _) :=
    obj.code | throw refusal
  let index := first.toUInt64.toNat
  unless left != right && left == a && right == b && first == second &&
      first == Float.ofNat index && index < 4294967295 do throw refusal
  pure (toString index)

/-- Check the live comparator before applying an externally observed order.
The core operation checks the dense receiver snapshot and validates that the
observation is its ascending UTF-16 permutation. -/
def replay (property : String) (observedKeys : List (List Nat)) (order : List Nat)
    (receiver comparator : Val) : M W Val := do
  let .obj _ := receiver | unknown "Array.sort requires a modeled array receiver"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (stringKeyComparator (← getNonProxyObj compareFn))
  if key != property then
    unknown "Array.sort property differs from the host observation"
  else
    CoreJS.replayArraySort key observedKeys order receiver

/-- Recognize the profile comparator, then run the reusable distinct-string sort. -/
def distinctStringRecords (receiver comparator : Val) : M W Val := do
  let .obj _ := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (stringKeyComparator (← getNonProxyObj compareFn))
  CoreJS.sortDistinctStringRecords key receiver

/-- Recognize the profile comparator, then run the reusable numeric tuple sort. -/
def numericTuples (receiver comparator : Val) : M W Val := do
  let .obj _ := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (numericTupleComparator (← getNonProxyObj compareFn))
  CoreJS.sortNumericTuples key receiver

end CoreJS.ECMAScriptStartup.ArraySort

end
