module

import Operations.Test.Fixtures.MixedBatchFixture

open CoreJS EsmSplit.Approaches.Operations
open MixedBatchFixture

private def checkExportRefusal (why : Refusal) : IO Unit := do
  unless why.scheduleFailure.isNone && why.reason.contains library &&
      why.reason.contains "extra 1" && why.reason.contains "hidden" do
    throw (IO.userError s!"expected the extra library export: {why.reason}")

public def main : IO Unit := do
  for exportHidden in [true, false] do
    let state ← IO.ofExcept (fixture exportHidden)
    for reversed in [false, true] do
      let requests := [(library, if reversed then [right, left] else [left, right])]
      let ordinary := state.apply (.batch moves requests .checked) []
      let inspected := state.inspectBatch [] moves requests .checked
      -- With both faults, inspection stops at exports before it can return
      -- a resumable attempt. Production still reports motion first.
      match exportHidden, reversed, ordinary, inspected with
      | true, false, .ok next, .ok attempt =>
        let .ok strength := attempt.resume.get | throw (IO.userError "safe resume refused")
        unless strength == next.layout.strength do throw (IO.userError "wrong proof strength")
      | true, true, .error motion, .ok attempt =>
        let .error why := attempt.resume.get | throw (IO.userError "unsafe resume accepted")
        unless motion.scheduleFailure.isSome && why.reason == motion.reason do
          throw (IO.userError s!"expected schedule refusal: {motion.reason}")
      | false, false, .error ordinaryWhy, .error inspectedWhy =>
        checkExportRefusal ordinaryWhy
        checkExportRefusal inspectedWhy
      | false, true, .error motion, .error extra =>
        unless motion.scheduleFailure.isSome do throw (IO.userError motion.reason)
        checkExportRefusal extra
      | _, _, _, _ => throw (IO.userError s!"unexpected verdict: exportHidden={exportHidden}, reversed={reversed}")
