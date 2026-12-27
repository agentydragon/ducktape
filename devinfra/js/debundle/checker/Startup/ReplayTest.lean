module

import Checker.Startup.Deployment
import Lean.Data.Json

public section

open CoreJS Lean
open Debundle.Checker

def main : IO Unit := do
  let noTape ← IO.ofExcept (StartupReplay.parse (Json.mkObj []))
  unless noTape.arraySorts.isNone do
    throw (IO.userError "missing sort replay should select the deterministic profile")
  let emptyTape ← IO.ofExcept (StartupReplay.parse (Json.mkObj [("arraySorts", Json.arr #[])]))
  unless emptyTape.arraySorts == some #[] do
    throw (IO.userError "an explicit empty sort replay should stay distinguishable")
  match emptyTape.services.sortPlan {} with
  | (.replayExhausted, _) => pure ()
  | _ => throw (IO.userError "an empty replay tape should refuse the first sort observation")

  let tape : StartupReplay := { arraySorts := some #[⟨"rank", [[0x61]], [0]⟩] }
  let services := tape.services
  let (plan, used) := services.sortPlan services.initial
  match plan with
  | .permutation observation =>
    unless observation.property == "rank" && observation.keys == [[0x61]] && observation.order == [0] do
      throw (IO.userError "sort replay changed the typed observation")
  | _ => throw (IO.userError "sort replay did not return its recorded observation")
  match services.sortPlan used with
  | (.replayExhausted, unchanged) =>
    unless unchanged.arraySortsConsumed == 1 do
      throw (IO.userError "an exhausted sort replay consumed extra input")
  | _ => throw (IO.userError "sort replay should refuse after its last observation")
  match StartupReplay.checkConsumed tape used with
  | .ok _ => pure ()
  | .error _ => throw (IO.userError "a consumed sort replay was reported unused")
  match StartupReplay.checkConsumed tape services.initial with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "an unused sort replay was accepted")

end
