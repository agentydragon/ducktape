module

import Operations.Machine.Source.Method
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def raw := "function fn() { /* original */ return 7; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "function marker() {} " ++ raw ++ " const x = fn; const method = x.toString; " ++
    "let events = ''; function simple() { return method; } " ++
    "function writes() { events += 'g'; return this === x ? method : null; } " ++
    "function raises() { events += 't'; throw 'getter'; } " ++
    "export const result = x.toString(); export const copy = result;"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "fn.mjs", [1], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

private def getter (s : State World.probe) (env : Env) (name : CoreJS.Name) : IO (State World.probe) := do
  let .ok (.obj fn) _ := readVar env name s | throw (IO.userError "missing getter")
  let .ok () changed := modifyObj functionProto (fun o =>
      {o with props := (.str "toString", .accessor (.obj fn) .undef false true) :: o.props}) s
    | throw (IO.userError "installing getter failed")
  return changed

private def exercise {p tree} (view : LiveClosureSource.View p tree) (program : Program) : IO Unit := do
  let .ok modules ready := link program (initialState World.probe program.regions p.final.startupDisplay)
    | throw (IO.userError "link failed")
  let units := unitsOf modules
  let i := units.findIdx (·.id == 8)
  let (id, .decl .const dest rhs, env) :: rest := units.drop i | throw (IO.userError "missing method declaration")
  unless dest == "result" && (SyntaxMatch.exprEq rhs (SourceMethod.expression "x")).isSome &&
      rest.map LinkedUnit.id == [9] do throw (IO.userError "wrong call or suffix")
  let resume (n : Nat) : M World.probe Unit := MachineSourceMethod.resume (LiveClosureSource.dispatchWith view) n id env dest "x" rest
  let stock (n : Nat) : M World.probe Unit := MachineSourceMethod.resume Machine.call n id env dest "x" rest
  for n in [0, 1, 2, 3, 4, 89] do
    let .ok () before := Machine.runUnits (n + 11) (units.take i) ready | throw (IO.userError "prefix stopped")
    let .unknown (.world "host function %Function.prototype.toString% is called") stopped :=
        Machine.runUnits (n + 11) units ready | throw (IO.userError "lost stock refusal")
    let .unknown (.world "host function %Function.prototype.toString% is called") replay := stock n before
      | throw (IO.userError "changed stock reply")
    unless (StateMatch.probe stopped replay).isSome do throw (IO.userError "changed stock state")
    let .ok () done := resume n before | throw (IO.userError "source declaration stopped")
    let .ok (.str copy) _ := readVar env "copy" done | throw (IO.userError "suffix did not run")
    unless copy.toString? == some raw && done.region == 0 do throw (IO.userError "wrong source or region")

    -- The same closure needs seven ticks in either position. A getter
    -- gets n+5, while a data override gets only n+3.
    let inherited ← getter before env "simple"
    if n < 2 then
      let .fuel := resume n inherited | throw (IO.userError "getter returned too soon")
      pure ()
    else
      let .ok () after := resume n inherited | throw (IO.userError "getter ran out of fuel")
      let .ok (.str text) _ := readVar env "copy" after | throw (IO.userError "lost getter result")
      unless text == copy do throw (IO.userError "wrong inherited source")
    let .ok (.obj simple) _ := readVar env "simple" before | throw (IO.userError "missing override")
    let .ok (.obj x) _ := readVar env "x" before | throw (IO.userError "missing receiver")
    let .ok () changed := modifyObj x (fun o =>
        {o with props := (.str "toString", .data (.obj simple) true false true) :: o.props}) before
      | throw (IO.userError "installing override failed")
    if n < 4 then
      let .fuel := resume n changed | throw (IO.userError "override borrowed the lookup budget")
      pure ()
    else
      let .ok () after := resume n changed | throw (IO.userError "override stopped")
      let .ok (.obj v) _ := readVar env "copy" after | throw (IO.userError "substituted source for override")
      unless v == functionToString do throw (IO.userError "wrong override result")
    if n == 89 then
      let .ok () written := resume n (← getter before env "writes") | throw (IO.userError "writing getter stopped")
      let .ok (.str (.text "g")) _ := readVar env "events" written | throw (IO.userError "lost getter write")
      let .ok (.str text) _ := readVar env "copy" written | throw (IO.userError "missing getter source")
      unless text == copy do throw (IO.userError "wrong getter receiver")
      let raises ← getter before env "raises"
      let .throw (.str (.text "getter")) t := resume n raises | throw (IO.userError "lost getter throw")
      let .throw (.str (.text "getter")) actual := Machine.runUnits (n + 11) (units.drop i) raises
        | throw (IO.userError "stock getter did not throw")
      let .ok (.str (.text "t")) _ := readVar env "events" t | throw (IO.userError "lost throw effects")
      unless (StateMatch.probe actual t).isSome && t.region == id + 1 do
        throw (IO.userError "changed throw state or ran suffix")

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
