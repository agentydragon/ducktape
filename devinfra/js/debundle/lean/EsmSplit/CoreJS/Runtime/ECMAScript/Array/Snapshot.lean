module

public import EsmSplit.CoreJS.Runtime.Object.Properties
public import EsmSplit.CoreJS.Runtime.ECMAScript.Array.Prototype

@[expose] public section

/-! Read dense Array data with the native iterator guards. -/

namespace CoreJS

variable {W : World}

def checkArrayIteratorNext : M W Unit := do
  let proto ← getNonProxyObj arrayIteratorProto
  match proto.props.lookup (.str "next") with
  | some (.data (.obj address) ..) =>
    if address == arrayIteratorNextAddr then pure ()
    else unknown "array iterator next differs from the modeled intrinsic"
  | _ =>
    unknown "array iterator next differs from the modeled intrinsic"

/-- Bound the index list by the number of stored properties, plus `holes`
missing indices, before allocating. The caller still checks every index
since some properties may be unrelated. -/
def denseArrayIndices (bound : Nat) (why : String) (o : Obj) (holes : Nat := 0) : Except Abort (List Nat) :=
  match o.array, o.props.lookup (.str "length") with
  | true, some (.data (.num size) ..) =>
    let length := size.toUInt64.toNat
    if size == Float.ofNat length && length ≤ bound && length ≤ o.props.length + holes then
      .ok (List.range length)
    else .error (.unknown why)
  | _, _ => .error (.unknown why)

theorem denseArrayIndices_bounded {bound why o holes indices}
    (found : denseArrayIndices bound why o holes = .ok indices) :
    indices.length ≤ bound ∧ indices.length ≤ o.props.length + holes := by
  unfold denseArrayIndices at found
  split at found <;> try contradiction
  dsimp only at found
  split at found <;> try contradiction
  rename_i valid
  cases found
  simp only [Bool.and_eq_true, decide_eq_true_eq] at valid
  simpa only [List.length_range] using And.intro valid.1.2 valid.2

/-- Read a snapshot of array elements under the native iterator guards.
The readers here inspect values without changing the array. At most 4096
indices may be holes. The iterator
reads a hole with [Get](https://tc39.es/ecma262/#sec-get-o-p), which gives
`undefined` when no object on the prototype chain has that index. An
inherited index or an index accessor requires the full iterator protocol. -/
def readDenseArrayWith (read : Val → M W α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) := do
  let .obj address := v | unknown "expected a modeled Array"
  let iterator ← lookupProp address (.symbol (.wellKnown .iterator))
  if iterator matches some (.data (.host "Array.prototype.values") ..) then
    checkArrayIteratorNext
    let obj ← getNonProxyObj address
    let indices ← lift (denseArrayIndices bound why obj (holes := 4096))
    indices.mapM fun i =>
      match obj.props.lookup (.str (toString i)) with
      | some (.data value ..) => read value
      | none => do
        match ← lookupProp address (.str (toString i)) with
        | none => read .undef
        | some _ => unknown why
      | _ => unknown why
  else
    unknown "expected the intrinsic Array iterator"

def readDenseArray (convert : Val → Option α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) :=
  readDenseArrayWith (fun item =>
    match convert item with
    | some value => pure value
    | none => unknown why) bound why v

end CoreJS

end
