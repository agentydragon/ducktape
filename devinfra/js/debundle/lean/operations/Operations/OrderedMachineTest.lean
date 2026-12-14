module

import Operations.MachineStartup
import Operations.OrderedMachine
import Operations.Reference
import Operations.SuspendExchange
import Operations.GraphRealization
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

private def checkedLink (p : Program) (w : World) (d : Display) : IO (CheckedLink p w d) := do
  match h : link p (initialState w p.regions d) with
  | .ok linked ready => return ⟨linked, ready, h⟩
  | _ => throw (IO.userError "machine fixture failed to link")

open SuspendExchange in
private structure Delivery {p : Program} {w : World} {d : Display}
    (l : CheckedLink p w d) (entry : String) (reject : Bool) where
  cells : EntryExports.Bindings
  resolved : EntryExports.resolve entry l.linked = .ok cells
  paused : State w
  hit : startup l 256 = .ok () paused
  live : Addr
  result : Addr
  promise : Addr
  saved : waiting paused result promise reject = true
  value : Val
  answer : Val
  done : OrderedMachine.observed cells live result promise value answer
    (Machine.drainJobs 256 256 paused) = true

private def checkRun {p : Program} {w : World} {d : Display}
    (l : CheckedLink p w d) (entry : String) (reject : Bool) : IO (Delivery l entry reject) := do
  let ⟨cells, resolved⟩ ← show IO {cs // EntryExports.resolve entry l.linked = .ok cs} from do
    match h : EntryExports.resolve entry l.linked with
    | .ok cs => return ⟨cs, h⟩
    | .error why => throw (IO.userError why)
  let cell (name : String) : IO Addr := do
    let some a := cells.lookup name | throw (IO.userError s!"missing export {name}")
    return a
  let live ← cell "live"
  let result ← cell "result"
  let late ← cell "late"
  let ⟨paused, hit⟩ ← show IO {s // SuspendExchange.startup l 256 = .ok () s} from do
    match h : SuspendExchange.startup l 256 with
    | .ok () s => return ⟨s, h⟩
    | _ => throw (IO.userError "machine stopped before draining jobs")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing async promise")
  let .ok (.num 1) _ := readCell live paused | throw (IO.userError "missing pre-await write")
  let .ok (.num 40) _ := readCell late paused | throw (IO.userError "late initializer did not run")
  let [.reaction _ none (some _) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "expected exactly one pending await job with argument 2")
  let .isTrue saved := (inferInstance : Decidable
      (SuspendExchange.waiting paused result promise reject = true))
    | throw (IO.userError "the pending job does not resume the exported promise")
  let expected : Float := if reject then 38 else 49
  let answer := Val.num (expected + 1)
  let observe := fun (a id : Addr) (out : Res w Unit) =>
    OrderedMachine.observed cells a result id (.num expected) answer out
  let .isTrue success := (inferInstance : Decidable
      (observe live promise (Machine.drainJobs 256 256 paused) = true))
    | throw (IO.userError "the saved continuation did not complete the named delivery")
  let full := Machine.runProgram true w d 256 p
  unless observe live promise full do
    throw (IO.userError "the machine did not complete the named delivery")
  let .ok () final := full | throw (IO.userError "missing final state")
  let twin ← cell "twin"
  let decoy ← cell "decoy"
  let .ok (.obj other) _ := readCell decoy final | throw (IO.userError "missing decoy promise")
  unless final.jobs.isEmpty && twin != live && other != promise &&
      (final.cellAt twin).bind Binding.value == some (.num expected) &&
      (final.objAt other).bind Obj.promise == some (.fulfilled answer) do
    throw (IO.userError "expected distinct cells and promises with identical results")
  if observe twin promise full || observe live other full ||
      SuspendExchange.waiting paused result other reject then
    throw (IO.userError "matched a different cell or promise by value")

  let small := Machine.runProgram true w d 8 p
  let .fuel := small | throw (IO.userError "expected machine budget exhaustion")
  let noJobs := Machine.drainJobs 256 0 paused
  let .fuel := noJobs | throw (IO.userError "an exhausted job budget ran the continuation")
  let missing := { paused with jobs := #[] }
  if SuspendExchange.waiting missing result promise reject then
    throw (IO.userError "accepted a lost continuation")
  let lost := Machine.drainJobs 256 256 missing
  let .ok () skipped := lost | throw (IO.userError "empty drain should return normally")
  unless (skipped.objAt promise).bind Obj.promise == some (.pending []) do
    throw (IO.userError "the missing continuation settled the async promise")
  if [small, noJobs, lost].any (observe live promise) then
    throw (IO.userError "a budget stop or missing continuation counted as completion")
  return ⟨cells, resolved, paused, hit, live, result, promise, saved, .num expected, answer, success⟩

private def check (source : String) (outputDir : System.FilePath) (reject twice : Bool) (layout : String) : IO Unit := do
  let callPrefix := layout == "call"
  let exchange := callPrefix || layout == "exchange"
  let count := if callPrefix then 3 else 2
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  match initialized : GraphState.init [HostPromise.ecmascript] "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let move : MoveOperation := if callPrefix then ⟨"entry.mjs", "right.mjs", [0, 1, 3], .exact []⟩
      else if exchange then ⟨"entry.mjs", "right.mjs", [1], .exact []⟩
      else ⟨"entry.mjs", "tag.mjs", [0], .exact []⟩
    let rename : RenameOperation := ⟨"entry.mjs", "start", "renamedStart"⟩
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match log : applyKeepGoing step (graph, #[]) [.move move, .rename rename] with
    | ((next, levels), refused) =>
      unless refused.isEmpty && levels.toList == [some (.allOutcomes, [move]), none] &&
          next.startupDisplay.any (fun (_, v) => v == "renamedStart") do
        throw (IO.userError "missing all-outcomes move or final rename")
      -- Same linked input, final display and ECMAScript world as the strict
      -- CLI. MachineObservation covers only this non-suspending mode.
      let probe ← IO.ofExcept (checkLink graph.installed)
      let reference := ReferenceRun.of probe [.ecmascript] (display := next.startupDisplay)
      let .stopped (.unknown (.model reason)) _ _ := reference.ending
        | throw (IO.userError "expected an unsupported reference expression")
      let .unknown (.model stopped) _ := Machine.runProgram false world next.startupDisplay 256 graph.installed
        | throw (IO.userError "the non-suspending machine did not stop")
      unless reason == stopped && reason.contains "await" && !reference.certificate.isOk do
        throw (IO.userError "unexpected reference certificate or stop")
      have observed := HostPremises.ecmascript.satisfied_specialize ECMAScriptStartup.world
      let src ← IO.ofExcept (MachineStartup.produce [.ecmascript] graph.installed next.startupDisplay 256 observed)
      let .error "machine evaluation exhausted" := MachineStartup.produce [.ecmascript] graph.installed next.startupDisplay 8 observed
        | throw (IO.userError "expected insufficient machine fuel")
      let .error why := MachineStartup.produce [.ecmascript] graph.installed next.startupDisplay 256
          (({} : HostPremises).satisfied_specialize ECMAScriptStartup.world)
        | throw (IO.userError "accepted a world missing the ECMAScript promises")
      unless why.contains "do not establish" do
        throw (IO.userError s!"expected world admission refusal, got {why}")
      let checked := next.checked
      let mut parts : List EsmSplit.ModuleFiles.OutputPart := []
      for part in checked.parts do
        let programs ← IO.ofExcept (EsmSplit.ESTreeEmit.corePrograms ⟨part.file.name, part.modules⟩
          checked.nodes part.file.source (some part.file.name) part.renames.display)
        parts := parts ++ [{
          programs, source := part.file.source, sourceNodes := part.file.nodes,
          constructorOffsets := part.file.constructorOffsets, writtenImports := part.file.writtenImports,
          standIn := part.standIn, renames := part.renames }]
      IO.FS.withTempDir fun root => do
        let result ← EsmSplit.ModuleFiles.certifyOutput (α := Unit) parts outputDir (root / "work")
            fun printed => do
          IO.ofExcept (ConstructedOutput.checkNoWrittenImports printed.writtenImports)
          unless printed.files.size > 1 do
            throw (IO.userError "expected a physical split")
          let staged ← IO.ofExcept (MachineStartup.stage (n := 248) initialized log printed count src)
          have _both := staged.both
          let actual := GraphRealization.decode input next printed
          have decoded : actual = .ok checked.program := staged.decoded
          if twice then
            let .fuel := Machine.drainJobs 256 1 src.evaluated
              | throw (IO.userError "a single job should not finish both awaits")
            let cells ← IO.ofExcept (EntryExports.resolve graph.entry staged.target.linked.linked)
            let some progress := cells.lookup "progress" | throw (IO.userError "missing progress")
            let .ok (.num 14) _ := readCell progress staged.target.final
              | throw (IO.userError "the second resumption did not update progress")
            -- A second accepted split has the same behavior, but the first
            -- split's physical files must not certify its different owner.
            let other := { move with target := "alternate.mjs" }
            match alternate : applyKeepGoing step (graph, #[]) [.move other, .rename rename] with
            | ((different, _), failures) =>
              unless failures.isEmpty do throw (IO.userError "alternate split refused")
              let otherSrc ← IO.ofExcept (MachineStartup.produce [.ecmascript] graph.installed
                different.startupDisplay 256 observed)
              let .error "output filenames differ from the constructed modules" :=
                  MachineStartup.stage (n := 248) initialized alternate printed 2 otherSrc
                | throw (IO.userError "expected refusal of the stale physical readback")
              pure (.ok ())
          else if exchange then
            let .isTrue strength := (inferInstance : Decidable (next.layout.strength = .allOutcomes))
              | throw (IO.userError "expected all-outcomes layout")
            if callPrefix then
              let .error "unsupported source prefix" :=
                  SuspendExchange.check graph.installed next.layout.installed count 7
                | throw (IO.userError "expected refusal below the direct call budget")
            let c ← IO.ofExcept (SuspendExchange.check graph.installed next.layout.installed count 248)
            match h : graph.before.modules.find? (·.name == graph.entry) with
            | none => throw (IO.userError "missing entry module")
            | some m =>
              let run ← checkRun (c.pair.before.forWorld world next.startupDisplay) m.name reject
              have transfer := SuspendExchange.staged (n := 248) initialized log strength decoded c
                (List.mem_of_find?_eq_some h) run.resolved run.hit run.saved run.done
              match installed : actual >>= (LinkedInput.installTemplates · next.templates) with
              | .error why => throw (IO.userError why)
              | .ok candidate =>
                have same := Except.ok.inj (installed.symm.trans transfer.1)
                have _resumed : ∃ final,
                    Machine.runProgram true world next.startupDisplay 256 candidate = .ok () final := by
                  obtain ⟨_, final, _, _, _, _, resumed, _⟩ := transfer.2.2.2.2
                  rw [same]
                  exact ⟨final, resumed⟩
                pure (.ok ())
          else
            let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
              | throw (IO.userError "missing ordered links")
            let left ← checkedLink graph.installed world next.startupDisplay
            let right ← checkedLink next.layout.installed world next.startupDisplay
            let .isTrue ok := (inferInstance : Decidable
                (OrderedMachine.compatible (OrderedMachine.active left) (OrderedMachine.active right) = true))
              | throw (IO.userError "unsupported change to a machine scope")
            have transfer := OrderedMachine.staged initialized log ordered decoded left right ok 248
            match installed : actual >>= (LinkedInput.installTemplates · next.templates) with
            | .error why => throw (IO.userError why)
            | .ok candidate =>
              have same := Except.ok.inj (installed.symm.trans transfer.1)
              unless (candidate.find templateProviderName).isSome do
                throw (IO.userError "missing template provider")
              let output ← checkedLink candidate world next.startupDisplay
              have _sameRuns : Machine.runProgram true world next.startupDisplay 256 graph.installed =
                  Machine.runProgram true world next.startupDisplay 256 candidate := by
                rw [same]; exact transfer.2.2.2.1
              discard <| checkRun left "entry.mjs" reject
              discard <| checkRun output "entry.mjs" reject
              pure (.ok ())
        IO.ofExcept result

public def main (args : List String) : IO Unit := do
  let [entry, output, path, layout] := args
    | throw (IO.userError "expected entry, output, await path, layout")
  check (← IO.FS.readFile entry) output (path == "reject") (path == "twice") layout
