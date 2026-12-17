module

import Operations.MachineSourceFactory
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def first := "function () { /* A */ return value; }"
private def second := "function () { /* B */ return value; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "function makeA(value){return " ++ first ++ ";}" ++
    "function makeB(value){return " ++ second ++ ";} function marker(){} " ++
    "export const a = makeA(7); export const b = makeA(9); export const c = makeB(7); " ++
    "export const alias = a;"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "factory.mjs", [0, 1], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

/-- Start in the actual linked prefix, in the region of the declaration.
The completed graph supplies the receiver independently of the witness. -/
private def exercise {p tree} (c : SourceReplayWorld.Certified p tree) (program : Program)
    (side : program = p.initial.installed ∨ program = c.candidate) : IO Unit := do
  let some run := CallableReceiver.run? program p.final.startupDisplay 200
    | throw (IO.userError "machine startup failed")
  let some a := run.address? "a" | throw (IO.userError "missing first reader")
  let some b := run.address? "b" | throw (IO.userError "missing repeated reader")
  let some other := run.address? "c" | throw (IO.userError "missing sibling")
  unless run.address? "alias" == some a && a != b && a != other && b != other do
    throw (IO.userError "wrong reader identities")
  let some left := SourceAllocation.origin? c 0 | throw (IO.userError "missing first origin")
  let some right := SourceAllocation.origin? c 1 | throw (IO.userError "missing second origin")
  unless left.text == first && right.text == second do throw (IO.userError "wrong raw source")
  for (site, unit, name, expected, receiver) in [(left, 3, "a", Val.num 7, a), (left, 4, "b", .num 9, b),
      (right, 5, "c", .num 7, other)] do
    let some h := SourceLinkOrigin.hoist? site program side | throw (IO.userError "missing factory")
    let some r := MachineSourceFactory.creation? h 0 unit | throw (IO.userError "missing factory call")
    have _resume := r.resume
    let alloc := r.allocation
    let start := { r.before with region := r.id + 1 }
    let arg := r.arg
    let units := unitsOf h.linked.linked
    let actual ← IO.ofExcept (MachineCallBoundary.findSegment 15 r.pre.length units h.linked.ready)
    unless actual.id == unit && actual.request.dest == name && actual.request.spare + 3 == 7 &&
        actual.request.callee == .obj h.fn && actual.request.args == [.num arg] &&
        (StateMatch.probe actual.request.state start).isSome do
      throw (IO.userError "wrong linked call, argument or budget")
    let .fuel := Machine.execStmt 16 actual.env (.decl .const actual.dest (.call actual.callee actual.args)) start
      | throw (IO.userError "declaration returned a tick early")
    let .ok () saved := Machine.runUnits 17 (units.take (r.pre.length + 1)) h.linked.ready
      | throw (IO.userError "declaration stopped")
    unless (StateMatch.probe saved {r.saved with region := 0}).isSome do
      throw (IO.userError "wrong post-initialization state")
    let .ok () done := Machine.runUnits 17 r.rest saved | throw (IO.userError "suffix stopped")
    unless (StateMatch.probe done run.evaluated).isSome do throw (IO.userError "resumed in the wrong state")
    if (MachineSourceFactory.creation? h 0 6).isSome ||
        (MachineSourceFactory.creation? h 0 (if unit == 5 then 3 else 5)).isSome then
      throw (IO.userError "accepted a copy or another factory")
    let .fuel := Machine.call 6 (.obj h.fn) .undef [.num arg] start
      | throw (IO.userError "factory returned a tick early")
    let .ok (.obj addr) made := Machine.call 7 (.obj h.fn) .undef [.num arg] start
      | throw (IO.userError "machine factory stopped")
    unless addr == receiver && addr == alloc.addr && (StateMatch.probe made alloc.state).isSome do
      throw (IO.userError "factory and exported reader disagree")
    let some ⟨_, capture, text⟩ := alloc.observe? run.state alloc.addr 0
      | throw (IO.userError "lost the live allocation")
    have _both := alloc.readBoth_ok capture text
    let .ok (value, raw) after := alloc.readBoth 0 run.state
      | throw (IO.userError "reader or source call stopped")
    unless value == expected && raw == .str site.text && (StateMatch.probe after run.state).isSome do
      throw (IO.userError "wrong capture, source or state")
    if receiver == a then
      -- Same source, different capture. Same capture, different source.
      if (alloc.observe? run.state b 0).isSome || (alloc.observe? run.state other 0).isSome then
        throw (IO.userError "substituted a different allocation")
      let some cell := alloc.env.vars.lookup site.d.param | throw (IO.userError "missing capture")
      let stale := run.state.assign cell (.num 9)
      unless (alloc.check? stale a 3).isSome && (alloc.observe? stale a 0).isNone do
        throw (IO.userError "confused source identity with capture identity")
      let .ok (.num changed, raw) _ := alloc.readBoth 0 stale | throw (IO.userError "stale call failed")
      unless changed == 9 && raw == .str first do throw (IO.userError "read a cached binding")
      if (alloc.check? {run.state with display := []} a 3).isSome then
        throw (IO.userError "accepted stale display")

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
