module

import Checker.Graph.Layout
import Checker.Graph.MixedBatchFixture

open Debundle.Request

open CoreJS Debundle.Checker
open MixedBatchFixture

private def earlyRefusals : IO Unit := do
  let s ← IO.ofExcept earlyState
  for declared in [false, true] do
    let rows := if declared then [("counter-entry.mjs", ["producer.mjs"])] else []
    let .error why := GraphState.applyLayout s { moves := earlyMoves, imports := rows } []
      | throw (IO.userError "early refusal exposed a pair")
    if declared then
      unless why.reason.contains "startup order" do throw (IO.userError why.reason)
    else unless why.reason == "counter-entry.mjs: missing declared imports" do
      throw (IO.userError why.reason)

  -- The target reads seed from the original module. An explicit empty list
  -- must fail before the order check, identifying the uncovered source.
  let noSeed := earlyMoves.map fun m => { m with importOrder := [] }
  let .error missing := GraphState.applyLayout s
      { moves := noSeed, imports := [("counter-entry.mjs", ["producer.mjs"])] } [] |
    throw (IO.userError "an empty target row supplied a missing provider")
  unless missing.reason.contains "producer.mjs: imports: missing counter-entry.mjs" do
    throw (IO.userError missing.reason)

/-- A later move may take one original ordinal from an earlier target in the
same layout. The entry chooses the sibling order; neither sibling needs a
provider. Keep this control when retiring move-by-move planning. -/
private def forwardedOrdinal : IO Unit := do
  let entry := "forward.mjs"
  let first := "pair.mjs"
  let last := "last.mjs"
  let input ← IO.ofExcept (add {} entry
    "export const a = 1; export const b = 2; export const c = 3;")
  let s ← IO.ofExcept (GraphState.init [] entry input)
  let make : MoveOperation := ⟨entry, first, [0,2], []⟩
  let forward : MoveOperation := ⟨first, last, [2], []⟩
  let listed := [last,first]
  let rows := [(entry, listed)]
  let next ← IO.ofExcept ((GraphState.applyLayout s
    { moves := [make, forward], imports := rows } []).mapError (·.reason))
  let program := next.checked.program
  unless (program.find entry).map (fun m => (m.imports.map (·.source)).eraseDups) == some listed &&
      (program.find first).map (fun m => m.body.map Prod.fst) == some [0] &&
      (program.find last).map (fun m => m.body.map Prod.fst) == some [2] do
    throw (IO.userError "the layout lost the authored order or forwarded ordinal")
  let stale := { forward with units := [1] }
  let .error wrong := GraphState.applyLayout s { moves := [make, stale], imports := rows } [] |
    throw (IO.userError "a new owner forwarded an ordinal it never received")
  unless wrong.reason.contains "source unit 1 belongs to `forward.mjs`, not `pair.mjs`" &&
      wrong.implicated == some [2] do
    throw (IO.userError wrong.reason)
  let conflicting := [(entry, [first,last]), (entry, listed)]
  let .error repeated := GraphState.applyLayout s { moves := [make, forward], imports := conflicting } [] |
    throw (IO.userError "a duplicate source row replaced the first order")
  unless repeated.reason == "forward.mjs: duplicate imports row" do throw (IO.userError repeated.reason)

public def main : IO Unit := do
  earlyRefusals
  forwardedOrdinal
