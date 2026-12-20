module

import Operations.Graph
import Operations.Machine.Exchange
import Operations.Startup.Checkpoint
import EsmSplit.CoreJS.SuspendingFuel
import EsmSplit.CoreJS.Equivalence.StateMatch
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
  if (LinkedExchange.step? linked.ready [] call record).isSome then
    throw (IO.userError "rethrow passed the linked machine guard")
  if (MachineExchange.checkSchedule? [call, record] [record, call] 56 linked.ready).isSome then
    throw (IO.userError "rethrow passed the exchange guard")
  match Machine.runUnits 64 [call, record] linked.ready, Machine.runUnits 64 [record, call] linked.ready with
  | .throw (.num 0) a, .throw (.num 0) b =>
    let row := record.id + 1
    unless (a.heap[row]?.map (·.size)) == some 0 && (b.heap[row]?.map (·.size)) == some 2 do
      throw (IO.userError "the rethrow did not distinguish the record rows")
  | _, _ => throw (IO.userError "expected both schedules to rethrow")

-- Inspect both sides of the first completing budget on the actual program.
-- The probe fixes the world and display; only the budget is universally quantified.
private def boundary (p : Program) : IO (Σ t : State World.probe, PLift (∀ n,
    beforeJobs World.probe [] n p = if n < 29 then .fuel else .ok () t)) := do
  match hshort : beforeJobs World.probe [] 28 p, hdone : beforeJobs World.probe [] 29 p with
  | .fuel, .ok () t =>
    return ⟨t, ⟨fun n => Machine.Suspending.resultAtBoundary (k := 28)
      (run := fun i => beforeJobs World.probe [] i p)
      (fun le => M.le_bind (M.le_refl (link p)) (fun linked =>
        Machine.Suspending.runUnits_le le (unitsOf linked)) _) hshort hdone n⟩⟩
  | _, _ => throw (IO.userError "expected exhaustion at 28 and completion at 29")

public def main : IO Unit := do
  checkRethrow
  let state ← parse source
  let moved ← IO.ofExcept ((state.apply (.move ⟨state.entry, "early.mjs", [1, 2], .exact []⟩) []).mapError (·.reason))
  let .behavioral .allOutcomes (.machine _) (.machine family) := moved.layout.proof
    | throw (IO.userError "graph lost the all-budget machine exchange")
  have _all := family.run
  let linked := (← IO.ofExcept state.originalLink).link
  let call :: record :: labels :: _ := unitsOf linked.linked | throw (IO.userError "missing linked units")
  for (us, vs) in [([call, record], [record, call]), ([record, call, labels], [record, labels, call])] do
    unless (MachineExchange.checkSchedule? us vs 56 linked.ready).isSome do
      throw (IO.userError "machine did not certify the local call crossing at 64 ticks")
  let some sourceCell := (LinkedBehavior.exports World.probe state.installed).bind (·.lookup "labels")
    | throw (IO.userError "missing source labels export")
  let some targetCell := (LinkedBehavior.exports World.probe moved.layout.installed).bind (·.lookup "labels")
    | throw (IO.userError "missing moved labels export")
  unless sourceCell == targetCell do throw (IO.userError "move changed the labels cell")
  let ⟨a, ⟨left⟩⟩ ← boundary state.installed
  let ⟨b, ⟨right⟩⟩ ← boundary moved.layout.installed
  let some ⟨same⟩ := StateMatch.probe a b | throw (IO.userError "different states before jobs")
  have checkpoints (n : Nat) : beforeJobs World.probe [] n state.installed =
      beforeJobs World.probe [] n moved.layout.installed := by rw [left, right, same]
  have _drained (n : Nat) := MachineCheckpoint.transfer (checkpoints n)
  match h : Machine.runProgram World.probe [] 29 state.installed with
  | .ok () final =>
    have _started : StartupAt [] state.installed moved.layout.installed [] World.probe 29 :=
      StartupCompletes.transfer ⟨by simp [HostPromise.Worlds], final, h⟩ (checkpoints 29)
    unless final.cells[call.id + 1]?.map (·.size) == some 2 do
      throw (IO.userError "expected both local cells")
    let .ok (.obj addr) _ := readCell sourceCell final | throw (IO.userError "labels was not initialized")
    let some array := final.objAt addr | throw (IO.userError "labels array not allocated")
    unless array.props.lookup (.str "0") == some (.data (.str "ready") true true true) do
      throw (IO.userError "labels[0] did not contain the record value")
  | _ => throw (IO.userError "source startup did not drain normally")
