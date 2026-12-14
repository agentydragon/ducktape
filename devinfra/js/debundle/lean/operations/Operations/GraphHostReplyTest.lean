module

import Operations.Graph
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private def replyWorld (abrupt : Bool) : World where
  σ := List Bool
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive host call", state)
  hostRef := fun
    | .binding "oracle", state => some (.identity "oracle", state)
    | _, _ => none
  talk := fun
    | .host "oracle" (.prim .undef) [] false, state =>
      if abrupt then (.throw (.prim (.str "oracle failure")), state ++ [true])
      else (.done (.prim (.bool true)), state ++ [false])
    | _, state => (.unknown "unexpected host conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private def changedFalseBranch (candidate : CoreJS.Program) : CoreJS.Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "entry.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        if id != 2 then (id, stmt)
        else match stmt with
          | .ite test yes _ => (id, .ite test yes (.expr .undef))
          | _ => (id, stmt) } }

private def checkReply (abrupt : Bool) (state next : GraphState)
    (accepted : state.apply (.move ⟨state.entry, "worker.mjs", [0], .exact []⟩) [] = .ok next)
    (ordered : (next.layout.proof matches .ordered _) = true) : IO Unit := do
  let world := replyWorld abrupt
  have equal := GraphState.apply_orderedLinks accepted ordered
  have _sameRun := equal.equalRuns world [] 24
  let after := CoreJS.runProgram world [] 24 next.layout.installed
  let some [("result", result)] := exports world next.layout.installed
    | throw (IO.userError "the moved graph changed the result export")
  match abrupt, after with
  | true, .throw (.str "oracle failure") final =>
    let hostState : List Bool := final.world.state
    unless hostState == [true] && final.cellAt result == some ⟨none, false⟩ do
      throw (IO.userError "the thrown reply lost host state or ran the suffix")
  | false, .throw (.str "normal reply") final =>
    let hostState : List Bool := final.world.state
    unless hostState == [false] && final.cellAt result == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal reply lost host state or skipped the suffix")
  | _, _ => throw (IO.userError "the graph reached the wrong host-reply completion")
  if !abrupt then
    let mutant := changedFalseBranch next.layout.installed
    match CoreJS.runProgram world [] 24 mutant, after with
    | .throw (.str "normal reply") changed, .throw (.str "normal reply") original =>
      let changedHostState : List Bool := changed.world.state
      let originalHostState : List Bool := original.world.state
      unless changedHostState == originalHostState && changed.cellAt result == original.cellAt result do
        throw (IO.userError "the unselected-branch edit changed this reply's observations")
    | _, _ => throw (IO.userError "the unselected-branch edit changed the observed outcome")
    match checkMoveSchedule [] state.installed mutant true with
    | .error _ => pure ()
    | .ok _ => throw (IO.userError "the graph schedule accepted the changed false-reply branch")

def test : IO Unit := do
  let graph ← parseGraph
    ("function unused() { return 0; } export const result = oracle(); " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let op : Operation := .move ⟨graph.entry, "worker.mjs", [0], .exact []⟩
  match accepted : graph.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkReply false graph moved accepted ordered
      checkReply true graph moved accepted ordered
    else throw (IO.userError "the graph move did not establish ordered links")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
