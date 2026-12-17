module

import Operations.SharedPresentation
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open CoreJS CoreJS.LinkedBehavior EsmSplit EsmSplit.Approaches.Operations ModuleFiles SharedPresentation

private inductive Exit where
  | drained | raised | pending | diagnostic
  deriving BEq

private abbrev host : World where
  σ := List String
  init := []
  step := fun _ _ _ s => (.unknown "unexpected primitive", s)
  hostRef := fun
    | .binding "queueMicrotask", s => some (.identity "queueMicrotask", s)
    | _, _ => none
  talk := fun
    | .host "queueMicrotask" (.prim .undef) [job] false, [] => (.enqueueMicrotask job, ["scheduled"])
    | .value (.prim .undef), ["scheduled"] => (.done (.prim .undef), ["accepted"])
    | _, s => (.unknown "unexpected job request", s)

private def plan (exit : Exit) : Except String CallableReceiver.Plan :=
  let body := match exit with
    | .drained => "queueMicrotask(replace);"
    | .raised => "replace(); throw 'after write';"
    | .pending => "replace(); queueMicrotask(replace); throw 'pending';"
    | .diagnostic => "replace(); const bad = bad;"
  let text := "const seed = 7; function read() { /* 🌱 seed */ return seed; } " ++
    "export function other() { return 7; } export let current = other; " ++
    "export { current as alias, read as reader }; function replace() { current = read; } " ++
    "function start() { " ++ body ++ " } export const result = start(); export const done = true;"
  CallableReceiver.prepare [("entry.mjs", text)] "entry.mjs" [
    .move ⟨"entry.mjs", "reader.mjs", [0, 1], .exact []⟩,
    .rename ⟨"reader.mjs", "seed", "initial"⟩, .rename ⟨"reader.mjs", "read", "fetchValue"⟩]

private def address (s : State host) (cell : Addr) : IO Addr := do
  let some ⟨some (.obj addr), _⟩ := s.cellAt cell | throw (IO.userError "missing live function")
  return addr

private def exercise {p tree} (c : SharedPresentation.Checked p tree 1) (exit : Exit) : IO Unit := do
  let d := p.final.startupDisplay
  let fuel := 160
  let ⟨transfer⟩ ← IO.ofExcept (c.checkpoint fuel)
  have _before := transfer host d
  let some cells := exports host p.initial.installed | throw (IO.userError "missing exports")
  let some cell := cells.lookup "current" | throw (IO.userError "missing current")
  let some peer := cells.lookup "other" | throw (IO.userError "missing peer")
  let some reader := cells.lookup "reader" | throw (IO.userError "missing reader")
  let some done := cells.lookup "done" | throw (IO.userError "missing suffix marker")
  unless cells.lookup "alias" == some cell && cell != reader do throw (IO.userError "wrong alias")
  let inspected := inspectMachine c host fuel "alias"
  -- A write alone is insufficient. Check the stop and the retained
  -- state independently of the reason returned by the client.
  for program in [p.initial.installed, p.final.layout.installed] do
    match exit, beforeJobs host d fuel program with
    | .drained, .ok () s =>
      unless !s.jobs.isEmpty && s.world.state == ["accepted"] &&
          (← address s cell) == (← address s peer) && (← address s cell) != (← address s reader) do
        throw (IO.userError "the queued write happened before the drain")
    | .raised, .throw (.str "after write") s =>
      unless s.jobs.isEmpty && (← address s cell) == (← address s reader) do
        throw (IO.userError "throw did not retain the new receiver")
    | .pending, .throw (.str "pending") s =>
      unless !s.jobs.isEmpty && (← address s cell) == (← address s reader) do
        throw (IO.userError "missing pending job or write")
    | .diagnostic, .throw (.error .reference _) s =>
      unless (← address s cell) == (← address s reader) do
        throw (IO.userError "diagnostic lost the write")
    | _, _ => throw (IO.userError "unexpected machine checkpoint")
  if exit == .pending then
    unless inspected matches .error "pending jobs at synchronous exit" do
      throw (IO.userError "accepted an undrained throw")
    return
  if exit == .diagnostic then
    unless inspected matches .error "opaque engine error" do
      throw (IO.userError "accepted an engine diagnostic")
    return
  let r ← IO.ofExcept inspected
  have _both := r.reflection
  match exit, r.ending with
  | .drained, .ok () | .raised, .error ⟨.str "after write", _⟩ => pure ()
  | _, _ => throw (IO.userError "wrong client ending")
  let marker := if exit == .drained then some (Val.bool true) else none
  unless r.cell == cell && r.addr == (← address r.state reader) && r.state.jobs.isEmpty &&
      r.state.cellAt done == some ⟨marker, false⟩ do
    throw (IO.userError "wrong live alias or suffix")
  let .ok (.str label, .str text) _ := c.source.reflect 0 r.cell r.state
    | throw (IO.userError "missing post-startup reflection")
  unless label.toString? == some "fetchValue" &&
      text.toString? == some "function fetchValue() { /* 🌱 seed */ return initial; }" do
    throw (IO.userError "stale physical presentation")
  unless inspectMachine c host fuel "other" matches .error "wrong callable origin" do
    throw (IO.userError "accepted a sibling with the same return value")
  unless inspectMachine c host 0 "alias" matches .error "startup did not complete or throw" do
    throw (IO.userError "accepted matching exhaustion")
  for program in [p.initial.installed, p.final.layout.installed] do
    let final ← match exit, Machine.runProgram host d fuel program with
      | .drained, .ok () s | .raised, .throw (.str "after write") s => pure s
      | _, _ => throw (IO.userError "wrong program ending")
    unless (StateMatch.state final r.state).isSome do
      throw (IO.userError "client state differs from stock startup")

private def stage (exit : Exit) : IO Unit := do
  let p ← IO.ofExcept (plan exit)
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  IO.FS.withTempDir fun root => do
    let result ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
      let c ← IO.ofExcept (SharedPresentation.check p tree 1)
      exercise c exit
      pure (.ok ())
    IO.ofExcept result

public def main : IO Unit := do
  for exit in [Exit.drained, .raised, .pending, .diagnostic] do stage exit
