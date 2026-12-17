module

import Operations.MachineSourceRead
import Operations.SourceLinkOrigin
import Operations.SourceMethod
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open EsmSplit EsmSplit.Approaches.Operations ModuleFiles CoreJS

private def raw := "function () { /* saved */ return value; }"

private def fixture (write : Bool) : Except String CallableReceiver.Plan :=
  let source := "function make(value){return " ++ raw ++ ";} function marker(){} " ++
    "export const fresh = make(11); const alias = fresh; export const refs = [alias, fresh]; " ++
    (if write then "alias.note = 1; " else "") ++ "export const via = fresh.toString();"
  CallableReceiver.prepare [("entry.mjs", source)] "entry.mjs"
    [.move ⟨"entry.mjs", "factory.mjs", [0], .exact []⟩, .rename ⟨"entry.mjs", "marker", "shown"⟩]

private def exercise {p tree} (c : SourceReplayWorld.Certified p tree) (program : Program)
    (side : program = p.initial.installed ∨ program = c.candidate) (write : Bool) : IO Unit := do
  let some site := SourceAllocation.origin? c 0 | throw (IO.userError "missing reader origin")
  let some h := SourceLinkOrigin.hoist? site program side | throw (IO.userError "missing linked factory")
  let units := unitsOf h.linked.linked
  let i := units.findIdx (·.id == 2)
  let (id, .decl .const name (.call (.var callee) [.num arg]), env) :: rest := units.drop i
    | throw (IO.userError "missing creation")
  let .ok () prior := Machine.runUnits 100 (units.take i) h.linked.ready
    | throw (IO.userError "machine stopped before creation")
  let start := { prior with region := id + 1 }
  let some ⟨resolved⟩ := SourceLinkOrigin.resolve? h start env callee
    | throw (IO.userError "wrong linked factory")
  let some a := SourceAllocation.allocate? site start h.fn (.num arg) | throw (IO.userError "no allocation")
  have _scope := resolved.scope a
  have _factory := a.machine 0
  let count := if write then 3 else 2
  let pre := rest.take count
  let (read, .decl .const _ (.callMethod (.var receiver) (.str key) []), dest) :: _ := rest.drop count
    | throw (IO.userError "missing method call")
  unless key.toString? == some "toString" && receiver == name && name == "fresh" &&
      (pre.take 2).map LinkedUnit.id == [3, 4] do
    throw (IO.userError "wrong reader or intervening declarations")
  match initialized : initVar env name (.obj a.addr) a.state with
  | .ok () saved =>
    let .ok () actual := Machine.runUnits 100 (units.take (i + 1)) h.linked.ready
      | throw (IO.userError "machine creation stopped")
    unless (StateMatch.probe actual { saved with region := 0 }).isSome do
      throw (IO.userError "wrong creation state")
    match reached : Machine.runUnits (92 + 8) pre { saved with region := 0 } with
    | .ok () before =>
      let inside := { before with region := read + 1 }
      let check := fun scope => SourceStartupOrigin.machineCarried? a env name saved initialized
        92 pre before reached read scope 0
      let .ok (value, text) after := a.readBoth 0 inside | throw (IO.userError "reader stopped")
      let .ok source done := SourceMethod.invoke c.view 4 a.addr inside | throw (IO.userError "method stopped")
      unless value == .num 11 && text == .str raw && source == text &&
          (StateMatch.probe after inside).isSome && (StateMatch.probe done inside).isSome do
        throw (IO.userError "wrong capture, source or state")
      if write then
        let .ok (.num 1) _ := getProp (Machine.call 4) (.obj a.addr) (.str "note") inside
          | throw (IO.userError "alias write did not reach the reader")
        if (check dest).isSome then throw (IO.userError "accepted an alias write with unchanged source")
      else
        let some ⟨_, _, capture, presented⟩ := check dest | throw (IO.userError "lost a carried reader")
        have _both := a.readBoth_ok capture presented
        let some alias := dest.vars.lookup "alias" | throw (IO.userError "missing alias")
        let .ok (.obj obj) _ := readCell alias inside | throw (IO.userError "alias not initialized")
        unless obj == a.addr do throw (IO.userError "alias lost the reader")
        if (check { dest with vars := (name, alias) :: dest.vars }).isSome then
          throw (IO.userError "accepted a different binding of the same reader")
        if (SourceReadFrame.machinePreserves? World.probe 92 [alias.region] pre).isSome then
          throw (IO.userError "allowed initialization in a protected row")
    | _ => throw (IO.userError "machine stopped in the intervening prefix")
  | _ => throw (IO.userError "binding the reader failed")

private def runCase (write : Bool) : IO Unit := IO.FS.withTempDir fun root => do
  let p ← IO.ofExcept (fixture write)
  let parts ← p.final.checked.parts.mapM fun part => do
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
      p.final.nodes part.file.source (some part.file.name) part.renames.display)
    pure ({ programs, source := part.file.source, sourceNodes := part.file.nodes,
            renames := part.renames } : OutputPart)
  let verdict ← certifyOutput (α := Unit) parts (root / "out") (root / "work") fun tree => do
    let cert ← IO.ofExcept (SourceReplayWorld.check p tree)
    exercise cert p.initial.installed (.inl rfl) write
    exercise cert cert.candidate (.inr rfl) write
    return .ok ()
  IO.ofExcept verdict

public def main : IO Unit := do
  runCase false
  runCase true
