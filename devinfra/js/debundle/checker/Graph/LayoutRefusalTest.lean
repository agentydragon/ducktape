module

import Checker.Graph.Layout
import Checker.Graph.MixedBatchFixture

open CoreJS Debundle.Checker
open MixedBatchFixture

private def checkExportRefusal (why : Refusal) : IO Unit := do
  unless why.reason.contains library &&
      why.reason.contains "extra 1" && why.reason.contains "hidden" do
    throw (IO.userError s!"expected the extra library export: {why.reason}")

public def main : IO Unit := do
  for exportHidden in [true, false] do
    let state ← IO.ofExcept (fixture exportHidden)
    for reversed in [false, true] do
      let requests := [{ module := library, requests := if reversed then [right, left] else [left, right] }]
      match exportHidden, reversed,
          LinkedGraph.applyLayout state { moves, imports := requests } [] with
      | true, false, .ok _ => pure ()
      | false, false, .error why => checkExportRefusal why
      -- With both faults, the refusal reports the schedule.
      | _, true, .error why =>
        unless why.scheduleFailure.any (·.units.any (·.id == 3)) do throw (IO.userError why.reason)
      | _, _, _ => throw (IO.userError s!"unexpected verdict: exportHidden={exportHidden}, reversed={reversed}")
