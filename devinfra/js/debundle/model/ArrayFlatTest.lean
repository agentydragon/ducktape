module

import CoreJS.Runtime.ECMAScript.Array.Flat
import CoreJS.Machine.Basic
import ModelMachineExpr

public section

open CoreJS

private def advance (rest : List ArrayFlat.Pending) (next : ArrayFlat.Next) :
    Request × List ArrayFlat.Pending :=
  (next.1, next.2.toList ++ rest)

private def flatWorld : World where
  σ := List ArrayFlat.Pending
  init := []
  step := fun _ _ _ state => (.ret .undef, state)
  talk := fun
    | .host fn receiver args false, pending =>
      match ArrayFlat.start fn receiver args with
      | some next => advance pending next
      | none => (.unknown s!"unexpected method {fn}", pending)
    | .value value, pending :: rest => advance rest (ArrayFlat.resume pending value)
    | .threw value, _ :: rest => (.throw value, rest)
    | .value value, [] => (.done value, [])
    | _, pending => (.unknown "unexpected Array.flat conversation", pending)

private def flatWorldWithArrayIsArrayReadFailure : World :=
  { flatWorld with
    hostRef := fun
      | .property (.intrinsic ⟨"%Array%"⟩) "isArray", _ => none
      | ref, state => flatWorld.hostRef ref state }

private def eval (expr : Expr) : M flatWorld Val :=
  ModelTest.runValue 1000 ⟨[], .undef, none⟩ expr

private def call : Call flatWorld := Machine.call 1000

private def flattenWith {W : World} (call : Call W) (array : Val) (args : List Val := []) : M W Val := do
  let method ← getProp call array (.str "flat")
  call method array args

private def flatten (array : Val) (args : List Val := []) : M flatWorld Val :=
  flattenWith call array args

private def traversalCases : M flatWorld (List Bool) := do
  let nested ← Machine.construct 1000 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [.num 1, .num 2, .num 3]
  discard (deleteProp nested (.str "1"))
  let source ← Machine.construct 1000 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [.num 0, nested, .num 4]
  let flattened ← flatten source
  let flatLength ← getProp call flattened (.str "length")
  let flatZero ← getProp call flattened (.str "0")
  let flatOne ← getProp call flattened (.str "1")
  let flatTwo ← getProp call flattened (.str "2")
  let flatThree ← getProp call flattened (.str "3")
  let dense := (← hasProp (.str "0") flattened) == .bool true &&
    (← hasProp (.str "1") flattened) == .bool true &&
    (← hasProp (.str "2") flattened) == .bool true &&
    (← hasProp (.str "3") flattened) == .bool true

  let child ← Machine.construct 1000 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [.num 7]
  let outer ← Machine.construct 1000 (.host (.intrinsic ⟨"%Array%"⟩)) (.host (.intrinsic ⟨"%Array%"⟩)) [child]
  let zeroDepth ← flatten outer [.num 0]
  let originalChild ← getProp call outer (.str "0")
  let zeroDepthChild ← getProp call zeroDepth (.str "0")

  let deep ← eval (.arr [.arr [.arr [.num 9]]])
  let depthTwo ← flatten deep [.num 2]
  let depthTwoLength ← getProp call depthTwo (.str "length")
  let depthTwoValue ← getProp call depthTwo (.str "0")

  pure [flatLength == .num 4 && flatZero == .num 0 && flatOne == .num 1 &&
      flatTwo == .num 3 && flatThree == .num 4,
    dense,
    (← getProp call zeroDepth (.str "length")) == .num 1 && zeroDepthChild == originalChild,
    depthTwoLength == .num 1 && depthTwoValue == .num 9]

private def unsupportedSpecies : M flatWorld Val := do
  let array ← eval (.arr [.num 1])
  let species ← eval (.obj [])
  setProp call array (.str "constructor") species
  flatten array

private def unmodeledSpeciesSymbol : M flatWorld Val :=
  getProp call (.host (.intrinsic ⟨"%Symbol%"⟩)) (.str "species")

private def flatDoesNotReadPublicArrayIsArray : M flatWorldWithArrayIsArrayReadFailure Bool := do
  let eval := ModelTest.runValue 1000 ⟨[], .undef, none⟩
  let call := Machine.call 1000
  let array ← eval (.arr [.num 1, .arr [.num 2]])
  let flattened ← flattenWith call array
  return (← getProp call flattened (.str "length")) == .num 2 &&
    (← getProp call flattened (.str "0")) == .num 1 &&
    (← getProp call flattened (.str "1")) == .num 2

private def checkUnknown (result : Res flatWorld Val) (expected : String) : IO Unit := do
  let reason := match result with
    | .unknown (.model message) _ | .unknown (.world message) _ => message
    | _ => ""
  unless (reason.splitOn expected).length > 1 do
    throw (IO.userError s!"expected Array.flat to refuse {expected}, got {reason}")

def main : IO Unit := do
  let results ← match traversalCases (initialState flatWorld 1 []) with
    | .ok results _ => pure results
    | .unknown reason _ => throw (IO.userError s!"Array.flat traversal failed: {reason.message}")
    | .throw _ _ => throw (IO.userError "Array.flat traversal unexpectedly threw")
    | .fuel => throw (IO.userError "Array.flat traversal exhausted fuel")
    | .violated promise => throw (IO.userError s!"Array.flat traversal violated {promise}")
  unless results == [true, true, true, true] do
    throw (IO.userError s!"Array.flat traversal cases failed: {results}")

  checkUnknown (unsupportedSpecies (initialState flatWorld 1 [])) "unsupported Array.flat receiver or species"
  checkUnknown (unmodeledSpeciesSymbol (initialState flatWorld 1 []))
    "a property of host value %Symbol%"

  let internalBrand ← match flatDoesNotReadPublicArrayIsArray
      (initialState flatWorldWithArrayIsArrayReadFailure 1 []) with
    | .ok result _ => pure result
    | .unknown reason _ => throw (IO.userError s!"Array.flat internal brand check failed: {reason.message}")
    | .throw _ _ => throw (IO.userError "Array.flat internal brand check unexpectedly threw")
    | .fuel => throw (IO.userError "Array.flat internal brand check exhausted fuel")
    | .violated promise => throw (IO.userError s!"Array.flat internal brand check violated {promise}")
  unless internalBrand do
    throw (IO.userError "Array.flat read the public Array.isArray property")

  for result in results do
    IO.println (toString result)
  IO.println (toString internalBrand)

end
