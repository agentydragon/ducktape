module

import Operations.Graph
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.Run
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

private def replyWorld (throwReply : Bool) : World where
  σ := List Bool
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive call", state)
  hostRef := fun
    | .binding "prepare", state => some (.identity "prepare", state)
    | .binding "oracle", state => some (.identity "oracle", state)
    | _, _ => none
  talk := fun
    | .host "prepare" (.prim .undef) [] false, state =>
      (.done (.prim (.bool false)), state ++ [false])
    | .host "oracle" (.prim .undef) [.handle k] false, state =>
      (.call (.handle k) (.prim .undef) [], state ++ [false])
    | .value (.prim (.bool _)), state => (.done (.prim (.bool true)), state)
    | .threw _, state =>
      if throwReply then (.throw (.prim (.str "oracle failed")), state ++ [true])
      else (.done (.prim (.bool true)), state ++ [false])
    | _, state => (.unknown "unexpected initializer conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private def sourceText (callbackReadsMovedVar : Bool) : String :=
  "export let live = prepare(); " ++
    (if callbackReadsMovedVar then
      "function update() { live = moved; return true; } "
    else
      "function update() { live = true; return true; } ") ++
    "export const result = oracle(update); var moved = undefined; export const seen = live;"

private def moveVar (graph : GraphState) : Operation :=
  .move ⟨graph.entry, "worker.mjs", [3], .exact []⟩

private def checkReply (throwReply : Bool) (graph moved : GraphState)
    (accepted : graph.apply (moveVar graph) [] = .ok moved)
    (ordered : (moved.layout.proof matches .ordered _) = true) : IO Unit := do
  let world := replyWorld throwReply
  let proof := GraphState.apply_orderedLinks accepted ordered
  let _allFuelRuns := proof.equalRuns world [] 80
  let original := runProgram world [] 80 graph.installed
  let candidate := runProgram world [] 80 moved.layout.installed
  unless original == candidate do
    throw (IO.userError "the moved graph changed the exact host dialogue result")
  let movedLink ← IO.ofExcept (checkLink moved.layout.installed)
  let movedLinked := movedLink.forWorld world []
  let some (_, cells) := movedLinked.linked.find? (fun (m, _) => m.name == moved.layout.installed.entry)
    | throw (IO.userError "missing moved entry")
  let some live := cells.vars.lookup "live" | throw (IO.userError "missing live binding")
  let some result := cells.vars.lookup "result" | throw (IO.userError "missing result binding")
  let some seen := cells.vars.lookup "seen" | throw (IO.userError "missing suffix binding")
  match throwReply, candidate with
  | false, .ok () final =>
    unless final.world.state == [false, false, false] &&
        final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt result == some ⟨some (.bool true), false⟩ &&
        final.cellAt seen == some ⟨some (.bool true), false⟩ do
      throw (IO.userError "the normal reply lost prefix, callback or suffix effects")
  | true, .throw (.str "oracle failed") final =>
    unless final.world.state == [false, false, true] &&
        final.cellAt live == some ⟨some (.bool true), true⟩ &&
        final.cellAt result == some ⟨none, false⟩ &&
        final.cellAt seen == some ⟨none, false⟩ do
      throw (IO.userError "the throwing reply lost callback state or ran the suffix")
  | _, _ => throw (IO.userError "the moved graph reached the wrong host-reply completion")

def test : IO Unit := do
  let positive ← parseGraph (sourceText false)
  match accepted : positive.apply (moveVar positive) [] with
  | .error why => throw (IO.userError s!"independent undefined var move refused: {why.reason}")
  | .ok moved =>
    if ordered : (moved.layout.proof matches .ordered _) = true then
      checkReply false positive moved accepted ordered
      checkReply true positive moved accepted ordered
    else throw (IO.userError "the undefined var move did not establish ordered links")

  let negative ← parseGraph (sourceText true)
  match negative.apply (moveVar negative) [] with
  | .error _ => pure ()
  | .ok _ => throw (IO.userError "the checker moved a var read by a reentrant callback")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
