module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Snapshot

@[expose] public section

/-! Sort modeled arrays with verified comparator and input restrictions. -/

namespace CoreJS

variable {W : World}

/-- Accept only the comparator form used by the pinned locale selector. Its
body returns a nonzero result even on equal keys. The sort paths below
require distinct keys so the comparator defines an unambiguous order. -/
def sortComparatorKey (fn : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort requires a pure two-parameter string-key comparator"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.cond (.binary .gt (.get (.var a) (.str first)) (.get (.var b) (.str second)))
        (.num positive) (.unary .neg (.num negative)))]) _ _) := fn.code | throw refusal
  unless left != right && left == a && right == b && first == second && positive == 1 && negative == 1 do
    throw refusal
  let some property := first.toString? | throw refusal
  pure property

/-- Snapshot own string data keys only. Accessors, inherited indices, and
non-object values can run code or change the sort inputs. -/
def arraySortKey (array : Obj) (property : String) (index : Nat) : M W JSString := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let obj ← getNonProxyObj address
    if obj.proxy.isSome then unknown "Array.sort requires ordinary records"
    else
      match obj.props.lookup (.str property) with
      | some (.data (.str key) ..) => pure key
      | _ => unknown "Array.sort requires each comparison key to be an own string data property"
  | _ => unknown "Array.sort requires a dense array of modeled objects in own data properties"

def checkArraySortOrder (observedKeys : List (List Nat)) (order : List Nat) (keys : List JSString) :
    Except Abort Unit := do
  let units := keys.map fun key => key.units.map UInt16.toNat
  unless units == observedKeys do
    throw (.unknown "Array.sort input keys differ from the host observation")
  unless units.Nodup do
    throw (.unknown "Array.sort comparison keys are repeated")
  let invalid := Abort.unknown "Array.sort observation is not an ascending UTF-16 permutation"
  let some output := order.mapM (keys[·]?) | throw invalid
  let ascending := (output.zip (output.drop 1)).all fun (left, right) => compare left right == .lt
  unless output.length == keys.length && ascending do throw invalid

def writeArraySortItem (receiver : Val) (snapshot : Obj) (source destination : Nat) : M W Unit :=
  match snapshot.props.lookup (.str (toString source)) with
  | some (.data value ..) => setOnReceiver receiver (.str (toString destination)) value
  | _ => unknown "Array.sort observation names a missing data property"

/-- Replay a witnessed order only after checking the exact comparator, dense
array, own string keys, and the native engine's ascending UTF-16 permutation.
Indexed writes run in order and use strict OrdinarySet semantics. -/
def replayArraySort (property : String) (observedKeys : List (List Nat)) (order : List Nat)
    (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array receiver"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (sortComparatorKey (← getNonProxyObj compareFn))
  if key != property then
    unknown "Array.sort property differs from the host observation"
  else
    let snapshot ← getNonProxyObj target
    let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
      "Array.sort requires an ordinary array length" snapshot)
    let keys ← indices.mapM (arraySortKey snapshot key)
    lift (checkArraySortOrder observedKeys order keys)
    let _ ← order.zipIdx.mapM fun (source, destination) => writeArraySortItem receiver snapshot source destination
    pure receiver

/-- Compute the unique ascending UTF-16 permutation for distinct keys. -/
def distinctStringSortOrder (keys : List JSString) : Except Abort (List Nat) := do
  let sorted := keys.zipIdx.mergeSort (fun (left, _) (right, _) => compare left right != .gt)
  unless (sorted.zip (sorted.drop 1)).all (fun ((left, _), (right, _)) => compare left right == .lt) do
    throw (.unknown "Array.sort comparison keys are repeated")
  pure (sorted.map Prod.snd)

/-- Choose the ascending order for the stock startup witness. This comparator
can return a nonzero value on a self-comparison, so ECMAScript leaves the
engine order implementation-defined. Distinct own string keys let the
witness compute an ascending order without executing observable comparisons. -/
def sortDistinctStringRecords (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (sortComparatorKey (← getNonProxyObj compareFn))
  let snapshot ← getNonProxyObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arraySortKey snapshot key)
  let order ← lift (distinctStringSortOrder keys)
  let _ ← order.zipIdx.mapM fun (source, destination) => writeArraySortItem receiver snapshot source destination
  pure receiver

/-- A pure arithmetic comparator over own numeric tuple fields. -/
def numericTupleComparator (obj : Obj) : Except Abort String := do
  let refusal := Abort.unknown "Array.sort needs a pure numeric tuple comparator or a deployment observation"
  let some (.closure (.mk _ .arrow false [left, right]
      [.ret (.binary .sub (.get (.var a) (.num first)) (.get (.var b) (.num second)))]) _ _) :=
    obj.code | throw refusal
  let index := first.toUInt64.toNat
  unless left != right && left == a && right == b && first == second &&
      first == Float.ofNat index && index < 4294967295 do throw refusal
  pure (toString index)

def arrayNumericSortKey (array : Obj) (property : String) (index : Nat) : M W Float := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let entry ← getNonProxyObj address
    if entry.proxy.isSome then unknown "Array.sort requires ordinary tuples"
    else
      match entry.props.lookup (.str property) with
      | some (.data (.num key) ..) =>
        if key.isNaN || key.isInf then unknown "Array.sort requires finite numeric keys"
        else pure key
      | _ => unknown "Array.sort requires own numeric tuple keys"
  | _ => unknown "Array.sort requires dense modeled tuples"

def sortNumericTuples (receiver comparator : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let .obj compareFn := comparator | unknown "Array.sort requires a modeled comparator"
  let key ← lift (numericTupleComparator (← getNonProxyObj compareFn))
  let snapshot ← getNonProxyObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arrayNumericSortKey snapshot key)
  let order := keys.zipIdx.mergeSort (fun (a, _) (b, _) => a <= b)
  let _ ← order.zipIdx.mapM fun ((_, source), destination) => writeArraySortItem receiver snapshot source destination
  pure receiver

end CoreJS

end
