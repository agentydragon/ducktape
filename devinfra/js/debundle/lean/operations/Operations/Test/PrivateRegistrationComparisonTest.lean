module

import Operations.Test.Fixtures.PrivateRegistrationFixture
import Operations.Machine.DirectCall
import Operations.Machine.PrivateRegistration

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink
open EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.PrivateRegistrationFixture

/-- Route the parsed program's scheduling calls through the machine's
host protocol. A queued task receives only a previously handed handle. -/
private def scheduler : World where
  σ := Unit
  init := ()
  step := fun _ _ _ _ => (.unknown "unexpected primitive call", ())
  hostRef := fun
    | .binding "queueMicrotask", s => some (.identity "queueMicrotask", s)
    | _, _ => none
  talk := fun
    | .host "queueMicrotask" (.prim .undef) [.handle k] false, s => (.enqueueMicrotask (.handle k), s)
    | .value (.prim .undef), s => (.done (.prim .undef), s)
    | _, s => (.unknown "unexpected scheduling request", s)

private instance : DecidableEq World.probe.σ := inferInstanceAs (DecidableEq Unit)
private instance : DecidableEq scheduler.σ := inferInstanceAs (DecidableEq Unit)

private def moveIn (state : GraphState) (request : MoveOperation) : Except String GraphState :=
  (state.apply (.move request) []).mapError (·.reason)

private def extract (target : String) (units : List Nat) (importOrder : List String := []) :
    MoveOperation :=
  { source := "entry.mjs", target, units, importOrder := .exact importOrder }

private def registration {w : World} {p : Program} (link : CheckedLink p w []) :
    IO (Addr × MachineSites.Cursor p w [] 85 .lexical) := do
  let ⟨site, hit⟩ ← IO.ofExcept (MachineDirectCall.locate link 85 0)
  let setup : MachineSites.Cursor p w [] 85 .lexical := ⟨site, hit⟩
  let next ← IO.ofExcept (setup.next 0 .lexical)
  unless next.cut.atCall.cellAt next.cut.result == some ⟨none, false⟩ do
    throw (IO.userError "registration result already initialized")
  return (site.result, next)

private def testPrivateCall (w : World) [DecidableEq w.σ] (deferred : Bool)
    (expose abrupt : Bool) (suffix : String) : IO Unit := do
  let p := (← privateProgram "off(read)" expose abrupt suffix deferred).installed
  let input ← privateProgram "on(read)" expose abrupt suffix deferred
  let moved ← IO.ofExcept (moveIn input (extract "worker.mjs" [3]))
  let pair ← IO.ofExcept (checkProbePair p moved.layout.installed)
  let (hidden, left) ← registration (pair.before.forWorld w [])
  let (other, right) ← registration (pair.after.forWorld w [])
  let before := left.cut
  let after := right.cut
  unless hidden == other && before.rest.isEmpty == suffix.isEmpty && after.rest.isEmpty == suffix.isEmpty do
    throw (IO.userError "changed private cell or executable suffix")
  unless before.callee == after.callee && before.argument == after.argument && before.result == after.result do
    throw (IO.userError "changed registration operands or destination")
  MachinePrivate.checkRegistration pair left.reached right.reached hidden expose abrupt suffix
  if deferred then
    let .ok _ s := before.production | throw (IO.userError "missing registration reply")
    let .ok _ t := after.production | throw (IO.userError "missing changed registration reply")
    unless s.jobs == t.jobs && s.jobs.size == 1 do throw (IO.userError "different initial queues")
  for (program, flag, site) in [(p, false, before), (moved.layout.installed, true, after)] do
    let some [("result", cell)] := exports w program | throw (IO.userError "missing result export")
    unless site.result == cell do throw (IO.userError "changed public registration result")
    unless site.atCall.cellAt hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong private value at registration")
    -- Observe the installed programs even in the cases where isolation
    -- refuses: the retained reader or the suffix can tell the flags apart.
    let read : Val := if expose then .bool flag else .num 7
    let answer : Val := if deferred then .num 7 else read
    let (final, result) ← match Machine.runProgram w [] 100 program with
      | .ok () final => do
        if deferred || abrupt || suffix.startsWith "throw" then throw (IO.userError "skipped callback or throw")
        pure (final, some answer)
      | .throw raw final => do
        let expected := if suffix == "throw hidden;" then Val.bool flag else answer
        unless (abrupt || suffix.startsWith "throw") && raw == expected do
          throw (IO.userError "wrong registration exception")
        if deferred then
          let .ok _ pending := site.production | throw (IO.userError "missing queued reply")
          unless final.jobs == pending.jobs && final.microtaskErrors.isEmpty do
            throw (IO.userError "a throwing suffix drained the queue")
        pure (final, if abrupt then none else some answer)
      | .unknown (.model "uncaught exception in queueMicrotask callback") final => do
        unless deferred && !suffix.startsWith "throw" && final.jobs.isEmpty && final.microtaskErrors == #[read] do
          throw (IO.userError "wrong nested callback outcome")
        pure (final, some answer)
      | _ => throw (IO.userError "registration stopped without an outcome")
    unless final.cellAt cell == some ⟨result, false⟩ && final.cellAt hidden == some ⟨some (.bool flag), false⟩ do
      throw (IO.userError "wrong public or private result")

public def main : IO Unit := do
  forEachCase (testPrivateCall World.probe false)
  testPrivateCall World.probe false true true "const seen = result;"
  testPrivateCall scheduler true false false "const seen = result;"
  testPrivateCall scheduler true true false ""
  testPrivateCall scheduler true false false "throw result;"
