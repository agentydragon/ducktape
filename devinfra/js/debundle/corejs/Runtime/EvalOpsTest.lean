module

import CoreJS.Runtime.EvalOps
import CoreJS.Modules.ProgramLink

public section

open CoreJS

private def errorRealm : World := { World.probe with errorRealm := some .node }

private def start : State errorRealm := { initialState errorRealm 1 [] with region := 1 }

private def noCall : Call errorRealm := fun _ _ _ => unknown "unexpected call"

private def noRealmCall : Call World.probe := fun _ _ _ => unknown "unexpected call"

private def divideByZero : M errorRealm Val :=
  applyBinary noCall .div (.bigint 42) (.bigint 0)

private def remainderByZero : M errorRealm Val :=
  applyBinary noCall .mod (.bigint 42) (.bigint 0)

def main : IO Unit := do
  let .ok (.error (.obj first)) afterFirst := attempt divideByZero start
    | throw <| IO.userError "BigInt division by zero did not allocate a RangeError"
  let .ok (.error (.obj second)) afterSecond := attempt divideByZero afterFirst
    | throw <| IO.userError "second BigInt division by zero did not allocate a RangeError"
  unless first != second do
    throw <| IO.userError "separate BigInt division failures reused the same error object"
  let some firstObject := afterSecond.objAt first
    | throw <| IO.userError "first BigInt division error was not retained in the heap"
  unless firstObject.proto == some (errorFamilyProto true (some .range)) do
    throw <| IO.userError "BigInt division error has the wrong realm prototype"
  let .ok (.error (.obj remainder)) afterRemainder := attempt remainderByZero afterSecond
    | throw <| IO.userError "BigInt remainder by zero did not allocate a RangeError"
  unless remainder != first && remainder != second do
    throw <| IO.userError "BigInt remainder failure reused another error object"
  let some remainderObject := afterRemainder.objAt remainder
    | throw <| IO.userError "BigInt remainder error was not retained in the heap"
  unless remainderObject.proto == some (errorFamilyProto true (some .range)) do
    throw <| IO.userError "BigInt remainder error has the wrong realm prototype"
  let .ok (some (.data (.str "Division by zero") true false true)) _ :=
      readOwnProperty first (.str "message") afterSecond
    | throw <| IO.userError "Node RangeError message or descriptor changed"
  let .ok () afterMutation := setOnReceiver (.obj first) (.str "marker") (.str "changed") afterSecond
    | throw <| IO.userError "could not mutate the fresh RangeError"
  let .ok (.error (.obj rethrown)) afterRethrow :=
      attempt (throwVal (.obj first) : M errorRealm Unit) afterMutation
    | throw <| IO.userError "rethrow did not preserve the error object"
  unless rethrown == first do
    throw <| IO.userError "rethrow changed the error identity"
  let .ok (some (.data (.str "changed") ..)) _ :=
      readOwnProperty rethrown (.str "marker") afterRethrow
    | throw <| IO.userError "mutation did not survive rethrow"
  let .ok (.error (.error .range _)) _ :=
      attempt (applyBinary noRealmCall .div (.bigint 42) (.bigint 0)) (initialState World.probe 0 [])
    | throw <| IO.userError "division without Error realm evidence lost its opaque fallback"
  let .ok (.error (.error .range _)) _ :=
      attempt (applyBinary noRealmCall .mod (.bigint 42) (.bigint 0)) (initialState World.probe 0 [])
    | throw <| IO.userError "remainder without Error realm evidence lost its opaque fallback"

end
