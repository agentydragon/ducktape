module

import Operations.Source.Method
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def raw := "function fn() { /* original */ return 7; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "function marker() {} " ++ raw ++ " export const x = fn; " ++
    "const method = x.toString; export const handler = {}; export let events = ''; " ++
    "export function inert() { return this === x ? method : null; } " ++
    "export function writes() { events += 'g'; return method; } " ++
    "export function raises() { events += 't'; throw 'getter'; } " ++
    "export function custom() { return this === x ? 'override' : 'wrong'; }"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "fn.mjs", [1], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

private def exercise {p tree} (view : LiveClosureSource.View p tree) (program : Program) : IO Unit := do
  let some run := CallableReceiver.run? program p.final.startupDisplay 200
    | throw (IO.userError "machine startup failed")
  let some x := run.address? "x" | throw (IO.userError "missing receiver")
  let some events := run.exportCell? "events" | throw (IO.userError "missing effect log")
  let some ⟨plain⟩ := SourceMethod.intrinsic? run.state x | throw (IO.userError "missed plain method")
  have _lookup := plain (Machine.call 0)
  let .fuel := SourceMethod.invoke view 0 x run.state | throw (IO.userError "source without fuel")
  let .ok (.str text) same := SourceMethod.invoke view 1 x run.state
    | throw (IO.userError "missing ordinary source")
  unless text.toString? == some raw && (StateMatch.probe same run.state).isSome do
    throw (IO.userError "wrong ordinary source or state")

  for name in ["inert", "writes", "raises"] do
    let some getter := run.address? name | throw (IO.userError "missing inherited getter")
    let .ok () s := modifyObj functionProto (fun o =>
        { o with props := (.str "toString", .accessor (.obj getter) .undef false true) :: o.props }) run.state
      | throw (IO.userError "failed to install getter")
    if (SourceMethod.ordinary? s x).isSome || (SourceMethod.checked? (Machine.call 0) x s).isSome then
      throw (IO.userError "skipped a getter")
    unless (SourceMethod.checked? (Machine.call 100) x s).isSome == (name == "inert") do
      throw (IO.userError "wrong getter state check")
    if name == "raises" then
      let .throw (.str (.text "getter")) t := SourceMethod.invoke view 100 x s
        | throw (IO.userError "lost the getter throw")
      unless t.cellAt events == some ⟨some (.str "t"), true⟩ do throw (IO.userError "lost getter write")
    else
      let .ok (.obj method) t := getProp (Machine.call 100) (.obj x) (.str "toString") s
        | throw (IO.userError "wrong getter receiver")
      let .ok (.str source) u := SourceMethod.invoke view 100 x s
        | throw (IO.userError "source read stopped after getter")
      let expected : Val := if name == "inert" then .str "" else .str "g"
      unless method == functionToString && source.toString? == some raw &&
          u.cellAt events == some ⟨some expected, true⟩ && (StateMatch.probe t u).isSome do
        throw (IO.userError "wrong text or post-getter state")

  let some custom := run.address? "custom" | throw (IO.userError "missing override")
  let .ok () changed := modifyObj x (fun o =>
      { o with props := (.str "toString", .data (.obj custom) true false true) :: o.props }) run.state
    | throw (IO.userError "failed to install override")
  unless (SourceMethod.ordinary? changed x).isSome && (SourceMethod.intrinsic? changed x).isNone &&
      (SourceMethod.checked? (Machine.call 100) x changed).isNone do
    throw (IO.userError "confused a data override with the intrinsic")
  let .ok (.str (.text "override")) _ := SourceMethod.invoke view 100 x changed
    | throw (IO.userError "lost the override or its receiver")

  -- A transparent proxy forwards the method, but remains the receiver.
  let some handler := run.address? "handler" | throw (IO.userError "missing proxy handler")
  let .ok () proxy := modifyObj custom (fun o => {o with kind := .proxy ⟨x, handler, true⟩}) run.state
    | throw (IO.userError "failed to install proxy")
  unless (SourceMethod.ordinary? proxy custom).isNone && (SourceMethod.checked? (Machine.call 100) custom proxy).isSome do
    throw (IO.userError "wrong proxy forwarding check")
  let .unknown (.model "unsupported Proxy internal method") _ := SourceMethod.invoke view 100 custom proxy
    | throw (IO.userError "gave the proxy its target's source")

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
