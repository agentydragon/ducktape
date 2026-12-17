module

import Operations.Graph
import Operations.RegExpReaderAudit
import Operations.StartupTransfer
import Operations.MachineRegExp
import Operations.MachineExchange
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

public def main : IO Unit := do
  let source := "var box = {read: () => item}; var aux = new RegExp('x'); var item = /tag/; export {box, aux, item};"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let entry ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program)
  let input ← IO.ofExcept (({} : GraphInput).push entry)
  let graph ← IO.ofExcept (GraphState.init [.ecmascript] entry.name input)
  let request : MoveOperation :=
    { source := entry.name, target := "item.mjs", units := [2], importOrder := .exact [] }
  let moved ← IO.ofExcept ((graph.apply (.move request) []).mapError (·.reason))
  let original ← IO.ofExcept moved.originalLink
  let saved ← IO.ofExcept moved.layout.link
  let layout : CheckedSchedule moved.promises moved.installed moved.layout.installed :=
    ⟨⟨original.link, saved⟩, moved.layout.proof⟩
  let work := MachineFamily.prepare layout.pair (OrderedMachine.scheduleRows layout.pair)
  let us := work.rows.before.units
  let vs := work.rows.after.units
  let script := ExactProjectedSwap.scriptFor us vs
  let [box,ctor,lit] := work.left | throw (IO.userError "expected three active rows")
  unless script == some [1,0] && (MachineExchange.checkOrdered [lit,box,ctor] work.right).isOk do
    throw (IO.userError "unexpected reader exchange")
  let s := original.link.ready
  let ps := moved.promises
  unless (StableRead.check ps s us vs script).isOk do
    throw (IO.userError "the projected checker refused the installed direct reader")
  unless (MachineRegExp.compare? ps s work.left work.right).isSome do
    throw (IO.userError "lost the conditional machine placement")
  let w := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) ps)
  let plan := Thunk.mk fun _ => script
  let check := fun promises start => MachineRegExp.directReader? promises start work.left work.right plan
  let some ⟨swap⟩ := check ps s | throw (IO.userError "lost the direct reader swap")
  have _machine := swap.machine w hw
  have _audit := swap.directRuns w hw
  let ⟨filtered, _⟩ := HostPromise.withoutReads [.binding "RegExp"] ps
  if (check filtered s).isSome then throw (IO.userError "accepted an overwritten constructor")
  let .error refusal := StableRead.check filtered s us vs script
    | throw (IO.userError "projected retry recovered an overwritten constructor")
  unless refusal.units == [ctor.id, lit.id] do
    throw (IO.userError "stale reader failed outside the constructor exchange")
  let ⟨kept, _⟩ := HostPromise.withoutReads [.binding "Object"] ps
  let .ok (.projected _) := StableRead.check kept s us vs script
    | throw (IO.userError "unrelated write prevented the projected reader exchange")
  let some dest := ctor.env.vars.lookup "aux" | throw (IO.userError "missing constructor destination")
  let cells := s.cells.modify dest.region (·.modify dest.index fun b => {b with mutable := false})
  if (check ps {s with cells}).isSome then throw (IO.userError "accepted a read-only constructor destination")
  if (MachineRegExp.directReader? ps s work.left work.right (Thunk.mk fun _ => some [0,1])).isSome then
    throw (IO.userError "accepted a different permutation")
  let ready := linkState w [] s
  for rows in [us,vs] do
    for n in [:15] do
      match Machine.runUnits n rows ready with
      | .fuel => unless n < 14 do throw (IO.userError "reader exhausted at 14 ticks")
      | .ok () _ => unless n == 14 do throw (IO.userError "reader finished before 14 ticks")
      | _ => throw (IO.userError "unexpected machine result")
      match runUnits n rows ready with
      | .fuel => unless n < 4 do throw (IO.userError "reader exhausted at depth 4")
      | .ok () _ => unless n ≥ 4 do throw (IO.userError "reader finished before depth 4")
      | _ => throw (IO.userError "unexpected evaluator result")
