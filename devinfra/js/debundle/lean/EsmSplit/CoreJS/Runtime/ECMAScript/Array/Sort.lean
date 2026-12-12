module

public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Snapshot

@[expose] public section

/-! Reusable checked sorting and permutation operations for modeled arrays. -/

namespace CoreJS

variable {W : World}

/-- Snapshot own string data keys only. Accessors, inherited indices, and
non-object values can run code or change the sort inputs. getNonProxyObj
rejects proxy objects before their properties are inspected. -/
def arraySortKey (array : Obj) (property : String) (index : Nat) : M W JSString := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let obj ← getNonProxyObj address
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

def writeArraySortOrder (receiver : Val) (snapshot : Obj) (order : List Nat) : M W Unit := do
  let _ ← order.zipIdx.mapM fun (source, destination) =>
    writeArraySortItem receiver snapshot source destination
  pure ()

/-- Replay a profile-provided order only after checking the dense array, own
string keys, and ascending UTF-16 permutation against the current heap.
ECMA-262 leaves ordering to SortIndexedProperties and the supplied comparator;
the profile's order is accepted only when its observed keys still match and it
is the selected ascending witness. Indexed writes run in order and use strict
OrdinarySet semantics. See
[SortIndexedProperties](https://tc39.es/ecma262/#sec-sortindexedproperties). -/
def replayArraySort (property : String) (observedKeys : List (List Nat)) (order : List Nat)
    (receiver : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array receiver"
  let snapshot ← getNonProxyObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arraySortKey snapshot property)
  lift (checkArraySortOrder observedKeys order keys)
  let _ ← writeArraySortOrder receiver snapshot order
  pure receiver

/-- Compute the unique ascending UTF-16 permutation for distinct keys. -/
def distinctStringSortOrder (keys : List JSString) : Except Abort (List Nat) := do
  let sorted := keys.zipIdx.mergeSort (fun (left, _) (right, _) => compare left right != .gt)
  unless (sorted.zip (sorted.drop 1)).all (fun ((left, _), (right, _)) => compare left right == .lt) do
    throw (.unknown "Array.sort comparison keys are repeated")
  pure (sorted.map Prod.snd)

/-- Sort records by a property whose values are distinct strings. The profile
selects ascending UTF-16 order for its inconsistent comparator; ECMA-262 does
not guarantee this order. Ordinary objects, dense array entries, own string
data properties, and distinct keys make the snapshot and writes sufficient for
this supported domain. See
[Array.prototype.sort](https://tc39.es/ecma262/#sec-array.prototype.sort). -/
def sortDistinctStringRecords (property : String) (receiver : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let snapshot ← getNonProxyObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arraySortKey snapshot property)
  let order ← lift (distinctStringSortOrder keys)
  let _ ← writeArraySortOrder receiver snapshot order
  pure receiver

def arrayNumericSortKey (array : Obj) (property : String) (index : Nat) : M W Float := do
  match array.props.lookup (.str (toString index)) with
  | some (.data (.obj address) ..) =>
    let entry ← getNonProxyObj address
    match entry.props.lookup (.str property) with
    | some (.data (.num key) ..) =>
      if key.isNaN || key.isInf then unknown "Array.sort requires finite numeric keys"
      else pure key
    | _ => unknown "Array.sort requires own numeric tuple keys"
  | _ => unknown "Array.sort requires dense modeled tuples"

/-! This profile-compatible operation handles dense arrays of ordinary tuple
objects with own finite numeric keys. The recognized subtraction comparator
returns zero on equal keys, so stable numeric ordering is justified for this
domain by the ECMAScript sort contract. -/
def sortNumericTuples (property : String) (receiver : Val) : M W Val := do
  let .obj target := receiver | unknown "Array.sort requires a modeled array"
  let snapshot ← getNonProxyObj target
  let indices ← lift (denseArrayIndices (min snapshot.props.length 4294967295)
    "Array.sort requires an ordinary array length" snapshot)
  let keys ← indices.mapM (arrayNumericSortKey snapshot property)
  let order := keys.zipIdx.mergeSort (fun (a, _) (b, _) => a <= b)
  let _ ← writeArraySortOrder receiver snapshot (order.map Prod.snd)
  pure receiver

end CoreJS

end
