import EsmSplit.CoreJS.Eval

open CoreJS

private def newMap (args : List Val) : M World.probe Val :=
  construct 30 (.host "%Map%") args

private def newArray (args : List Val) : M World.probe Val :=
  construct 30 (.host "intrinsic.Array") args

private def lookupMap (map key : Val) : M World.probe Val := do
  let method ← getProp (callFn 30) map (.str "get")
  callFn 30 method map [key]

private def scenario : M World.probe (List Bool) := do
  let nan := Val.num (0.0 / 0.0)
  let negativeZero := Val.num (Float.ofBits 0x8000000000000000)
  let last ← newArray [.str "z", .str "last"]
  let pairs ← newArray [← newArray [.str "z", .str "KeyZ"], ← newArray [.str "y", .str "KeyY"],
    last, ← newArray [nan, .null], ← newArray [negativeZero, .str "zero"]]
  let shortcut ← newMap [pairs]
  setProp (callFn 30) last (.str "1") (.str "changed")
  let empty ← newMap []
  let prototype ← prim (callFn 30) .getPrototypeOf [empty]
  let lookalike ← prim (callFn 30) .create [prototype]
  let branded ← attempt (lookupMap lookalike (.str "z"))
  let badReceiver := match branded with
    | .error (.error .type _) => true
    | _ => false
  pure [shortcut != empty,
    (← prim (callFn 30) .getPrototypeOf [shortcut]) == prototype,
    (← getProp (callFn 30) prototype (.str "constructor")) == .host "%Map%",
    (← lookupMap shortcut (.str "z")) == .str "last",
    (← lookupMap shortcut (.str "y")) == .str "KeyY",
    (← lookupMap shortcut (.str "x")) == .undef,
    (← lookupMap shortcut nan) == .null,
    (← lookupMap shortcut (.num 0)) == .str "zero",
    (← lookupMap empty (.str "z")) == .undef,
    badReceiver]

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Map scenario did not complete")
  let replacedAdder : M World.probe Val := do
    discard (deleteProp (.obj (collectionProto .map)) (.str "set"))
    newMap [← newArray [← newArray [.str "z", .str "KeyZ"]]]
  let absentValue : M World.probe Val := do
    newMap [← newArray [← newArray [.str "z"]]]
  match replacedAdder state, absentValue state with
  | .unknown (.model "Map constructor requires the intrinsic Map.prototype.set") _,
    .unknown (.model "Map entry is not a pair") _ => pure ()
  | _, _ => throw (IO.userError "out-of-scope Map inputs must stop the constructor")
