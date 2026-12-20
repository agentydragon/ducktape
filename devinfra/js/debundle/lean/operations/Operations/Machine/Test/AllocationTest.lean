module

import Operations.Machine.Source.Factory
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

private def callFactory {p tree} {c : SourceReplayWorld.Certified p tree}
    {origin : SourceAllocation.Origin c} {program : Program} (h : SourceLinkOrigin.Hoist origin program)
    (s : State World.probe) (arg : Val) : IO (SourceAllocation.Allocation origin s h.fn arg) := do
  let some ⟨resolved⟩ := SourceLinkOrigin.resolve? h s h.scope origin.d.factory.name
    | throw (IO.userError "factory changed after startup")
  let some a := SourceAllocation.allocate? origin s h.fn arg | throw (IO.userError "missing allocation")
  have _closed := resolved.scope a
  let .ok (.obj addr) t := Machine.call 7 (.obj h.fn) .undef [arg] s
    | throw (IO.userError "factory stopped")
  unless addr == a.addr && addr.region == s.region && (StateMatch.probe t a.state).isSome do
    throw (IO.userError "wrong allocation or successor state")
  return a

/-- After startup all three calls allocate in the same region. Distinguish
each reader by its live address, captured cell and authenticated source. -/
private def repeated {p tree} {c : SourceReplayWorld.Certified p tree} {program : Program}
    (left right : SourceAllocation.Origin c) (side : program = p.initial.installed ∨ program = c.candidate)
    (s : State World.probe) : IO Unit := do
  let some f := SourceLinkOrigin.hoist? left program side | throw (IO.userError "missing first factory")
  let some g := SourceLinkOrigin.hoist? right program side | throw (IO.userError "missing second factory")
  let a ← callFactory f s (.num 7)
  let b ← callFactory f a.state (.num 9)
  let other ← callFactory g b.state (.num 7)
  let live := other.state
  let some x := a.env.vars.lookup left.d.param | throw (IO.userError "missing first capture")
  let some y := b.env.vars.lookup left.d.param | throw (IO.userError "missing second capture")
  unless a.addr != b.addr && a.addr != other.addr && b.addr != other.addr && x != y do
    throw (IO.userError "reused reader or capture")
  unless (a.observe? live a.addr 0).isSome && (b.observe? live b.addr 0).isSome &&
      (other.observe? live other.addr 0).isSome do throw (IO.userError "lost allocation evidence")
  for (read, value, text) in [(a.readBoth 0, Val.num 7, first), (b.readBoth 0, .num 9, first),
      (other.readBoth 0, .num 7, second)] do
    let .ok (got, raw) after := read live | throw (IO.userError "reader or source call stopped")
    unless got == value && raw == .str text && (StateMatch.probe live after).isSome do
      throw (IO.userError "wrong capture, source or state")
  if (a.observe? live b.addr 0).isSome || (a.check? {live with display := []} a.addr 3).isSome then
    throw (IO.userError "accepted another allocation or a stale display")
  -- Changing just the source key still names an approved slice. A direct
  -- lookup finds it, but the allocation must reject the modified closure.
  let some obj := live.objAt a.addr | throw (IO.userError "missing reader")
  let some (.closure (.mk name kind self params body _) closed fields) := obj.code
    | throw (IO.userError "missing closure")
  let swapped := Func.mk name kind self params body (some right.d.key)
  let .ok () forged := modifyObj a.addr (fun o =>
      { o with code := some (.closure swapped closed fields) }) live | throw (IO.userError "swap failed")
  let .ok (.str wrong) after :=
      LiveClosureSource.dispatch c.view 4 (.obj functionToString) (.obj a.addr) [] forged
    | throw (IO.userError "sibling key was not verified")
  unless wrong == .text second && (StateMatch.probe forged after).isSome &&
      (a.check? forged a.addr 3).isNone do throw (IO.userError "accepted swapped valid key")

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
  repeated left right side run.state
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
