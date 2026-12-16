module

import Operations.Reference

open EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

private def sealedExecution : IO Unit := do
  let table := Stmt.decl .const "table" (.arr [.str "entry"])
  let copy := Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")])
  let link ← IO.ofExcept (checkLink (Program.single [table, copy]))
  let retained := ReferenceRun.ofWithExecution link [.nativeArrayIteration] World.probe
  discard <| IO.ofExcept retained.run.certificate
  unless retained.startupExecution.isNone do
    throw (IO.userError "reused a dense-spread execution in the unsealed startup world")

public def main : IO Unit := do
  sealedExecution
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
