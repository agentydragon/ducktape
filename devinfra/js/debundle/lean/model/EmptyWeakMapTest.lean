import EsmSplit.CoreJS.Eval

open CoreJS

private def constructWeakMap (args : List Val) : M World.probe Val :=
  construct 30 (.host "%WeakMap%") args

private def scenario : M World.probe (List Bool) := do
  let empty ← construct 30 (.host "intrinsic.Array") []
  let fromArray ← constructWeakMap [empty]
  let noArgument ← constructWeakMap []
  let nullArgument ← constructWeakMap [.null]
  let undefArgument ← constructWeakMap [.undef]
  let prototype ← prim (callFn 30) .getPrototypeOf [noArgument]
  let protoOf (v : Val) := prim (callFn 30) .getPrototypeOf [v]
  return [fromArray != noArgument, (← protoOf fromArray) == prototype,
    (← protoOf nullArgument) == prototype, (← protoOf undefArgument) == prototype,
    (← getProp (callFn 30) prototype (.str "constructor")) == .host "%WeakMap%"]

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "WeakMap scenario did not complete")
  let populated : M World.probe Val := do
    let key ← alloc { proto := some objectProto, props := [] }
    let entry ← construct 30 (.host "intrinsic.Array") [.obj key, .num 1]
    let input ← construct 30 (.host "intrinsic.Array") [entry]
    constructWeakMap [input]
  let replacedAdder : M World.probe Val := do
    discard (deleteProp (.obj (collectionProto .weakMap)) (.str "set"))
    let input ← construct 30 (.host "intrinsic.Array") []
    constructWeakMap [input]
  let replacedIterator : M World.probe Val := do
    let input ← construct 30 (.host "intrinsic.Array") []
    setProp (callFn 30) input (.wellKnownSymbol .iterator) .undef
    constructWeakMap [input]
  match populated state, replacedAdder state, replacedIterator state with
  | .unknown (.model "WeakMap requires an empty Array iterable") _,
    .unknown (.model "WeakMap constructor requires the intrinsic WeakMap.prototype.set") _,
    .unknown (.model "expected the intrinsic Array iterator") _ => pure ()
  | _, _, _ => throw (IO.userError "unsupported WeakMap inputs must stop the constructor")
