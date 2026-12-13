module

import Operations.Move
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.LinkedInput
import EsmSplit.ESTreeUnits
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior CoreJS.HoistedFunctionLink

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

private def sourceText : String :=
  "function unused() { return 0; } export const result = oracle(); " ++
    "if (result) throw 'normal reply'; else throw 'false reply';"

private def decodeSource : IO LinkedInput.DecodedSource := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource sourceText)
  let nodes ← IO.ofExcept (ESTreeUnits.checkedNodes parsed.program sourceText)
  IO.ofExcept (LinkedInput.decodeOperationsSourceNodes nodes "entry.mjs" [])

private def operation : MoveOperation :=
  { source := "entry.mjs", target := "worker.mjs", units := [0] }

private def falseReplyMutant (candidate : Program) : Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != "entry.mjs" then m
      else { m with body := m.body.map fun (id, stmt) =>
        if id != 2 then (id, stmt)
        else match stmt with
          | .ite test yes _ => (id, .ite test yes (.expr .undef))
          | _ => (id, stmt) } }

private def checkReply (abrupt : Bool) (state moved : ProvenCoreJS)
    (accepted : applyChecked state operation = .ok moved)
    (ordered : (moved.proof matches .ordered _) = true) : IO Unit := do
  let world := replyWorld abrupt
  let checked ← IO.ofExcept (checkLink state.baseline)
  let linked := checked.forWorld world []
  if root : linked.ready.region = 0 then
    match cut : executableUnits linked with
    | [(id, .decl .const x (.call callee args), env), suffix] =>
      match reached : suspend callFn 22 [] id env x callee args [suffix] linked.ready with
      | .ok pending atCall =>
        let hit : Reaches state.baseline [] callFn 22 id pending atCall :=
          ⟨linked, [], env, x, callee, args, [suffix], root, cut, reached⟩
        have transferred := applyChecked_openCall (state := state)
          (operation := operation) accepted ordered hit
        have movedRun : CoreJS.runProgram world [] 24 moved.program =
            pending.invoke (callFn 22) atCall := transferred.runProgram
        have sourceRun : CoreJS.runProgram world [] 24 state.baseline =
            pending.invoke (callFn 22) atCall := hit.runProgram
        have _sameRun : CoreJS.runProgram world [] 24 moved.program =
            CoreJS.runProgram world [] 24 state.baseline := movedRun.trans sourceRun.symm
        let movedRunValue := CoreJS.runProgram world [] 24 moved.program
        let some [("result", result)] := exports world moved.program
          | throw (IO.userError "the move changed the result export")
        match abrupt, movedRunValue with
        | true, .throw (.str "oracle failure") final =>
          unless final.cellAt result == some ⟨none, false⟩ do
            throw (IO.userError "the abrupt reply ran the continuation")
        | false, .throw (.str "normal reply") final =>
          unless final.cellAt result == some ⟨some (.bool true), false⟩ do
            throw (IO.userError "the normal reply did not initialize the result and run the suffix")
        | _, _ => throw (IO.userError "the host reply reached the wrong completion")
        -- This edit changes only the branch the selected world does not take.
        if !abrupt then
          let mutant := falseReplyMutant moved.program
          match CoreJS.runProgram world [] 24 mutant, movedRunValue with
          | .throw (.str "normal reply") changed, .throw (.str "normal reply") original =>
            unless changed.cellAt result == original.cellAt result do
              throw (IO.userError "the adversarial edit changed the observed true-reply run")
          | _, _ => throw (IO.userError "the adversarial edit changed the observed true-reply outcome")
          match checkMoveSchedule [] state.baseline mutant with
          | .error _ => pure ()
          | .ok _ => throw (IO.userError "the checker accepted a changed false-reply branch")
      | _ => throw (IO.userError "the host call was not reached")
    | _ => throw (IO.userError "expected a direct host call followed by its conditional suffix")
  else throw (IO.userError "link did not finish in the root region")

def test : IO Unit := do
  let decoded ← decodeSource
  let state ← IO.ofExcept (initialDecoded [] decoded)
  match accepted : applyChecked state operation with
  | .error reason => throw (IO.userError reason)
  | .ok moved =>
    if ordered : (moved.proof matches .ordered _) = true then
      checkReply false state moved accepted ordered
      checkReply true state moved accepted ordered
    else
      throw (IO.userError "the accepted move did not retain ordered evidence")

end EsmSplit.Approaches.Operations

public def main : IO Unit :=
  EsmSplit.Approaches.Operations.test
