module

import Checker.Schedule
import Checker.Machine.Compose

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def program (rows : List (Nat × Stmt)) : Program :=
  ⟨"main", [⟨"main", [], rows, []⟩]⟩

private def compare (a b : Program) (positions : List Nat := [1]) : IO Unit := do
  let ps := [HostPromise.nativeArrayIteration]
  let pair ← IO.ofExcept (checkProbePair a b)
  let rows := OrderedMachine.scheduleRows pair
  let work := MachineFamily.prepare pair rows
  let plan := ExchangeScript.scriptFor rows.before.units rows.after.units
  unless plan == some positions do throw (IO.userError "unexpected scalar exchange")
  let published := checkLinkedMove ps pair true
  let .ok (.exchanged _ none verdict@(.machine family)) := published
    | throw (IO.userError "missing unconditional composed exchange")
  unless verdict.strength == .allOutcomes do throw (IO.userError "lost exact scalar proof")
  have _ := family.before World.probe [] 0
  for wrong in [[0], positions.dropLast, positions ++ [positions.headD 0, positions.headD 0]] do
    if (Compose.compareScript? pair.before.ready work.left work.right (some wrong)).isSome then
      throw (IO.userError "accepted a truncated or redundant script")

public def main : IO Unit := do
  let table := (0, Stmt.decl .const "table" (.arr [.str "entry"]))
  let discarded := (3, Stmt.expr (.arr [.str "unused"]))
  let copy := (4, Stmt.decl .const "copy" (.arr [.spreadArg (.var "table")]))
  for (x, y) in [(Stmt.expr (.str "ignored"), Stmt.expr (.num 7)),
      (Stmt.decl .const "text" (.str "ignored"), Stmt.decl .const "number" (.num 7))] do
    let src := program [table, (1,x), (2,y), discarded, copy]
    let dst := program [table, (2,y), (1,x), discarded, copy]
    compare src dst
    compare dst src

  let x := (1, Stmt.decl .const "text" (.str "ignored"))
  let y := (2, Stmt.decl .const "number" (.num 7))
  let z := (5, Stmt.decl .const "another" (.num 9))
  let src := program [table, x, y, z, discarded, copy]
  let dst := program [table, z, y, x, discarded, copy]
  compare src dst [2,1,2]
  compare dst src [2,1,2]

  -- The unchanged copy can also have run before the first swap.
  let before := program [table, copy, x, y, z, discarded]
  let after := program [table, copy, z, y, x, discarded]
  compare before after [3,2,3]
  compare after before [3,2,3]

  -- A discarded literal array still allocates and must be checked.
  let late := program [table, x, discarded, copy]
  let early := program [table, discarded, x, copy]
  compare late early
  compare early late

  let other := (2, Stmt.expr (.arr [.str "other"]))
  let one := program [table, discarded, other, copy]
  let two := program [table, other, discarded, copy]
  compare one two
  compare two one
