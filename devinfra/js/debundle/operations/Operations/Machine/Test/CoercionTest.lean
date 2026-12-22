module

import Operations.Machine.Coercion
import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS
open EsmSplit.Approaches.Operations.ImplicitSource

private def left := "function () { /* 🌱 L */ return seed; }"
private def right := "function () { /* 🌱 R */ return 7; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "const seed = 7; function make() { return [" ++ left ++ ", " ++ right ++ "]; } " ++
    "export const maker = make; const pair = make(); export const x = pair[0]; export const y = pair[1]; " ++
    "export const alias = x; export let current = x; const method = x.toString; export let events = ''; " ++
    "export function getter() { events += 'g'; current = y; return method; } " ++
    "export function throwing() { events += 't'; throw 'getter'; }"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "factory.mjs", [0, 1], .exact []⟩, .rename ⟨"factory.mjs", "make", "build"⟩]

private def replaceMethod (s : State World.probe) : IO (State World.probe) := do
  let .ok () changed := modifyObj functionToString (fun o =>
      { o with code := some (.host IntrinsicName.functionCall) }) s
    | throw (IO.userError "failed to change the intrinsic")
  return changed

private def exercise {p tree} (view : LiveClosureSource.View p tree) (program : Program) : IO Unit := do
  let some run := CallableReceiver.run? program p.final.startupDisplay 200
    | throw (IO.userError "graph did not finish")
  let some (current, x) := run.receiver? "current" | throw (IO.userError "missing current")
  let some y := run.address? "y" | throw (IO.userError "missing sibling")
  let some maker := run.address? "maker" | throw (IO.userError "missing factory")
  unless run.address? "x" == some x && run.address? "alias" == some x && x != y do
    throw (IO.userError "wrong receiver identity")
  for (name, expected) in [("x", left), ("alias", left), ("y", right)] do
    let some a := run.address? name | throw (IO.userError s!"missing {name}")
    for n in [1, 100] do
      let some r := machine? view n .add (.obj a) (.str "") run.state
        | throw (IO.userError "missed standard conversion")
      have _same := r.property (LiveClosureSource.dispatch view n) (fun _ => rfl)
      let .ok (.str text) after := r.val | throw (IO.userError "standard conversion stopped")
      unless text.toString? == some expected && (StateMatch.probe after run.state).isSome do
        throw (IO.userError s!"wrong source or successor for {name}")
  if (machine? view 0 .add (.obj x) (.str "") run.state).isSome ||
      (machine? view 1 .sub (.obj x) (.str "") run.state).isSome ||
      (machine? view 1 .add (.obj x) (.str "!") run.state).isSome then
    throw (IO.userError "accepted an unsupported conversion")
  let convert := fun a (s : State World.probe) => (machine? view 100 .add (.obj a) (.str "") s).map Subtype.val
  let some (.unknown (.model "unverified ordinary callable source") _) := convert maker run.state
    | throw (IO.userError "returned the edited factory")
  let some (.unknown (.model "stale callable display") _) := convert x {run.state with display := []}
    | throw (IO.userError "ignored stale display")
  let some (.unknown (.model "unverified Function.prototype.toString") _) := convert x (← replaceMethod run.state)
    | throw (IO.userError "trusted a changed but callable method")

  -- The getter changes the export after operand evaluation. Dispatch
  -- must still use x and retain the effects of exactly one lookup.
  let some events := run.exportCell? "events" | throw (IO.userError "missing effect log")
  let add := applyBinary (LiveClosureSource.dispatch view 100) .add (.obj x) (.str "")
  for name in ["getter", "throwing"] do
    let some getter := run.address? name | throw (IO.userError "missing getter")
    let .ok () changed := modifyObj x (fun o =>
        { o with props := (.str "toString", .accessor (.obj getter) .undef false true) :: o.props }) run.state
      | throw (IO.userError "failed to install getter")
    if (convert x changed).isSome then throw (IO.userError "certified a getter as a data read")
    if name == "throwing" then
      let .throw (.str (.text "getter")) t := add changed | throw (IO.userError "lost getter throw")
      unless t.cellAt events == some ⟨some (.str "t"), true⟩ && t.cellAt current == run.state.cellAt current do
        throw (IO.userError "lost the write before the throw")
    else
      let .ok (.str text) t := add changed | throw (IO.userError "getter conversion stopped")
      unless text.toString? == some left && t.cellAt current == some ⟨some (.obj y), true⟩ &&
          t.cellAt events == some ⟨some (.str "g"), true⟩ do
        throw (IO.userError "reread current or lost getter effects")
      let .unknown (.model "unverified Function.prototype.toString") u := add (← replaceMethod changed)
        | throw (IO.userError "trusted a stale getter result")
      unless u.cellAt events == t.cellAt events && u.cellAt current == t.cellAt current do
        throw (IO.userError "refused before the getter finished")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let p ← IO.ofExcept fixture
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
    let view ← IO.ofExcept (LiveClosureSource.check p tree)
    let decoded ← IO.ofExcept (GraphRealization.decode p.input p.final tree)
    let installed ← IO.ofExcept (LinkedInput.installTemplates decoded p.final.templates)
    exercise view p.initial.installed
    exercise view installed
    return .ok ()
  IO.ofExcept verdict
