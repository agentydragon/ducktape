module

import Checker.Startup.Reference

open Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- A queued reaction can stop after the selected unit completed.
The same coverage claim must fail for a missing unit. -/
private def drainCoverage : IO Unit := do
  let p := Program.single [.expr (.call (.func (.mk (.fixed "read") .asyncFn false [] [
    .expr (.prim .awaitValue [.null]), .expr (.prim (.globalRef "hook") [])])) [])]
  let link ← IO.ofExcept (checkLink p)
  let [unit] := unitsOf link.linked | throw (IO.userError "expected one scheduled unit")
  let run := ReferenceRun.of link [] World.probe
  let .drain (.unknown (.unansweredHostRef (.binding "hook"))) := run.ending
    | throw (IO.userError "expected a stopped reaction")
  if run.certificate.isOk then throw (IO.userError "certified a stopped drain")
  let .unknown := run.coverage [unit.id, unit.id + 1]
    | throw (IO.userError "claimed coverage for an absent unit")
  match covered : run.coverage [unit.id] with
  | .covered =>
    have _completed := ((ReferenceRun.covered_iff link [] World.probe [] [unit.id]).mp covered).2.2
    pure ()
  | _ => throw (IO.userError "lost the completed unit before the drain")

public def main : IO Unit := do
  drainCoverage
  let positions := Std.HashMap.ofList [(7, 0), (12, 1), (20, 2)]
  let check (ending : Ending) (ids : List Nat) (expected : String) : IO Unit := do
    let actual := (Coverage.classify ending positions ids).label
    unless actual == expected do
      throw (IO.userError s!"coverage for {ids}: expected {expected}, got {actual}")
  for ending in [Ending.stopped .fuel 12 1, Ending.threw 12 1] do
    check ending [7] "before_stop"
    check ending [12, 20] "after_stop"
    check ending [7, 12] "straddles_stop"
    check ending [7, 99] "unknown"
    check ending [99] "unknown"
    check ending [] "not_applicable"
  check .normal [7, 99] "unknown"
  check .normal [7] "covered"
  check .budget [7] "unknown"
