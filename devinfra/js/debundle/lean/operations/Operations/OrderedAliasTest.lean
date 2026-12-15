module

import Operations.StartupTransfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkDelivery {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (answer : Float) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let trace := machineTrace 256 0 (unitsOf link.linked) link.ready
  let .normal _ paused := trace
    | throw (IO.userError "startup stopped")
  let [.reaction _ none (some _) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "missing the pending await")
  let .ok .undef _ := readCell live paused | throw (IO.userError "the job ran too early")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing promise")
  let .fuel := Machine.drainJobs 256 0 paused
    | throw (IO.userError "a nonempty queue completed with zero job budget")
  let out := trace.finish 256
  unless OrderedMachine.observed cells live result promise (.num answer) (.num answer) out do
    throw (IO.userError "wrong resumed write or promise settlement")

public def main (args : List String) : IO Unit := do
  let [file] := args | throw (IO.userError "expected an entry file")
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile file))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let op := Operation.move ⟨entry.name, "values.mjs", [0, 1, 2], .exact []⟩
  let next ← IO.ofExcept ((graph.apply op []).mapError (·.reason))
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let checked (p : Program) := (checkLink p).map (·.forWorld world next.startupDisplay)
  let left ← IO.ofExcept (checked graph.installed)
  let output := next.layout.installed
  let right ← IO.ofExcept (checked output)
  let alias := fun (u : LinkedUnit) => u.stmt matches .decl .const "alias" (.var "seed")
  let [a] := (OrderedMachine.active left).filter alias | throw (IO.userError "missing source alias")
  let [b] := (OrderedMachine.active right).filter alias | throw (IO.userError "missing moved alias")
  unless a.env != b.env do throw (IO.userError "the alias did not change scope")
  let some _ := transferSchedule [.ecmascript] left right 248
    | throw (IO.userError "ordered machine transfer failed")
  checkDelivery left 42
  checkDelivery right 42
  -- Redirect just the imported binding captured by start. The top-level
  -- statements still have the same order and the promise still settles.
  let wrong := { output with modules := output.modules.map fun m =>
    if m.name != entry.name then m else
      { m with imports := m.imports.map fun i =>
        { i with names := i.names.map fun (src, dst) => (if dst == "alias" then "twin" else src, dst) } } }
  let redirected ← IO.ofExcept (checked wrong)
  checkDelivery redirected 12
  if (transferSchedule [.ecmascript] left redirected 248).isSome then
    throw (IO.userError "accepted a changed asynchronous capture")
