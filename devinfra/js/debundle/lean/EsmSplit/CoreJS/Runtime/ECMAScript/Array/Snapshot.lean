module

public import EsmSplit.CoreJS.Runtime.Object.Properties

@[expose] public section

/-! Read dense Array data with the native iterator guards. -/

namespace CoreJS

variable {W : World}

def checkArrayIteratorNext : M W Unit := do
  let proto ← getNonProxyObj arrayIteratorProto
  match proto.props.lookup (.str "next") with
  | some (.data (.host "ArrayIterator.prototype.next") ..) =>
    pure ()
  | _ =>
    unknown "array iterator next differs from the modeled intrinsic"

def denseArrayIndices (bound : Nat) (why : String) (o : Obj) : Except Abort (List Nat) := do
  let reason := Abort.unknown why
  unless o.array do throw reason
  let some (.data (.num size) ..) := o.props.lookup (.str "length") | throw reason
  let length := size.toUInt64.toNat
  unless size == Float.ofNat length && length ≤ bound do throw reason
  pure (List.range length)

/-- Read a snapshot of own array elements under the native iterator guards.
The readers here inspect values without changing the array. Holes and
index accessors require the full iterator protocol. -/
def readDenseArrayWith (read : Val → M W α) (bound : Nat) (why : String)
    (v : Val) : M W (List α) := do
  let .obj address := v | unknown "expected a modeled Array"
  let iterator ← lookupProp address (.wellKnownSymbol .iterator)
  if iterator matches some (.data (.host "Array.prototype.values") ..) then
    checkArrayIteratorNext
    let obj ← getNonProxyObj address
    let indices ← lift (denseArrayIndices bound why obj)
    indices.mapM fun i =>
      match obj.props.lookup (.str (toString i)) with
      | some (.data value ..) => read value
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
