module

import Operations.Machine.FreshSource
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS
open EsmSplit.Approaches.Operations.FreshSource

private def raw := "function () { /* fresh */ return value; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "function marker() {} function wrap(fn) { return fn + ''; } " ++
    "let value = 6; value += 1; export const result = wrap(" ++ raw ++ "); export const copy = result;"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "factory.mjs", [1], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

private def exercise {p tree} (c : SourceReplayWorld.Certified p tree) (program : Program)
    (side : program = p.initial.installed ∨ program = c.candidate) : IO Unit := do
  if (machineEntry? c program side 0 5).isSome then throw (IO.userError "accepted a plain copy as a call")
  for n in [0, 79] do
    let some e := machineEntry? c program side n 4 | throw (IO.userError "missing wrapper entry")
    have _stock := e.stock
    let some checked := independent? e | throw (IO.userError "missing ordinary conversion")
    have _continuation := checked.property.resumed
    let actual ← IO.ofExcept (MachineCallBoundary.findSegment (n + 19) e.pre.length
      (unitsOf e.linked.linked) e.linked.ready)
    let req := actual.request
    unless req.spare + 3 == n + 11 && req.callee == .obj e.fn && req.args == [.obj e.addr] &&
        (StateMatch.probe req.state e.allocated).isSome && (e.start.objAt e.addr).isNone do
      throw (IO.userError "wrong allocation, budget or call state")
    let .ok (.num 7) t := Machine.call 20 (.obj e.addr) .undef [] e.state
      | throw (IO.userError "fresh closure missed the prefix write")
    unless (StateMatch.probe t e.state).isSome do throw (IO.userError "reader changed state")
    let .unknown (.world "host function %Function.prototype.toString% is called") stopped :=
        Machine.runUnits (n + 21) (unitsOf e.linked.linked) e.linked.ready
      | throw (IO.userError "expected stock refusal")
    let .unknown (.world "host function %Function.prototype.toString% is called") same :=
        e.resume (Machine.call (n + 3)) | throw (IO.userError "lost stock refusal")
    unless (StateMatch.probe stopped same).isSome do throw (IO.userError "changed stock state")
    let .ok (.str text) after := e.machineConversion (n + 2) | throw (IO.userError "missing source")
    unless text.toString? == some raw && checked.val == raw && (StateMatch.probe after e.state).isSome do
      throw (IO.userError "changed source or entry state")
    let .ok () done := e.resume (LiveClosureSource.dispatch c.view (n + 3))
      | throw (IO.userError "source-aware suffix failed")
    let .ok (.str copy) _ := readVar e.caller "copy" done | throw (IO.userError "missing copy")
    unless copy == text && done.region == 0 do throw (IO.userError "lost the result or caller region")
    let some cell := e.env.vars.lookup e.x | throw (IO.userError "missing parameter")
    let recheck := binding? p e.allocated e.addr e.env e.x
    let .ok () changed := modifyObj e.addr (fun obj => {obj with code := none}) e.state
      | throw (IO.userError "failed to change the closure")
    for bad in [changed, e.state.assign cell (.obj e.fn), { e.state with display := [] }] do
      if (recheck bad).isSome then throw (IO.userError "accepted stale entry evidence")

public def main : IO Unit := IO.FS.withTempDir fun root => do
  let p ← IO.ofExcept fixture
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
    let cert ← IO.ofExcept (SourceReplayWorld.check p tree)
    exercise cert p.initial.installed (.inl rfl)
    exercise cert cert.candidate (.inr rfl)
    return .ok ()
  IO.ofExcept verdict
