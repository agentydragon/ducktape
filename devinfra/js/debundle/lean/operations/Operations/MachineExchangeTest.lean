module

import Operations.StartupTransfer
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def delivery {p : Program} {w : World} {d : Display}
    (link : CheckedLink p w d) (units : List LinkedUnit) (before answer : Float) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve p.entry link.linked)
  let some live := cells.lookup "live" | throw (IO.userError "missing live")
  let some result := cells.lookup "result" | throw (IO.userError "missing result")
  let .ok () first := Machine.runUnits true 256 (units.take 1) link.ready
    | throw (IO.userError "failed to start the async function")
  let .ok (.obj promise) _ := readCell result first | throw (IO.userError "missing async result")
  unless SuspendExchange.waiting first result promise false do
    throw (IO.userError "no pending activation before the exchange")
  let .ok () paused := Machine.runUnits true 256 units link.ready
    | throw (IO.userError "failed to run the remaining initializers")
  unless SuspendExchange.waiting paused result promise false &&
      (paused.cellAt live).bind Binding.value == some (.num before) do
    throw (IO.userError "wrong pre-drain write or continuation")
  unless OrderedMachine.observed cells live result promise (.num answer) (.num answer)
      (Machine.drainJobs 256 256 paused) do
    throw (IO.userError "wrong resumed write or promise settlement")

public def main (args : List String) : IO Unit := do
  let [file, mode] := args | throw (IO.userError "expected an entry and mode")
  let parsed ← IO.ofExcept (NativeJs.resolveSource (← IO.FS.readFile file))
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let move := Operation.move ⟨entry.name, "values.mjs", [2, 5], .exact [entry.name]⟩
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let checked (p : Program) : Except String (CheckedLink p world []) :=
    (checkLink p).map (·.forWorld world [])
  let left ← IO.ofExcept (checked graph.installed)
  let us := OrderedMachine.active left
  let [start, a, b, c, last] := us | throw (IO.userError "unexpected active schedule")
  let moved := [start, c, a, b, last]
  if mode == "writes" then
    delivery left us 5 47
    delivery left moved 30 72
    if (MachineExchange.check? us moved).isSome then
      throw (IO.userError "exchanged conflicting writes")
    let .error refusal := graph.apply move [] | throw (IO.userError "accepted reordered calls")
    unless refusal.scheduleFailure.isSome do throw (IO.userError refusal.reason)
  else
    let next ← IO.ofExcept ((graph.apply move []).mapError (·.reason))
    let right ← IO.ofExcept (checked next.layout.installed)
    let vs := OrderedMachine.active right
    unless vs.map (·.id) == moved.map (·.id) && next.layout.strength == .allOutcomes do
      throw (IO.userError "missing the two requested exchanges")
    let some _ := MachineExchange.check? us vs | throw (IO.userError "no direct machine proof")
    let some _ := transferSchedule [.ecmascript] left right 248
      | throw (IO.userError "production schedule transfer failed")
    delivery left us 0 42
    delivery right vs 0 42
