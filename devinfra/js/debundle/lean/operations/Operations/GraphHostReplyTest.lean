module

import Operations.Graph
import Operations.OrderedExecution
import EsmSplit.CoreJS.LinkedBehavior
import EsmSplit.CoreJS.OpenCall
import EsmSplit.CoreJS.Run
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.HoistedFunctionLink CoreJS.LinkedBehavior

private def replyWorld (answer : Option Bool) : World where
  σ := List (Option Bool)
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive host call", state)
  hostRef := fun
    | .binding "oracle", state => some (.identity "oracle", state)
    | _, _ => none
  talk := fun
    | .host "oracle" (.prim .undef) [] false, state =>
      let reply : Request := match answer with
        | none => .throw (.prim (.str "oracle failure"))
        | some value => .done (.prim (.bool value))
      (reply, state ++ [answer])
    | _, state => (.unknown "unexpected host conversation", state)

private def parseGraph (source : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [] file.name input)

private def changedFalseBranch (candidate : CoreJS.Program) : CoreJS.Program :=
  { candidate with modules := candidate.modules.map fun m =>
      if m.name != candidate.entry then m
      else { m with body := m.body.map fun (id, stmt) =>
        match stmt with
        | .ite test yes _ => (id, .ite test yes (.expr .undef))
        | _ => (id, stmt) } }

/-- Retain the open-call equations for the actual pending call and suffix. -/
private def checkOpenCall {p q : Program} {w : World} (links : OrderedLinks p q)
    (linked : CheckedLink p w []) : IO Unit := do
  if root : linked.ready.region = 0 then
    match cut : executableUnits linked with
    | [(id, .decl .const x (.call callee args), env), suffix] =>
      match reached : suspend callFn 22 [] id env x callee args [suffix] linked.ready with
      | .ok pending atCall =>
        have hit : Reaches p [] callFn 22 id pending atCall :=
          ⟨linked, [], env, x, callee, args, [suffix], root, cut, reached⟩
        have _source : CoreJS.runProgram w [] 24 p = pending.invoke (callFn 22) atCall := hit.runProgram
        have _target : CoreJS.runProgram w [] 24 q = pending.invoke (callFn 22) atCall :=
          (links.openCall hit).runProgram
        pure ()
      | _ => throw (IO.userError "the host call was not reached")
    | _ => throw (IO.userError "expected a direct host call followed by its conditional suffix")
  else throw (IO.userError "link did not finish in the root region")

private def checkReply {p q : Program} (pair : CheckedProbePair p q) (links : OrderedLinks p q)
    (schedule : SameScheduleFrom 2 p q) (mutant : Program) (answer : Option Bool) : IO Unit := do
  let world := replyWorld answer
  have _sameRun := links.equalRuns world [] 24
  checkOpenCall links (pair.before.forWorld world [])
  have _sameMachine : Machine.runProgram world [] 24 p = Machine.runProgram world [] 24 q :=
    schedule.run world [] (by decide)
  let some [("result", result)] := exports world q
    | throw (IO.userError "the moved graph changed the result export")
  let .throw reason final := Machine.runProgram world [] 24 q
    | throw (IO.userError "expected the host or the selected branch to throw")
  let expected := match answer with
    | none => "oracle failure"
    | some true => "normal reply"
    | some false => "false reply"
  unless reason == .str expected && (show List (Option Bool) from final.world.state) == [answer] &&
      final.cellAt result == some ⟨answer.map Val.bool, false⟩ do
    throw (IO.userError "wrong exception, host state or result initialization")
  -- The true reply and the host throw both hide this change. Only the
  -- false reply reaches the edited branch and now completes normally.
  let changed ← match answer, Machine.runProgram world [] 24 mutant with
    | some false, .ok () t => pure t
    | some true, .throw e t | none, .throw e t =>
      unless e == reason do throw (IO.userError "the edit changed an unrelated throw")
      pure t
    | _, _ => throw (IO.userError "the edit must change only the false reply's completion")
  unless (show List (Option Bool) from changed.world.state) == final.world.state &&
      changed.cellAt result == final.cellAt result do
    throw (IO.userError "the branch edit changed the host call or assignment")

def test : IO Unit := do
  let graph ← parseGraph
    ("function unused() { return 0; } export const result = oracle(); " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let op : Operation := .move ⟨graph.entry, "worker.mjs", [0], .exact []⟩
  match accepted : graph.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    match order : moved.layout.proof with
    | .ordered saved =>
      let some ⟨ev⟩ := saved.machine | throw (IO.userError "missing ordered machine evidence")
      have log := applyAll_snoc (applyAll_nil (·.apply · []) graph) accepted
      have evidence : OrderedMachine.Evidence graph.installed moved.layout.installed := by
        rw [← (GraphState.applyAll_context log).1]
        exact ev
      let pair : CheckedProbePair graph.installed moved.layout.installed :=
        ⟨(← IO.ofExcept graph.originalLink).link, ← IO.ofExcept moved.layout.link⟩
      have links := GraphState.apply_orderedLinks accepted (by simp [order])
      have schedule := evidence.schedule pair 2 (.inl (by decide))
      let mutant := changedFalseBranch moved.layout.installed
      for answer in [some true, some false, none] do
        checkReply pair links schedule mutant answer
      for allowExchange in [false, true] do
        if (checkMoveSchedule [] graph.installed mutant allowExchange).isOk then
          throw (IO.userError "the checker accepted a changed false-reply branch")
    | _ => throw (IO.userError "the graph move did not establish ordered links")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
