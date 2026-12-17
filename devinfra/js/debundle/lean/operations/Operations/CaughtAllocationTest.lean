module

import Operations.Graph
import EsmSplit.CoreJS.CaughtAllocation
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.Machine
import EsmSplit.CoreJS.StateMatch
import NativeJs.Input

open CoreJS EsmSplit.Approaches.Operations

private def source :=
  "(() => { let n = 0; try { throw n; } catch (e) { return e; } })(); " ++
  "const catalog = { active: { label: \"ready\" } }; " ++
  "const labels = [catalog.active.label]; export { labels };"

private def parse (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

-- Rethrowing instead of returning exposes the order: both runs throw the
-- same value, but only the moved order leaves the record allocated.
private def checkRethrow : IO Unit := do
  let state ← parse (source.replace "return e;" "throw e;")
  let linked := (← IO.ofExcept state.originalLink).link
  let call :: record :: _ := unitsOf linked.linked | throw (IO.userError "missing rethrow schedule")
  if (CaughtAllocation.check? linked.ready [] call record).isSome then
    throw (IO.userError "rethrow passed the exchange guard")
  match Machine.runUnits 64 [call, record] linked.ready, Machine.runUnits 64 [record, call] linked.ready with
  | .throw (.num 0) a, .throw (.num 0) b =>
    let row := record.id + 1
    unless (a.heap[row]?.map (·.size)) == some 0 && (b.heap[row]?.map (·.size)) == some 2 do
      throw (IO.userError "the rethrow did not distinguish the record rows")
  | _, _ => throw (IO.userError "expected both schedules to rethrow")

public def main : IO Unit := do
  checkRethrow
  let state ← parse source
  let moved ← IO.ofExcept ((state.apply (.move ⟨state.entry, "early.mjs", [1, 2], .exact []⟩) []).mapError (·.reason))
  unless moved.layout.strength = .allOutcomes do throw (IO.userError "graph lost the exact exchange")
  let linked := (← IO.ofExcept state.originalLink).link
  let call :: record :: labels :: _ := unitsOf linked.linked | throw (IO.userError "missing linked units")
  unless (CaughtAllocation.check? linked.ready [] call record).isSome do
    throw (IO.userError "call/record proof missing")
  unless (CaughtAllocation.check? linked.ready [record] call labels).isSome do
    throw (IO.userError "call/labels proof missing")
  let some sourceCell := (LinkedBehavior.exports World.probe state.installed).bind (·.lookup "labels")
    | throw (IO.userError "missing source labels export")
  let some targetCell := (LinkedBehavior.exports World.probe moved.layout.installed).bind (·.lookup "labels")
    | throw (IO.userError "missing moved labels export")
  unless sourceCell == targetCell do throw (IO.userError "move changed the labels cell")
  let mut first := none
  for n in List.range 65 do
    match Machine.runProgram World.probe [] n state.installed,
        Machine.runProgram World.probe [] n moved.layout.installed with
    | .fuel, .fuel => if first.isSome then throw (IO.userError s!"fuel exhausted again at {n}")
    | .ok () a, .ok () b =>
      if first.isNone then
        unless n > 0 && a.cells[call.id + 1]?.map (·.size) == some 2 do
          throw (IO.userError "expected fuel exhaustion and both local cells")
        first := some n
      for final in [a, b] do
        let .ok (.obj addr) _ := readCell sourceCell final | throw (IO.userError "labels was not initialized")
        let some array := final.objAt addr | throw (IO.userError "labels array not allocated")
        unless array.props.lookup (.str "0") == some (.data (.str "ready") true true true) do
          throw (IO.userError "labels[0] did not contain the record value")
      unless (StateMatch.probe a b).isSome do throw (IO.userError s!"states differ at {n}")
    | _, _ => throw (IO.userError s!"unexpected outcome at {n}")
  unless first.isSome do throw (IO.userError "no normal run")
