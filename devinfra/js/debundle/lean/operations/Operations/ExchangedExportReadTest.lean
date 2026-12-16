module

import Operations.Graph
import Operations.GraphReadbackTrace
import Operations.Schedule
import EsmSplit.CoreJS.LinkedBehavior
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

namespace EsmSplit.Approaches.Operations

private def addModule (input : GraphInput) (name text : String) : IO GraphInput := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let file ← IO.ofExcept (GraphModule.fromAST name parsed.program)
  IO.ofExcept (input.push file)

private def exchangeGraph : IO GraphState := do
  let input ← addModule {} "entry.mjs"
    ("import { phase } from \"./prefix.mjs\"; export let live = 0; export const moved = 7; " ++
      "function failAfterRead() { live = moved + phase; throw { name: \"Stopped\", seen: moved, live }; } " ++
      "failAfterRead();")
  let input ← addModule input "prefix.mjs" "export let phase = 0; phase = 1;"
  IO.ofExcept (GraphState.init [] "entry.mjs" input)

private def movedGraph (graph : GraphState) : IO GraphState := do
  let move : MoveOperation := ⟨"entry.mjs", "moved.mjs", [2], .exact []⟩
  IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))

def test : IO Unit := do
  let graph ← exchangeGraph
  let moved ← movedGraph graph
  let candidate := moved.layout.installed
  let pair ← IO.ofExcept (checkProbePair graph.installed candidate)
  let .ok checked := checkMoveNaming [] pair true
    | throw (IO.userError "the production checker refused the exact exported-cell exchange")
  match exchange : checked with
  | .ordered _ => throw (IO.userError "expected a genuine exchanged schedule")
  | .exchanged _ _ failure _ =>
    unless failure.isNone do throw (IO.userError "the exact exchange had a fallback failure")
    if exactRun : checked.proof.strength = .allOutcomes then
      let source := pair.before
      let target := pair.after
      let admitted : HostPromise.Worlds [] World.probe := by simp [HostPromise.Worlds]
      have holds : Strength.Holds .allOutcomes (HostPromise.Worlds []) graph.installed candidate :=
        exactRun ▸ checked.proof.holds
      let ⟨same⟩ ← IO.ofExcept (checkBeforeJobs holds admitted source target 120 (some ⟨pair, checked.proof⟩))
      match trace : machineTrace 128 0 (unitsOf source.linked) source.ready with
      | .stopped _ final _ (.threw thrown) =>
        unless thrown matches .obj _ do
          throw (IO.userError "the callback did not throw its observation record")
        have sourceTrace : StartupTrace source 128 final (some thrown) := by
          unfold StartupTrace
          rw [trace]
          rfl
        have transfer := StartupTrace.transfer checked source target same sourceTrace
        have _completed : Machine.runProgram true World.probe [] 128 candidate = .throw thrown final :=
          transfer.2.1
        match exportRows : exports World.probe graph.installed with
        | some [("live", live), ("moved", movedCell)] =>
          have liveMember : ("live", live) ∈ [("live", live), ("moved", movedCell)] := by simp
          have _preserved := transfer.2.2 _ exportRows "live" live liveMember
          unless readCell live final matches .ok (.num 8) _ do
            throw (IO.userError "the effectful prefix or callback write was lost before the throw")
          unless readCell movedCell final matches .ok (.num 7) _ do
            throw (IO.userError "source moved export had the wrong value")
          match Machine.runProgram true World.probe [] 128 candidate with
          | .throw targetThrown targetFinal =>
            unless targetThrown == thrown do
              throw (IO.userError "the checked exchange changed the callback's thrown value")
            unless readCell live targetFinal matches .ok (.num 8) _ do
              throw (IO.userError "the checked exchange changed the post-throw live export read")
          | _ => throw (IO.userError "the exchanged candidate did not preserve the callback throw")
          pure ()
        | _ => throw (IO.userError "source exports did not resolve to the two expected live cells")
      | _ => throw (IO.userError "expected the callback to throw after observing the moved binding")
    else throw (IO.userError "checked exchange lost exact run evidence")

end EsmSplit.Approaches.Operations

public def main : IO Unit := do
  EsmSplit.Approaches.Operations.test
