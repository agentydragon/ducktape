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

private def registration {p : Program} (link : CheckedLink p World.probe []) :
    IO (Addr × MachineSites.Cursor p World.probe [] 85 .lexical) := do
  let ⟨site, hit⟩ ← IO.ofExcept (MachineDirectCall.locate link 85 0)
  let setup : MachineSites.Cursor p World.probe [] 85 .lexical := ⟨site, hit⟩
  let next ← IO.ofExcept (setup.next 0 .lexical)
  unless next.cut.atCall.cellAt next.cut.result == some ⟨none, false⟩ do
    throw (IO.userError "registration result already initialized")
  return (site.result, next)

private def testPrivateCall (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix).installed
  let input ← privateProgram "on(read)" expose abrupt suffix
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let pair ← IO.ofExcept (checkProbePair p moved.layout.installed)
  let (hidden, left) ← registration pair.before
  let (other, right) ← registration pair.after
  let before := left.cut
  let after := right.cut
  unless hidden == other && before.rest.isEmpty == suffix.isEmpty && after.rest.isEmpty == suffix.isEmpty do
    throw (IO.userError "changed private cell or executable suffix")
  unless before.callee == after.callee && before.argument == after.argument && before.result == after.result do
    throw (IO.userError "changed registration operands or destination")
  MachinePrivate.checkRegistration pair left.reached right.reached hidden expose abrupt suffix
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
    let (final, result) ← match Machine.runProgram World.probe [] 100 program with
      | .ok () final => do
        if abrupt || suffix.startsWith "throw" then throw (IO.userError "skipped registration throw")
        pure (final, some answer)
      | .throw raw final => do
        let expected := if suffix == "throw hidden;" then Val.bool flag else answer
        unless (abrupt || suffix.startsWith "throw") && raw == expected do
          throw (IO.userError "wrong registration exception")
        pure (final, if abrupt then none else some answer)
      | _ => throw (IO.userError "registration stopped without an outcome")
    unless final.cellAt cell == some ⟨result, false⟩ && final.cellAt hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong public or private result")

public def main : IO Unit := do
  forEachCase testPrivateCall
  testPrivateCall true true "const seen = result;"
