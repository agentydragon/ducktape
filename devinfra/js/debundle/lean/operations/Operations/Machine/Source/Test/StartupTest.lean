module

import Operations.Machine.Source.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS MachineSourceStartup

private def raw := "function () { /* linked */ return value; }"

private inductive Intervening where
  | array
  | write
  | keep
  | touch
  deriving BEq

private def fixture (step : Intervening) (raises : Bool) : Except String CallableReceiver.Plan :=
  let body := if step == .touch then "item.note = 1" else "item"
  let middle := match step with
    | .array | .write => "export const refs = [alias, reader]; " ++ (if step == .write then "alias.note = 1; " else "")
    | .keep | .touch => "export const saved = helper(alias); "
  let source := "function make(value){return " ++ raw ++ ";} function helper(item){return " ++ body ++ ";} " ++
    "export const reader = make(11); const alias = reader; " ++ middle ++
    "export const text = reader.toString(); export const copy = text;" ++
    (if raises then " throw copy;" else "")
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "factory.mjs", [0], .exact []⟩, .rename ⟨"entry.mjs", "helper", "shown"⟩]

private def exercise {p tree} (c : SourceReplayWorld.Certified p tree) (program : Program)
    (side : program = p.initial.installed ∨ program = c.candidate) (step : Intervening) (raises : Bool) : IO Unit := do
  let some origin := SourceAllocation.origin? c 0 | throw (IO.userError "missing source site")
  let some h := SourceLinkOrigin.hoist? origin program side | throw (IO.userError "missing linked factory")
  let units := unitsOf h.linked.linked
  let readId := if step == .write then 6 else 5
  let some (_, _, env) := units.find? (·.id == readId) | throw (IO.userError "missing read")
  for n in [0, 83] do
    if step == .touch && n == 0 then
      let .fuel := Machine.runUnits 17 units h.linked.ready | throw (IO.userError "writer returned too early")
      if (startup? h n 2 readId).isSome then throw (IO.userError "accepted an exhausted writer")
      continue
    let .unknown (.world "host function %Function.prototype.toString% is called") stopped :=
        Machine.runUnits (n + 17) units h.linked.ready | throw (IO.userError "missing stock refusal")
    let .ok (.obj a) _ := readVar env "reader" stopped | throw (IO.userError "missing reader")
    let .ok (.str source) _ := SourceMethod.invoke c.view (n + 9) a stopped
      | throw (IO.userError "reader lacks verified source")
    unless source.toString? == some raw do throw (IO.userError "wrong text")
    if step == .keep then
      let .ok (.obj saved) _ := readVar env "saved" stopped | throw (IO.userError "missing helper result")
      unless saved == a do throw (IO.userError "helper did not return the reader")
    if step == .write || step == .touch then
      let .ok (.num 1) _ := getProp (Machine.call 10) (.obj a) (.str "note") stopped
        | throw (IO.userError "write missed the reader")
      if (startup? h n 2 readId).isSome then throw (IO.userError "accepted a write with unchanged source")
    else
      let some r := startup? h n 2 readId | throw (IO.userError "reader did not survive the prefix")
      have _stock := r.stock
      have _source := r.source
      unless r.make.allocation.addr == a && r.pre.map LinkedUnit.id == [3, 4] && r.result == "text" do
        throw (IO.userError "wrong allocation, prefix or destination")
      let .unknown (.world "host function %Function.prototype.toString% is called") replay := r.run Machine.call
        | throw (IO.userError "changed stock outcome")
      unless (StateMatch.probe replay stopped).isSome do throw (IO.userError "changed the prefix state")
      let .ok (.num 11, .str text) after := r.make.allocation.readBoth (n + 5) stopped
        | throw (IO.userError "wrong capture")
      unless text == source && (StateMatch.probe after stopped).isSome do
        throw (IO.userError "changed reader source or state")
      let dispatch : Nat → Call World.probe := fun fuel f base args =>
        if fuel == n + 9 then LiveClosureSource.dispatch c.view fuel f base args else unknown "wrong method budget"
      let final ← match r.run dispatch with
        | .ok () done =>
          if raises || done.region != 0 then throw (IO.userError "lost suffix throw or region reset")
          pure done
        | .throw (.str thrown) done =>
          unless raises && thrown == source && done.region == 8 do throw (IO.userError "wrong throw or region")
          pure done
        | _ => throw (IO.userError "verified startup stopped")
      let .ok (.str copy) _ := readVar env "copy" final | throw (IO.userError "suffix missed the source")
      unless copy == source do throw (IO.userError "wrong copy")
      if (startup? h n 3 readId).isSome || (startup? h n 2 4).isSome || (startup? h n 2 6).isSome then
        throw (IO.userError "accepted the alias, intervening declaration or copy as a selected call")

private def runCase (step : Intervening) (raises : Bool) : IO Unit := IO.FS.withTempDir fun root => do
  let p ← IO.ofExcept (fixture step raises)
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
    let cert ← IO.ofExcept (SourceReplayWorld.check p tree)
    exercise cert p.initial.installed (.inl rfl) step raises
    exercise cert cert.candidate (.inr rfl) step raises
    return .ok ()
  IO.ofExcept verdict

public def main : IO Unit := do
  runCase .array false
  runCase .array true
  runCase .write false
  runCase .keep false
  runCase .touch false
