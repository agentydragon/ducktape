module

import Checker.Graph.Layout
import Checker.Graph.MixedBatchFixture

open Debundle.Request

open CoreJS Debundle.Checker
open MixedBatchFixture

private def earlyRefusals : IO Unit := do
  let s ← IO.ofExcept earlyState
  for declared in [false, true] do
    let rows := if declared then [{ module := "counter-entry.mjs", requests := ["producer.mjs"] }] else []
    let .error why := LinkedGraph.applyLayout s { moves := earlyMoves, imports := rows } []
      | throw (IO.userError "early refusal exposed a pair")
    if declared then
      unless why.kind == .publicExports && why.backEdges.any (·.binding == "seed") do throw (IO.userError why.reason)
    else unless why.reason.contains "counter-entry.mjs: missing declared imports" do
      throw (IO.userError why.reason)

  -- The target reads seed from the original module. An explicit empty list
  -- must fail before the order check, identifying the uncovered source.
  let noSeed := earlyMoves.map fun m => { m with importOrder := [] }
  let .error missing := LinkedGraph.applyLayout s
      { moves := noSeed, imports := [{ module := "counter-entry.mjs", requests := ["producer.mjs"] }] } [] |
    throw (IO.userError "an empty target row supplied a missing provider")
  unless missing.reason.contains "producer.mjs: imports: missing counter-entry.mjs" do
    throw (IO.userError missing.reason)

/-- Two disjoint owners can be imported in reverse order, but neither may
serve as the source of another move. -/
private def originalOrdinals : IO Unit := do
  let entry := "forward.mjs"
  let first := "pair.mjs"
  let last := "last.mjs"
  let input ← IO.ofExcept (add {} entry
    "export const a = 1; export const b = 2; export const c = 3;")
  let s ← IO.ofExcept (LinkedGraph.init [] entry input)
  let make : MoveOperation := ⟨entry, first, [0], []⟩
  let forward : MoveOperation := ⟨entry, last, [2], []⟩
  let listed := [last,first]
  let rows := [{ module := entry, requests := listed }]
  let next ← IO.ofExcept ((LinkedGraph.applyLayout s
    { moves := [make, forward], imports := rows } []).mapError (·.reason))
  let program := next.checked.program
  unless (program.find entry).map (fun m => (m.imports.map (·.source)).eraseDups) == some listed &&
      (program.find first).map (fun m => m.body.map Prod.fst) == some [0] &&
      (program.find last).map (fun m => m.body.map Prod.fst) == some [2] do
    throw (IO.userError "the layout lost the authored order or original ordinal")
  let stale := { forward with source := first }
  let .error wrong := LinkedGraph.applyLayout s { moves := [make, stale], imports := rows } [] |
    throw (IO.userError "a new owner was accepted as a move source")
  unless wrong.phase == .planning [2] && wrong.reason.contains "source `pair.mjs`" &&
      wrong.implicated == some [2] do
    throw (IO.userError wrong.reason)
  let conflicting := [
    { module := entry, requests := [first, last] }, { module := entry, requests := listed }]
  let .error repeated := LinkedGraph.applyLayout s { moves := [make, forward], imports := conflicting } [] |
    throw (IO.userError "a duplicate source row replaced the first order")
  unless repeated.reason == "forward.mjs: duplicate imports row" do throw (IO.userError repeated.reason)

public def main : IO Unit := do
  earlyRefusals
  originalOrdinals
