module

import CoreJS.Modules.ProgramLink
import CoreJS.Runtime.EvalOps

public section

open CoreJS

private def realm : World := { World.probe with errorRealm := some .node }

private def noCall : Call realm := fun _ _ _ => unknown "unexpected call"

private def capture (op : BinOp) (left right : Val) (kind : NativeErrorKind)
    (name message : String) (state : State realm) : IO Unit := do
  let failure : M realm Val := applyBinary noCall op left right
  let .ok (.error (.obj first)) afterFirst := attempt failure state
    | throw (IO.userError s!"expected a catchable {name} error")
  let .ok (.error (.obj second)) afterSecond := attempt failure afterFirst
    | throw (IO.userError s!"second {name} error was not catchable")
  let some firstObject := afterSecond.objAt first
    | throw (IO.userError s!"first {name} was not retained")
  let messageProperty := firstObject.props.lookup (.str "message")
  let expectedPrototype := errorFamilyProto true (some kind)
  let correctPrototype := firstObject.proto == some expectedPrototype
  let correctMessage := messageProperty == some (.data (.str message) true false true)
  unless correctPrototype && correctMessage && first != second do
    throw (IO.userError s!"{name} error observation differs from the Node snapshot")
  IO.println s!"{name}\t{message}\t{correctPrototype}\t{correctMessage}\t{first != second}"

def main : IO Unit := do
  let state : State realm := { initialState realm 1 [] with region := 1 }
  capture .div (.bigint 42) (.bigint 0) .range "RangeError" "Division by zero" state
  capture .mod (.bigint 42) (.bigint 0) .range "RangeError" "Division by zero" state
  capture .exp (.bigint 2) (.bigint (-1)) .range "RangeError" "undefined must be positive" state
  capture .ushr (.bigint 42) (.bigint 0) .type "TypeError" "BigInts have no unsigned right shift, use >> instead" state
  capture .add (.bigint 42) (.num 1) .type "TypeError"
    "Cannot mix BigInt and other types, use explicit conversions" state
  capture .sub (.num 1) (.bigint 42) .type "TypeError"
    "Cannot mix BigInt and other types, use explicit conversions" state

end
