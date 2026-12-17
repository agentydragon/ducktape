module

import Operations.PrivateRegistrationFixture
import Operations.MachineDirectCall
import Operations.MachinePrivateRegistration
import EsmSplit.CoreJS.StateMatch

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.PrivateRegistrationFixture

private def moveIn (state : GraphState) (request : MoveOperation) : Except String GraphState :=
  (state.apply (.move request) []).mapError (·.reason)

private def extract (target : String) (units : List Nat) (importOrder : List String := []) :
    MoveOperation :=
  { source := "entry.mjs", target, units, importOrder := .exact importOrder }

private def testPrivateCall (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix).installed
  let input ← privateProgram "on(read)" expose abrupt suffix
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let pair ← IO.ofExcept (checkProbePair p moved.layout.installed)
  let ⟨init, _⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 0)
  let hidden := init.result
  let ⟨before, left⟩ ← IO.ofExcept (MachineDirectCall.locate pair.before 85 1)
  let ⟨after, right⟩ ← IO.ofExcept (MachineDirectCall.locate pair.after 85 1)
  unless before.rest.isEmpty == suffix.isEmpty do throw (IO.userError "lost executable suffix")
  unless before.callee == after.callee && before.argument == after.argument && before.result == after.result do
    throw (IO.userError "changed registration operands or destination")
  MachinePrivate.checkRegistration pair left right hidden expose abrupt suffix
  let some _ := StateMatch.probe after.atCall (before.atCall.assign hidden (.bool true))
    | throw (IO.userError "the machine changed more than the private cell")
  for (program, flag, site) in [(p, false, before), (moved.layout.installed, true, after)] do
    let some [("result", cell)] := exports World.probe program | throw (IO.userError "missing result export")
    unless site.result == cell do throw (IO.userError "changed public registration result")
    unless site.atCall.cellAt hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong private value at registration")
    -- Observe the installed programs even in the cases where isolation
    -- refuses: the retained reader or the suffix can tell the flags apart.
    let answer : Val := if expose then .bool flag else .num 7
    match Machine.runProgram World.probe [] 100 program with
    | .ok () final =>
      unless !abrupt && !suffix.startsWith "throw" && (final.cellAt cell).bind Binding.value == some answer do
        throw (IO.userError "wrong published registration result")
    | .throw raw final =>
      let expected := if suffix == "throw hidden;" then Val.bool flag else answer
      unless (abrupt || suffix.startsWith "throw") && raw == expected &&
          (final.cellAt cell).bind Binding.value == (if abrupt then none else some answer) do
        throw (IO.userError "wrong exception or result binding")
    | _ => throw (IO.userError "registration stopped without an outcome")

public def main : IO Unit :=
  forEachCase testPrivateCall
