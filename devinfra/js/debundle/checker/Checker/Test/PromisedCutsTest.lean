module

import Checker.Test.Fixtures.SavedStartup
import Checker.AdmittedCaptureCut
import Checker.Test.Fixtures.AlignedScalarFixture
import Checker.Common.Entry
import Checker.Installed.Readback
import Checker.Startup.Transfer
import Checker.Scalar.Startup
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior Debundle.Checker

private def original : IO GraphState := do
  let source := "const table = Object.defineProperty; const key = true; const alias = table; export const pair = [key, alias];"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  IO.ofExcept (GraphState.init [.ecmascript] "entry.mjs" input)

private def stopped (w : World) (ref : HostRef) (prog : Program) (key pub : Addr) (moved : Bool) : IO Unit := do
  let .unknown (.unansweredHostRef hit) s := Machine.runProgram w [] 128 prog | throw (IO.userError "expected unanswered read")
  let expected : Option Val := if moved then some (.bool true) else none
  unless hit == ref && s.region == 1 && s.cellAt key == some ⟨expected,false⟩ &&
      s.cellAt pub == some ⟨none,false⟩ && s.out.isEmpty && s.jobs.isEmpty && s.world.handed.isEmpty do
    throw (IO.userError "wrong stopped state")

private def sparse : IO Unit := do
  let decode (ids : List Nat) (text : String) :=
    AlignedScalarFixture.decode [("main.mjs", ids, text)]
  let table := "const table = Object.defineProperty;"
  let key := "const key = true;"
  let tail := "const tail = 3;"
  let p ← IO.ofExcept (decode [41,7,0] (table ++ key ++ tail))
  let q ← IO.ofExcept (decode [7,41,0] (key ++ table ++ tail))
  let swapped ← IO.ofExcept (checkProbePair p q)
  let ps := [HostPromise.ecmascript]
  discard <| IO.ofExcept (CommonValidator.checkFor ps swapped)
  let r ← IO.ofExcept (decode [41,0,7] (table ++ tail ++ key))
  let crossed ← IO.ofExcept (checkProbePair p r)
  let .error "conflicting schedule" := CommonValidator.checkViewFor ps crossed (AdmittedCaptureCut.leading ps) |
    throw (IO.userError "a third literal crossed a barrier")

public def main : IO Unit := do
  sparse
  let entry := "entry.mjs"
  let start ← original
  let t ← IO.ofExcept ((start.apply (.batch [⟨entry, "table.mjs", [0], .declared []⟩] [(entry, ["table.mjs"])]) []).mapError (·.reason))
  let s ← IO.ofExcept ((t.apply (.batch [⟨entry, "key.mjs", [1], .declared []⟩] [(entry, ["table.mjs", "key.mjs"])]) []).mapError (·.reason))
  let moves := [⟨entry,"alias.mjs",[2],.declared ["table.mjs"]⟩]
  let keyFirst := [(entry, ["key.mjs", "alias.mjs"])]
  let tableFirst := [(entry, ["table.mjs", "key.mjs", "alias.mjs"])]
  let plain ← IO.ofExcept ((s.inspectBatch [] moves keyFirst .checked).mapError (·.reason))
  let table ← IO.ofExcept ((s.inspectBatch [] moves tableFirst .checked).mapError (·.reason))
  let .error "conflicting schedule" := CommonValidator.check plain.pair |
    throw (IO.userError "unconditional validation should refuse")
  let .error "unsupported first capture" :=
      CommonValidator.checkViewFor [] plain.pair (AdmittedCaptureCut.leading []) |
    throw (IO.userError "accepted an unpromised read")

  for ref in [HostRef.binding "Object", .property IntrinsicName.object "defineProperty"] do
    let ⟨effective, _⟩ := HostPromise.withoutReads [ref] s.promises
    let .error "conflicting schedule" := CommonValidator.checkFor effective plain.pair |
      throw (IO.userError "used a revoked host read")
  let ⟨unrelated, _⟩ := HostPromise.withoutReads [.binding "Math"] s.promises
  discard <| IO.ofExcept (CommonValidator.checkFor unrelated plain.pair)
  let ⟨r⟩ ← IO.ofExcept (CommonValidator.checkFor s.promises plain.pair)
  have receipt : InstalledExact s.promises s.before.modules s.installed plain.candidate :=
    plain.installedExact r.before
  let ⟨hw⟩ ← IO.ofExcept (HostPromise.admitObservations
    (HostPremises.satisfied_specialize HostPremises.ecmascript ECMAScriptStartup.world) s.promises)
  let ⟨source⟩ ← IO.ofExcept (checkLinkedStartup hw (plain.pair.before.forWorld ScalarStartup.world []))
  have _normal := receipt.startup source
  have _runs := receipt.run hw
  have _checkpoint := receipt.machine.before ScalarStartup.world hw

  -- The explicit table-first schedule needs no host-specific law.
  let ⟨tableResult⟩ ← IO.ofExcept (CommonValidator.checkFor s.promises table.pair)
  have _table : InstalledExact s.promises s.before.modules s.installed table.candidate :=
    table.installedExact tableResult.before
  let bindingsOnly := ({refs := [(.binding "Object",.identity IntrinsicName.object)]} : HostPremises).specialize World.probe
  let before := unitsOf plain.pair.before.linked
  let some key := (before.find? (·.id == 1)).bind (·.env.vars.lookup "key") | throw (IO.userError "missing key")
  let some pub := (← IO.ofExcept (EntryExports.resolve entry plain.pair.before.linked)).lookup "pair" |
    throw (IO.userError "missing original export")
  for (prog,moved) in [(s.installed,false),(plain.candidate,true),(table.candidate,false)] do
    let linked ← IO.ofExcept (checkLink prog)
    let rows := unitsOf linked.linked
    unless rows.map (·.id) == (if moved then [1,0,2,3] else [0,1,2,3]) &&
        (rows.find? (·.id == 1)).bind (·.env.vars.lookup "key") == some key &&
        (← IO.ofExcept (EntryExports.resolve entry linked.linked)).lookup "pair" == some pub do
      throw (IO.userError "wrong order or redirected cell")
    stopped World.probe (.binding "Object") prog key pub moved
    stopped bindingsOnly (.property IntrinsicName.object "defineProperty") prog key pub moved
    let .ok () final := Machine.runProgram ScalarStartup.world [] 128 prog | throw (IO.userError "startup")
    let some (.obj a) := (final.cellAt pub).bind Binding.value | throw (IO.userError "uninitialized pair")
    let some arr := final.objAt a | throw (IO.userError "missing pair array")
    unless arr.props.lookup (.str "0") == some (.data (.bool true) true true true) &&
        arr.props.lookup (.str "1") == some (.data (.host Object.definePropertyHandle) true true true) do
      throw (IO.userError "different published pair")
  let initialized := fun (r : Res World.probe Unit) => match r with
    | .unknown _ state => (state.cellAt key).bind Binding.value == some (Val.bool true)
    | _ => false
  let .isFalse different := decEq (initialized (beforeJobs World.probe [] 128 s.installed))
      (initialized (beforeJobs World.probe [] 128 plain.candidate)) |
    throw (IO.userError "missing unconditional counterexample")
  have _noProbe : ¬ HostPromise.Worlds s.promises World.probe :=
    fun admitted => different (congrArg initialized (r.before World.probe admitted [] 128))
  have _impossible : ¬ Nonempty (CommonValidator.Result s.installed plain.candidate) :=
    fun ⟨cert⟩ => different (congrArg initialized (cert.checkpoint World.probe [] 128))
