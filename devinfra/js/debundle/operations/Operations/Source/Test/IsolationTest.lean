module

import Operations.Source.Isolation
import EsmSplit.CoreJS.Equivalence.StateMatch
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS
open EsmSplit.Approaches.Operations.SourceEvidenceReplay

private def raw := "function fn() { /* captured */ return value; }"

private def fixture : Except String CallableReceiver.Plan :=
  let source := "const value = 7; " ++ raw ++ " export const x = fn; " ++
    "function marker() {} export const edited = marker;"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "fn.mjs", [0, 1], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

private def exercise {p tree} (view : LiveClosureSource.View p tree) (program : Program) : IO Unit := do
  let some run := CallableReceiver.run? program p.final.startupDisplay 200
    | throw (IO.userError "machine startup failed")
  let some x := run.address? "x" | throw (IO.userError "missing receiver")
  let some edited := run.address? "edited" | throw (IO.userError "missing edited receiver")
  let some obj := run.state.objAt x | throw (IO.userError "missing closure")
  let some (.closure _ closed _) := obj.code | throw (IO.userError "not a closure")
  let some slot := closed.vars.lookup "value" | throw (IO.userError "missing capture")
  let r := run.state.heap.size
  unless run.state.cells.size == r do throw (IO.userError "unaligned rows")
  let hidden : Addr := ⟨r, 0⟩
  let s := { run.state with
    heap := run.state.heap.push #[{ proto := none, props := [] }]
    cells := run.state.cells.push #[⟨some (.obj hidden), true⟩] }
  let args := [Val.obj edited, .num 1]
  let method := Val.obj functionToString
  let call := LiveClosureSource.dispatch view 1 method (.obj x) args
  let some result := privateIntrinsic? view 0 s r x args | throw (IO.userError "private row rejected")
  let .ok (.str text) after := result.val | throw (IO.userError "source read failed")
  unless text.toString? == some raw && (StateMatch.probe after s).isSome do
    throw (IO.userError "wrong source or state")

  -- Replace both rows, including the object originally stored in the cell.
  let bindings : Array CoreJS.Binding := #[⟨some (.num 42), false⟩]
  have _replace := result.property.2.2 #[] bindings
  let .ok (.str other) replaced := call (s.put r #[] bindings) | throw (IO.userError "replacement stopped")
  unless other == text && (StateMatch.probe replaced (after.put r #[] bindings)).isSome do
    throw (IO.userError "source depended on private row")

  unless canAdvance s hidden method (.obj x) args do throw (IO.userError "independent write rejected")
  let .ok () late := writeCell hidden (.num 42) after | throw (IO.userError "late write failed")
  let .ok () early := writeCell hidden (.num 42) s | throw (IO.userError "early write failed")
  let .ok (.str moved) final := call early | throw (IO.userError "early write stopped source read")
  unless moved == text && (StateMatch.probe late final).isSome do throw (IO.userError "write did not commute")

  let exposed := { s with world := { s.world with handed := s.world.handed.push hidden } }
  for bad in [s.assign slot (.obj hidden), exposed, { s with region := r }] do
    if (privateIntrinsic? view 0 bad r x args).isSome then throw (IO.userError "accepted visible row")
  if (privateIntrinsic? view 0 s 0 x args).isSome || (privateIntrinsic? view 0 s r hidden args).isSome ||
      (privateIntrinsic? view 0 s r x [.obj hidden]).isSome then
    throw (IO.userError "accepted root or private input")
  for cells in [bindings, #[⟨none, true⟩]] do
    let t := s.put r #[] cells
    unless (privateIntrinsic? view 0 t r x args).isSome && !canAdvance t hidden method (.obj x) args do
      throw (IO.userError "confused isolation with writability")

  -- The frame transports the refusal itself, including its state.
  for (addr, start, reason) in [(edited, s, "unverified ordinary callable source"),
      (x, { s with display := [] }, "stale callable display")] do
    let some refused := privateIntrinsic? view 0 start r addr args | throw (IO.userError "missing frame")
    let .unknown (.model why) t := refused.val | throw (IO.userError "expected source refusal")
    let .unknown (.model again) u :=
        LiveClosureSource.dispatch view 1 method (.obj addr) args (start.put r #[] bindings)
      | throw (IO.userError "replacement lost refusal")
    unless why == reason && again == why && (StateMatch.probe t start).isSome &&
        (StateMatch.probe u (t.put r #[] bindings)).isSome do
      throw (IO.userError "changed source refusal")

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
