module

import Checker.Graph.Layout
import Checker.Graph.Transition
import Checker.Ordered.Execution
import CoreJS.Modules.LinkWorld
import CoreJS.Machine.Basic
import NativeJS.Input

open Debundle.Request

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

private def replyWorld (answer : Option Bool) : World where
  σ := List (Option Bool)
  init := []
  step := fun _ _ _ state => (.unknown "unexpected primitive host call", state)
  hostRef := fun
    | .binding "oracle", state => some (.identity (.embedder "oracle"), state)
    | _, _ => none
  talk := fun
    | .host (.embedder "oracle") (.prim .undef) [] false, state =>
      let reply : Request := match answer with
        | none => .throw (.prim (.str "oracle failure"))
        | some value => .done (.prim (.bool value))
      (reply, state ++ [answer])
    | _, state => (.unknown "unexpected host conversation", state)

private def parseGraph (source : String) : IO LinkedGraph := do
  let parsed ← IO.ofExcept (NativeJS.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (LinkedGraph.init [] file.name input)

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

private def checkReply (p q mutant : Program) (answer : Option Bool) : IO Unit := do
  let world := replyWorld answer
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
  let moved ← IO.ofExcept ((LinkedGraph.applyLayout graph
    { moves := [⟨graph.entry, "worker.mjs", [0], []⟩],
      imports := [{ module := graph.entry, requests := ["worker.mjs"] }] } []).mapError (·.reason))
  checkSite graph.originalLink
  checkSite moved.layout.link
  let mutant := changedFalseBranch moved.layout.installed
  for answer in [some true, some false, none] do
    checkReply graph.installed moved.layout.installed mutant answer
  let changed ← IO.ofExcept (checkProbePair graph.installed mutant)
  if (Relational.certify [] changed).isOk then
    throw (IO.userError "the checker accepted a changed false-reply branch")

end Debundle.Checker

public def main : IO Unit := Debundle.Checker.test
