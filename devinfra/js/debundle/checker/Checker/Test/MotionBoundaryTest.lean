module

import Checker.Test.Fixtures.MixedBatchFixture

open Debundle.Request

open CoreJS Debundle.Checker
open MixedBatchFixture

private def motionReason :=
  "move changes executable source order: cannot exchange units 2 and 3; " ++
  "unit 3 may throw ahead of units it follows in the source, including unit 2; " ++
  "unit 2 reads the global `missingA` and unit 3 reads the global `missingB`, so the page can observe their order " ++
  "(unit 2 in `library.mjs` at 0, then in `left.mjs` at 1; " ++
  "unit 3 in `library.mjs` at 1, then in `right.mjs` at 0; " ++
  "module evaluation order [`library.mjs`, `entry.mjs`], then [`right.mjs`, `left.mjs`, `library.mjs`, `entry.mjs`])"

private def exportReason :=
  "library.mjs: entry exports resolve to different linked cells; " ++
  "extra 1: \"hidden\" (candidate cell @5.0); missing 0; retargeted 0"

private def earlyRefusals : IO Unit := do
  let s ← IO.ofExcept earlyState
  for declared in [false, true] do
    let rows := if declared then [("counter-entry.mjs", ["producer.mjs"])] else []
    let .error why := s.observeBeforeMotion [] earlyMoves rows .preserve
      | throw (IO.userError "early refusal exposed a pair")
    let expected := if declared then
        "phases change startup order at position 0: expected counter-entry.mjs unit 0, found counter-entry.mjs unit 1"
      else "counter-entry.mjs: missing declared imports"
    unless why.reason == expected && why.scheduleFailure.isNone do throw (IO.userError why.reason)

  -- The target reads seed from the original module. An explicit empty list
  -- must fail before the order check, identifying the uncovered source.
  let noSeed := earlyMoves.map fun m => { m with importOrder := .declared [] }
  let .error missing := s.apply (.batch noSeed [("counter-entry.mjs", ["producer.mjs"])] .preserve) [] |
    throw (IO.userError "an empty target row supplied a missing provider")
  unless missing.reason.contains "producer.mjs: imports: missing counter-entry.mjs" do
    throw (IO.userError missing.reason)

/-- A later move may take one original ordinal from an earlier target in the
same batch. The entry chooses the sibling order; neither sibling needs a
provider. Keep this control when retiring move-by-move planning. -/
private def forwardedOrdinal : IO Unit := do
  let entry := "forward.mjs"
  let first := "pair.mjs"
  let last := "last.mjs"
  let input ← IO.ofExcept (add {} entry
    "export const a = 1; export const b = 2; export const c = 3;")
  let s ← IO.ofExcept (GraphState.init [] entry input)
  let make : MoveOperation := ⟨entry, first, [0,2], .declared []⟩
  let forward : MoveOperation := ⟨first, last, [2], .declared []⟩
  let listed := [last,first]
  let rows := [(entry, listed)]
  let .error empty := s.apply (.batch [] [(entry, [])] .preserve) [] |
    throw (IO.userError "accepted an empty phase batch")
  unless empty.reason == "expected at least one startup phase" do throw (IO.userError empty.reason)
  let missing := { forward with importOrder := .exact [] }
  let .error undeclared := s.apply (.batch [make, missing] rows) [] |
    throw (IO.userError "accepted a missing target declaration")
  unless undeclared.implicated == some [2] && undeclared.reason.contains "last.mjs: missing declared imports" do
    throw (IO.userError undeclared.reason)
  let next ← IO.ofExcept ((s.apply (.batch [make, forward] rows) []).mapError (·.reason))
  let program := next.checked.program
  unless (program.find entry).map (fun m => (m.imports.map (·.source)).eraseDups) == some listed &&
      (program.find first).map (fun m => m.body.map Prod.fst) == some [0] &&
      (program.find last).map (fun m => m.body.map Prod.fst) == some [2] do
    throw (IO.userError "the batch lost the authored order or forwarded ordinal")
  let stale := { forward with units := [1] }
  let .error wrong := s.apply (.batch [make, stale] rows) [] |
    throw (IO.userError "a new owner forwarded an ordinal it never received")
  unless wrong.reason.contains "source unit 1 belongs to `forward.mjs`, not `pair.mjs`" &&
      wrong.implicated == some [2] do
    throw (IO.userError wrong.reason)
  let conflicting := [(entry, [first,last]), (entry, listed)]
  let .error repeated := s.apply (.batch [make, forward] conflicting) [] |
    throw (IO.userError "a duplicate source row replaced the first order")
  unless repeated.reason == "forward.mjs: duplicate imports row" do throw (IO.userError repeated.reason)

public def main : IO Unit := do
  earlyRefusals
  forwardedOrdinal
  for exportHidden in [true, false] do
    let state ← IO.ofExcept (fixture exportHidden)
    for reversed in [false, true] do
      let requests := [(library, if reversed then [right, left] else [left, right])]
      let a ← IO.ofExcept ((state.observeBeforeMotion [] moves requests .checked).mapError (·.reason))
      let src ← IO.ofExcept (EntryExports.resolve library a.pair.before.linked)
      let dst ← IO.ofExcept (EntryExports.resolve library a.pair.after.linked)
      unless (src.lookup "hidden").isSome == exportHidden && (dst.lookup "hidden").isSome do
        throw (IO.userError "wrong library exports")
      -- Reversing the reads wins diagnostic priority even when the same
      -- linked candidate also added a public cell.
      match reversed, exportHidden, a.resume.get with
      | false, true, .ok .allOutcomes => pure ()
      | false, false, .error why =>
        unless why.scheduleFailure.isNone && why.reason == exportReason do
          throw (IO.userError why.reason)
      | true, _, .error why =>
        unless why.scheduleFailure.isSome && why.reason == motionReason do
          throw (IO.userError why.reason)
      | _, _, _ => throw (IO.userError s!"unexpected verdict: {exportHidden}, {reversed}")
