import EsmSplit.CoreJS.Eval

open CoreJS

private def newSet (args : List Val) : M World.probe Val :=
  construct 30 (.host "%Set%") args

private def has (set key : Val) : M World.probe Bool := do
  let method ← getProp (callFn 30) set (.str "has")
  return (← callFn 30 method set [key]) == .bool true

private def size (set : Val) (expected : Nat) : M World.probe Bool := do
  return (← getProp (callFn 30) set (.str "size")) == .num (Float.ofNat expected)

private def scenario : M World.probe (List Bool) := do
  let input ← construct 30 (.host "intrinsic.Array") [.str "iframe", .str "embeddable", .str "image"]
  let editor ← newSet [input]
  setProp (callFn 30) input (.str "0") (.str "changed")
  let nan := Val.num (0.0 / 0.0)
  let negativeZero := Val.num (Float.ofBits 0x8000000000000000)
  let items ← construct 30 (.host "intrinsic.Array") [nan, nan, negativeZero, .num 0, .bool false,
    .str "0", .undef, .null]
  let mixed ← newSet [items]
  let empty ← newSet []
  let prototype ← prim (callFn 30) .getPrototypeOf [empty]
  let lookalike ← prim (callFn 30) .create [prototype]
  let branded ← attempt (has lookalike (.str "image"))
  let badReceiver := match branded with
    | .error (.error .type _) => true
    | _ => false
  let throwing : Obj :=
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "unexpected add lookup")])
        ⟨[], .undef, none⟩ []) }
  let getter ← alloc throwing
  defineOwn (collectionProto .set) (.str "add") { get := some (.obj getter) }
  let nullSet ← newSet [.null]
  let undefinedSet ← newSet [.undef]
  pure [editor != empty,
    (← prim (callFn 30) .getPrototypeOf [editor]) == prototype,
    (← getProp (callFn 30) prototype (.str "constructor")) == .host "%Set%",
    ← size editor 3, ← has editor (.str "iframe"), ← has editor (.str "image"),
    !(← has editor (.str "changed")), ← size mixed 6, ← has mixed nan, ← has mixed negativeZero,
    ← has mixed (.num 0), ← has mixed (.bool false), ← has mixed (.str "0"),
    ← has mixed .null, ← has mixed .undef, badReceiver,
    ← size empty 0, ← size nullSet 0, ← size undefinedSet 0]

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok results _ => IO.println (String.intercalate "\n" (results.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Set scenario did not complete")
  let replacedAdd : M World.probe Val := do
    discard (deleteProp (.obj (collectionProto .set)) (.str "add"))
    let array ← construct 30 (.host "intrinsic.Array") [.str "a", .str "b"]
    newSet [array]
  let replacedIterator : M World.probe Val := do
    let array ← construct 30 (.host "intrinsic.Array") [.str "a", .str "b"]
    setProp (callFn 30) array (.wellKnownSymbol .iterator) .undef
    newSet [array]
  match replacedAdd state, replacedIterator state with
  | .unknown (.model "Set constructor requires the intrinsic Set.prototype.add") _,
    .unknown (.model "expected the intrinsic Array iterator") _ => pure ()
  | _, _ => throw (IO.userError "an overridden add or iterator must stop the constructor")
