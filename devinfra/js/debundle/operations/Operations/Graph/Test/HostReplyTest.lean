module

import Operations.Graph
import Operations.Ordered.Execution
import EsmSplit.CoreJS.Modules.LinkWorld
import EsmSplit.CoreJS.Machine.Machine
import NativeJs.Input

namespace EsmSplit.Approaches.Operations

open CoreJS CoreJS.LinkedBehavior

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

private def checkSite {p : Program} (link : CheckedLink p World.probe []) : IO Unit := do
  let [call, branch] := OrderedMachine.active link
    | throw (IO.userError "expected the host call and its conditional suffix")
  unless link.ready.region == 0 && (call.stmt matches .decl .const _ (.call _ [])) &&
      (branch.stmt matches .ite _ _ _) do
    throw (IO.userError "expected a nullary initializer followed by the reply branch")

private def checkReply {p q : Program} (schedule : SameScheduleFrom 2 p q)
    (mutant : Program) (answer : Option Bool) : IO Unit := do
  let world := replyWorld answer
  have _before : beforeJobs world [] 24 p = beforeJobs world [] 24 q :=
    schedule.before world [] (by decide)
  have _sameMachine : Machine.runProgram world [] 24 p = Machine.runProgram world [] 24 q :=
    schedule.run world [] (by decide)
  let some [("result", result)] := exports world p
    | throw (IO.userError "missing source result export")
  let expected := match answer with
    | none => "oracle failure"
    | some true => "normal reply"
    | some false => "false reply"
  let binding : CoreJS.Binding := ⟨answer.map Val.bool, false⟩
  for program in [p, q] do
    let some [("result", cell)] := exports world program
      | throw (IO.userError "missing result export")
    let .throw reason final := Machine.runProgram world [] 24 program
      | throw (IO.userError "expected the host or the selected branch to throw")
    unless reason == .str expected && (show List (Option Bool) from final.world.state) == [answer] &&
        cell == result && final.cellAt cell == some binding do
      throw (IO.userError "wrong exception, host state or result initialization")
  -- The true reply and the host throw both hide this change. Only the
  -- false reply reaches the edited branch and now completes normally.
  let changed ← match answer, Machine.runProgram world [] 24 mutant with
    | some false, .ok () t => pure t
    | some true, .throw e t | none, .throw e t =>
      unless e == .str expected do throw (IO.userError "the edit changed an unrelated throw")
      pure t
    | _, _ => throw (IO.userError "the edit must change only the false reply's completion")
  unless (show List (Option Bool) from changed.world.state) == [answer] &&
      changed.cellAt result == some binding do
    throw (IO.userError "the branch edit changed the host call or assignment")

def test : IO Unit := do
  let graph ← parseGraph
    ("function unused() { return 0; } export const result = oracle(); " ++
      "if (result) throw 'normal reply'; else throw 'false reply';")
  let op : Operation := .move ⟨graph.entry, "worker.mjs", [0], .exact []⟩
  match accepted : graph.apply op [] with
  | .error why => throw (IO.userError why.reason)
  | .ok moved =>
    match moved.layout.proof with
    | .ordered saved =>
      let some ⟨ev⟩ := saved.machine | throw (IO.userError "missing ordered machine evidence")
      have log := applyAll_snoc (applyAll_nil (·.apply · []) graph) accepted
      have evidence : OrderedMachine.Evidence graph.installed moved.layout.installed := by
        rw [← (GraphState.applyAll_context log).1]
        exact ev
      let pair : CheckedProbePair graph.installed moved.layout.installed :=
        ⟨(← IO.ofExcept graph.originalLink).link, ← IO.ofExcept moved.layout.link⟩
      checkSite pair.before
      checkSite pair.after
      have schedule := evidence.schedule pair 2 (.inl (by decide))
      let mutant := changedFalseBranch moved.layout.installed
      for answer in [some true, some false, none] do
        checkReply schedule mutant answer
      for allowExchange in [false, true] do
        if (checkMoveSchedule [] graph.installed mutant allowExchange).isOk then
          throw (IO.userError "the checker accepted a changed false-reply branch")
    | _ => throw (IO.userError "the graph move did not establish ordered links")

end EsmSplit.Approaches.Operations

public def main : IO Unit := EsmSplit.Approaches.Operations.test
