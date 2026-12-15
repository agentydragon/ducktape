module

import Operations.MachineFamily
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations
open MachineFamily

-- Reject any host event out of order. Only the actual retained callback
-- returning 7 enables the decision, and only the resumed job can report.
private abbrev world (reply : Request) (report := true) : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding name, s => some (.identity name, s)
    | _, _ => none
  talk := fun
    | .host "register" (.prim .undef) [.handle 0] false, [] =>
      (.done (.prim .undef), ["register"])
    | .host "decide" (.prim .undef) [.prim (.num 7)] false, ["register"] =>
      (.call (.handle 0) (.prim .undef) [.prim (.num 7)], ["callback"])
    | .value (.prim (.num 7)), ["callback"] => (reply, ["answered"])
    | .host "report" (.prim .undef) [.prim (.num n)] false, ["answered"] =>
      if report then (.done (.prim .undef), [if n == 7 then "seven" else if n == 2 then "two" else "wrong"])
      else (.unknown "unanswered report", [])
    | _, s => (.unknown "unexpected interaction", s)

private def split (text : String) : IO GraphState := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource text)
  let entry := "entry.mjs"
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let graph ← IO.ofExcept (GraphState.init [] entry input)
  let values := "main/values.mjs"
  let cell := "main/cell.mjs"
  let batch := Operation.batch [⟨entry, values, [0, 2], .exact []⟩, ⟨entry, cell, [1, 3], .exact []⟩]
    [(entry, [values, cell])]
  let ops := [batch, .rename ⟨cell, "receive", "deliver"⟩]
  IO.ofExcept ((applyAll (·.apply · []) graph ops).mapError toString)

private def exercise {p q} (family : Checked p q) (d : Display) (reply : Request)
    (error : Option Val) (expected : Float) : IO Unit := do
  let w := world reply
  let observed ← IO.ofExcept (family.branch w d 256 error)
  have _production := observed.target.run
  let s := observed.paused
  let t := observed.final
  let some cells := exports w q | throw (IO.userError "target exports missing")
  let some live := cells.lookup "current" | throw (IO.userError "live cell missing")
  let some send := cells.lookup "send" | throw (IO.userError "callback missing")
  let some watch := cells.lookup "watch" | throw (IO.userError "promise missing")
  let some (.obj promise) := (s.cellAt watch).bind Binding.value | throw (IO.userError "lost promise")
  let some callback := s.world.handed[0]? | throw (IO.userError "missing host handle")
  unless SuspendExchange.waiting s watch promise false && s.world.state == ["answered"] &&
      t.world.state == [if expected == 7 then "seven" else "two"] && t.jobs.isEmpty &&
      (t.objAt promise).bind Obj.promise == some (.fulfilled .undef) do
    throw (IO.userError "lost suspended observer or report")
  for state in [s, t] do
    unless state.world.handed[0]? == some callback && state.cellAt live == some ⟨some (.num expected), true⟩ &&
        (state.cellAt send).bind Binding.value == some (.obj callback) do
      throw (IO.userError "wrong retained identity or live export")

public def main (args : List String) : IO Unit := do
  let [path] := args | throw (IO.userError "expected the denial fixture")
  let text ← IO.FS.readFile path
  let graph ← split text
  let d := graph.startupDisplay
  unless d.any (fun (_, name) => name == "deliver") do throw (IO.userError "lost rename")
  let family ← IO.ofExcept (MachineFamily.check graph.installed graph.layout.installed)
  let grant := Request.done (.prim (.bool true))
  let denial := Request.done (.prim (.bool false))
  let refusal := Request.throw (.prim (.str "refused"))
  exercise family d grant none 7
  exercise family d denial none 2
  exercise family d refusal (some (.str "refused")) 7
  if (family.branch (world grant) d 8 none).isOk ||
      (family.branch (world (.unknown "no answer")) d 256 none).isOk ||
      (family.branch (world refusal) d 256 none).isOk ||
      (family.branch (world refusal) d 256 (some (.str "other"))).isOk ||
      (family.branch (world grant false) d 256 none).isOk then
    throw (IO.userError "accepted an incomplete or unexpected ending")
  -- Check each alternative against the original installed program.
  -- On grant the denial-only mutation has no effect.
  for (old, replacement) in [("receive(deny)", "receive(grant)"),
      ("decide(grant)", "decide(deny)"), ("live as current", "live as other")] do
    let changed ← split (text.replace old replacement)
    if (MachineFamily.check graph.installed changed.layout.installed).isOk then
      throw (IO.userError s!"accepted changed {old}")
  -- Even matching calls on the two sides need a proved scope rule.
  let compound ← split (text.replace "decide(grant)" "decide(grant + 0)")
  if (MachineFamily.check compound.installed compound.layout.installed).isOk then
    throw (IO.userError "accepted an unsupported compound argument")
