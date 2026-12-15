module

import Operations.Reference

open EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let positions := Std.HashMap.ofList [(7, 0), (12, 1), (20, 2)]
  let check (ending : Ending) (ids : List Nat) (expected : String) : IO Unit := do
    let actual := (Coverage.classify ending positions ids).label
    unless actual == expected do
      throw (IO.userError s!"coverage for {ids}: expected {expected}, got {actual}")
  for ending in [Ending.stopped .fuel 12 1, Ending.threw 12 1] do
    check ending [7] "before-stop"
    check ending [12, 20] "after-stop"
    check ending [7, 12] "straddles-stop"
    check ending [7, 99] "unknown"
    check ending [99] "unknown"
    check ending [] "not-applicable"
  check .normal [7, 99] "unknown"
  check .normal [7] "covered"
  check .budget [7] "unknown"
