module

import Operations.MixedBatchFixture

open CoreJS EsmSplit.Approaches.Operations
open MixedBatchFixture

private def motionReason :=
  "move changes executable source order: cannot exchange units 2 and 3; " ++
  "unit 3 may throw ahead of units it follows in the source, including unit 2 " ++
  "(unit 2 in `library.mjs` at 0, then in `left.mjs` at 1; " ++
  "unit 3 in `library.mjs` at 1, then in `right.mjs` at 0; " ++
  "module evaluation order [`library.mjs`, `entry.mjs`], then [`right.mjs`, `left.mjs`, `library.mjs`, `entry.mjs`])"

private def exportReason :=
  "library.mjs: entry exports resolve to different linked cells; " ++
  "extra 1: \"hidden\" (candidate cell @5.0); missing 0; retargeted 0"

private def earlyRefusals : IO Unit := do
  let s ← IO.ofExcept earlyState
  for retain in [false, true] do
    for declared in [false, true] do
      let rows := if declared then [("counter-entry.mjs", ["producer.mjs"])] else []
      let .error why := s.observeBeforeMotion [] earlyMoves rows .preserve retain
        | throw (IO.userError "early refusal exposed a pair")
      let expected := if declared then "inference needs one source and no declared import lists"
        else "phases change startup order at position 0: expected counter-entry.mjs unit 0, found counter-entry.mjs unit 1"
      unless why.reason == expected && why.scheduleFailure.isNone do throw (IO.userError why.reason)

public def main : IO Unit := do
  earlyRefusals
  for exportHidden in [true, false] do
    let state ← IO.ofExcept (fixture exportHidden)
    for reversed in [false, true] do
      let requests := [(library, if reversed then [right, left] else [left, right])]
      for retain in [false, true] do
        let a ← IO.ofExcept ((state.observeBeforeMotion [] moves requests .checked retain).mapError (·.reason))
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
        | _, _, _ => throw (IO.userError s!"unexpected verdict: {exportHidden}, {reversed}, {retain}")
