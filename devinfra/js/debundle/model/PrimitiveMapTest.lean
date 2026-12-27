module

import CoreJS.Machine.Basic

public section

open CoreJS

private def call : Call World.probe := Machine.call 30

private def newMap (args : List Val) : M World.probe Val :=
  Machine.construct 30 (.host (.intrinsic ⟨"%Map%"⟩)) (.host (.intrinsic ⟨"%Map%"⟩)) args

private def newArray (args : List Val) : M World.probe Val :=
  Machine.construct 30 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) args

private def lookupMap (map key : Val) : M World.probe Val := do
  let method ← getProp call map (.str "get")
  call method map [key]

private def hasMap (map : Val) (args : List Val) : M World.probe Val := do
  let method ← getProp call map (.str "has")
  call method map args

private def setMap (map key value : Val) : M World.probe Val := do
  let method ← getProp call map (.str "set")
  call method map [key, value]

private def scenario : M World.probe (List Bool) := do
  let nan := Val.num (0.0 / 0.0)
  let negativeZero := Val.num (Float.ofBits 0x8000000000000000)
  let last ← newArray [.str "z", .str "last"]
  let pairs ← newArray [← newArray [.str "z", .str "KeyZ"], ← newArray [.str "y", .str "KeyY"],
    last, ← newArray [nan, .null], ← newArray [negativeZero, .str "zero"]]
  let shortcut ← newMap [pairs]
  setProp call last (.str "1") (.str "changed")
  let empty ← newMap []
  let prototype ← prim call .getPrototypeOf [empty]
  let lookalike ← prim call .create [prototype]
  let branded ← attempt (lookupMap lookalike (.str "z"))
  let badGetReceiver := match branded with
    | .error (.error .type _) => true
    | _ => false
  let badSet ← attempt (setMap lookalike (.str "z") (.str "value"))
  let badSetReceiver := match badSet with
    | .error (.error .type _) => true
    | _ => false
  let badHas ← attempt (hasMap lookalike [.str "z"])
  let badHasReceiver := match badHas with
    | .error (.error .type _) => true
    | _ => false
  let mutation ← newMap []
  let firstSet ← setMap mutation (.str "a") (.num 1)
  let firstNanSet ← setMap mutation nan (.str "first NaN")
  let duplicateNanSet ← setMap mutation (Val.num (0.0 / 0.0)) (.str "last NaN")
  let firstZeroSet ← setMap mutation negativeZero (.str "first zero")
  let duplicateZeroSet ← setMap mutation (.num 0) (.str "last zero")
  let undefinedKey ← newMap []
  discard (setMap undefinedKey .undef .undef)
  let mutationEntries ← readMap mutation
  let mutationOrderAndCanonicalZero := match mutationEntries with
    | [(.prim (.str "a"), .num firstValue), (.prim (.num nanKey), .str "last NaN"),
        (.prim (.num zeroKey), .str "last zero")] =>
      firstValue == 1 && nanKey.isNaN && zeroKey.toBits == 0
    | _ => false
  let original ← newArray [.num 1]
  let pair ← newArray [.str "object", original]
  let objectMap ← newMap [← newArray [pair]]
  setProp call pair (.str "1") .null
  let initialIdentity := (← lookupMap objectMap (.str "object")) == original
  let replacement ← newArray [.num 2]
  let updated ← setMap objectMap (.str "object") replacement
  let retrieved ← lookupMap objectMap (.str "object")
  setProp call replacement (.str "0") (.num 3)
  let pairTrap ← alloc
    { proto := some functionProto, props := [],
      code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "pair property read")])
        ⟨[], .undef, none⟩ []) }
  let genericPair ← alloc
    { proto := some objectProto,
      props := [(.str "0", .data (.str "generic") true true true),
        (.str "1", .data (.str "pair") true true true),
        (.str "length", .accessor (.obj pairTrap) .undef true true),
        (.symbol (.wellKnown .iterator), .accessor (.obj pairTrap) .undef true true)] }
  let genericPairMap ← newMap [← newArray [.obj genericPair]]
  let shortPairMap ← newMap [← newArray [← newArray [.str "short"]]]
  let rerouted ← newMap []
  discard (setMap rerouted (.str "entry") (.num 42))
  setProp call rerouted (.str "get") (← getProp call rerouted (.str "has"))
  pure [shortcut != empty,
    (← prim call .getPrototypeOf [shortcut]) == prototype,
    (← getProp call prototype (.str "constructor")) == .host (.intrinsic ⟨"%Map%"⟩),
    (← lookupMap shortcut (.str "z")) == .str "last",
    (← lookupMap shortcut (.str "y")) == .str "KeyY",
    (← lookupMap shortcut (.str "x")) == .undef,
    (← lookupMap shortcut nan) == .null,
    (← lookupMap shortcut (.num 0)) == .str "zero",
    (← lookupMap empty (.str "z")) == .undef,
    badGetReceiver, badSetReceiver,
    firstSet == mutation, firstNanSet == mutation, duplicateNanSet == mutation,
    firstZeroSet == mutation, duplicateZeroSet == mutation,
    (← lookupMap mutation nan) == .str "last NaN",
    (← lookupMap mutation negativeZero) == .str "last zero",
    (← lookupMap mutation (.num 0)) == .str "last zero",
    mutationEntries.length == 3, mutationOrderAndCanonicalZero,
    initialIdentity, updated == objectMap, retrieved == replacement,
    (← getProp call retrieved (.str "0")) == .num 3,
    (← hasMap shortcut [.str "z"]) == .bool true,
    (← hasMap shortcut [.str "x"]) == .bool false,
    (← hasMap shortcut [nan]) == .bool true,
    (← hasMap shortcut [.num 0]) == .bool true,
    (← hasMap undefinedKey []) == .bool true,
    (← hasMap empty []) == .bool false, badHasReceiver,
    (← lookupMap genericPairMap (.str "generic")) == .str "pair",
    (← hasMap shortPairMap [.str "short"]) == .bool true,
    (← lookupMap shortPairMap (.str "short")) == .undef,
    (← lookupMap rerouted (.str "entry")) == .bool true]

private def unrepresentedMapKey : M World.probe Val := do
  let map ← newMap []
  setMap map (.host (.embedder "opaque key")) (.str "value")

def main : IO Unit := do
  let state := { initialState World.probe 1 [] with region := 1 }
  match scenario state with
  | .ok values _ => IO.println (String.intercalate "\n" (values.map toString))
  | .unknown why _ => throw (IO.userError why.message)
  | _ => throw (IO.userError "Map scenario did not complete")
  let replacedAdder : M World.probe Val := do
    discard (deleteProp (.obj (collectionProto .map)) (.str "set"))
    newMap [← newArray [← newArray [.str "z"]]]
  let absentValue : M World.probe Bool := do
    let map ← newMap [← newArray [← newArray [.str "z"]]]
    pure ((← hasMap map [.str "z"]) == .bool true && (← lookupMap map (.str "z")) == .undef)
  let accessorPair : M World.probe Val := do
    let getter ← alloc
      { proto := some functionProto, props := [],
        code := some (.closure (.mk (.fixed "get") .method false [] [.throw (.str "pair getter")])
          ⟨[], .undef, none⟩ []) }
    let pair ← alloc
      { proto := some objectProto,
        props := [(.str "0", .accessor (.obj getter) .undef true true),
          (.str "1", .data (.str "value") true true true)] }
    newMap [← newArray [.obj pair]]
  let primitivePair : M World.probe Val := do
    newMap [← newArray [.str "st"]]
  let keyResult := unrepresentedMapKey state
  let constructorObjectKey : M World.probe Val := do
    newMap [← newArray [← newArray [.host (.embedder "opaque key"), .str "value"]]]
  let hasObjectKey : M World.probe Val := do
    let map ← newMap []
    hasMap map [.host (.embedder "opaque key")]
  match replacedAdder state, absentValue state with
  | .unknown (.model "Map constructor requires the intrinsic Map.prototype.set") _,
    .ok true _ => pure ()
  | _, _ => throw (IO.userError "out-of-scope Map inputs must stop the constructor")
  match keyResult, constructorObjectKey state with
  | .unknown (.model "Map.set requires a represented key") _,
    .unknown (.model "Map entries require represented keys") _ => pure ()
  | _, _ => throw (IO.userError "Map.set and Map construction must refuse unrepresented object keys")
  match accessorPair state with
  | .unknown (.model "Map entry Get requires an effectful accessor call") _ => pure ()
  | _ => throw (IO.userError "Map construction must not succeed after dropping entry getter effects")
  match primitivePair state with
  | .unknown (.model "Map entry rejection may invoke the outer iterator's return method") _ => pure ()
  | _ => throw (IO.userError "Map construction must stop when primitive entry closure effects are unmodeled")
  match hasObjectKey state with
  | .unknown (.model "Map.has requires a represented key") _ => pure ()
  | _ => throw (IO.userError "Map.has must refuse unrepresented object keys")
  let getObjectKey : M World.probe Val := do
    lookupMap (← newMap []) (.host (.embedder "opaque key"))
  match getObjectKey state with
  | .unknown (.model "Map.get requires a represented key") _ => pure ()
  | _ => throw (IO.userError "Map.get must refuse unrepresented object keys locally")
  let opaqueReceiver : M World.probe Val := do
    let method ← getProp call (← newMap []) (.str "get")
    call method (.host (.embedder "opaque")) [.str "key"]
  let unsupportedMethod : M World.probe Val := do
    let map ← newMap []
    call (← getProp call map (.str "delete")) map [.str "key"]
  match opaqueReceiver state, unsupportedMethod state with
  | .unknown (.world "host function %Map.prototype.get% is called") _,
    .unknown (.world "host function %Map.prototype.delete% is called") _ => pure ()
  | _, _ => throw (IO.userError "opaque Map receivers and unmodeled methods must reach the world")

end
