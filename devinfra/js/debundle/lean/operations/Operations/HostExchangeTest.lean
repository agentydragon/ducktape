module

import Operations.HostExchange
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open EsmSplit.Approaches.Operations.HostExchange

private abbrev host (fail : Bool) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "register", s => some (.identity "register", s)
    | .binding "choose", s => some (.identity "choose", s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle _] false, [] =>
      (.done (.prim (.bool true)), ["registered"])
    | .host "choose" (.prim .undef) [.prim (.bool true)] false, ["registered"] =>
      if fail then (.throw (.prim (.str "offline")), ["registered", "throw"])
      else (.done (.prim (.num 42)), ["registered", "return"])
    | _, s => (.unknown "unexpected request", s)

-- Move the prefix to a provider with the ordinary exact layout checker.
-- Preserve the decoder's IDs when proposing the remaining exchange.
private def exampleGraph (decl callback : String) : IO (GraphState × Program) := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource (
    "const ask = choose; function saved() { return " ++ callback ++ "; } " ++
    "const ready = !!!!register(saved); " ++ decl ++ " export const result = ask(ready);"))
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] file.name input)
  let move : MoveOperation := ⟨file.name, "provider.mjs", [0], .exact []⟩
  let split ← IO.ofExcept ((graph.apply (.move move) []).mapError (·.reason))
  let p := split.checked.program
  let some m := p.find file.name | throw (IO.userError "missing entry")
  let [saved, ready, pivot, call] := m.body | throw (IO.userError "unexpected units")
  let target := { m with body := [saved, ready, call, pivot] }
  return (split, { p with modules := p.modules.map fun part => if part.name == m.name then target else part })

private def successful (fail : Bool) : IO Unit := do
  let (split, candidate) ← exampleGraph "const flag = true;" "ready"
  let checked ← IO.ofExcept (checkInstalled split candidate (host fail) 96 2)
  have _preserved := checked.equivalent checked.installed
  let c := checked.proof
  unless c.operation == "choose" && c.site.argument == .bool true &&
      c.state.world.state == ["registered"] && c.state.world.handed.size == 1 do
    throw (IO.userError "missing earlier host effect or wrong request")
  let some result := c.entries.lookup "result" | throw (IO.userError "missing live result")
  let p := Machine.runProgram true (host fail) split.startupDisplay 100 split.installed
  let q := Machine.runProgram true (host fail) split.startupDisplay 100 checked.output
  match p, q with
  | .ok () a, .ok () b =>
    unless !fail && a.world.state == ["registered", "return"] &&
        (a.cellAt result).bind Binding.value == some (.num 42) &&
        (a.cellAt c.cell).bind Binding.value == some (.bool true) &&
        (StateMatch.state a b).isSome do
      throw (IO.userError "the normal reply did not join")
  | .throw (.str "offline") a, .throw (.str "offline") b =>
    unless fail && a.world.state == ["registered", "throw"] &&
        a.cellAt result == some ⟨none, false⟩ && a.cellAt c.cell == some ⟨some (.bool true), false⟩ &&
        b.cellAt c.cell == some ⟨none, false⟩ && (StateMatch.state a (b.assign c.cell (.bool true))).isSome do
      throw (IO.userError "lost the private difference on throw")
  | _, _ => throw (IO.userError "unexpected endings")
  let .error "incomplete prefix" := checkInstalled split candidate (host fail) 0 2
    | throw (IO.userError "accepted an exhausted prefix")

private def refused (decl callback : String) : IO Unit := do
  let (split, candidate) ← exampleGraph decl callback
  let .error "exposed initializer" := checkInstalled split candidate (host true) 96 2
    | throw (IO.userError "did not reject the exposed private cell")

  -- Both schedules return the same result on the ordinary branch. Only
  -- the throw leaves the retained callback with different reads.
  if callback == "flag" then
    let output ← IO.ofExcept (LinkedInput.installTemplates candidate split.templates)
    let invokeSaved (p : Program) : IO (Res (host true) Val) := do
      let .throw (.str "offline") t := Machine.runProgram true (host true) split.startupDisplay 100 p
        | throw (IO.userError "did not throw after registration")
      let .ok saved u := fromW (.handle 0) t | throw (IO.userError "lost callback")
      return Machine.call true 100 saved .undef [] u
    let .ok (.bool true) _ ← invokeSaved split.installed | throw (IO.userError "missing earlier write")
    let .throw (.error .reference _) _ ← invokeSaved output | throw (IO.userError "missed callback TDZ")

public def main : IO Unit := do
  successful false
  successful true
  refused "export const flag = true;" "ready"
  refused "const flag = true;" "flag"
