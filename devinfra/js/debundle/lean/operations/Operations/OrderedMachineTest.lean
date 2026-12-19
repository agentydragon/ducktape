module

import Operations.MachineStartup
import Operations.OrderedMachine
import Operations.Reference
import Operations.StagedLayout
import Operations.SuspendExchange
import Operations.GraphRealization
import EsmSplit.CoreJS.ConstructedOutput
import EsmSplit.CoreJS.Runtime.ECMAScript.Startup
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles
import NativeJs.Input

open CoreJS CoreJS.LinkedBehavior EsmSplit.Approaches.Operations

open SuspendExchange in
private structure Delivery {ps p w d} (run : MachineStartup.Evidence ps p w d 256)
    (entry : String) (reject : Bool) where
  cells : EntryExports.Bindings
  resolved : EntryExports.resolve entry run.linked.linked = .ok cells
  live : Addr
  result : Addr
  promise : Addr
  saved : waiting run.evaluated result promise reject = true
  value : Val
  answer : Val
  done : OrderedMachine.observed cells live result promise value answer (.ok () run.final) = true

private def checkRun {ps p w d} (run : MachineStartup.Evidence ps p w d 256)
    (entry : String) (reject : Bool) : IO (Delivery run entry reject) := do
  let ⟨cells, resolved⟩ ← show IO {cs // EntryExports.resolve entry run.linked.linked = .ok cs} from do
    match h : EntryExports.resolve entry run.linked.linked with
    | .ok cs => return ⟨cs, h⟩
    | .error why => throw (IO.userError why)
  let cell (name : String) : IO Addr := do
    let some a := cells.lookup name | throw (IO.userError s!"missing export {name}")
    return a
  let live ← cell "live"
  let result ← cell "result"
  let late ← cell "late"
  let paused := run.evaluated
  let final := run.final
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
  let full : Res w Unit := .ok () final
  let .isTrue success := (inferInstance : Decidable (observe live promise full = true))
    | throw (IO.userError "the saved continuation did not complete the named delivery")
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

  let small := Machine.runProgram w d 8 p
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
  return ⟨cells, resolved, live, result, promise, saved, .num expected, answer, success⟩

private def check (source : String) (outputDir : System.FilePath) (reject twice : Bool) (layout : String) : IO Unit := do
  let callPrefix := layout == "call"
  let liveAlias := layout == "live-alias"
  let alias := layout == "alias" || liveAlias
  let exchange := alias || callPrefix || layout == "exchange"
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  match initialized : GraphState.init [HostPromise.ecmascript] "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let move : MoveOperation := if callPrefix then ⟨"entry.mjs", "right.mjs", [0, 1, 3], .exact []⟩
      else if alias then ⟨"entry.mjs", "right.mjs", [0, 1, 2, 3, 4, 6], .exact []⟩
      else if exchange then ⟨"entry.mjs", "right.mjs", [1], .exact []⟩
      else ⟨"entry.mjs", "tag.mjs", [0, 1], .exact []⟩
    let rename : RenameOperation := ⟨if alias then move.target else "entry.mjs", "start", "renamedStart"⟩
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match log : applyKeepGoing step (graph, #[]) [.move move, .rename rename] with
    | ((next, levels), refused) =>
      unless refused.isEmpty && levels.toList == [some (.allOutcomes, [move]), none] &&
          next.startupDisplay.any (fun (_, v) => v == "renamedStart") do
        throw (IO.userError "missing all-outcomes move or final rename")
      let probe ← IO.ofExcept (checkLink graph.installed)
      let reference := ReferenceRun.of probe [.ecmascript] (display := next.startupDisplay)
      discard <| IO.ofExcept reference.certificate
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
          let staged ← IO.ofExcept (MachineStartup.stage (n := 248) initialized log printed src)
          have _both := staged.both
          let actual := GraphRealization.decode input next printed
          have decoded : actual = .ok checked.program := staged.decoded
          if layout == "exchange" then
            let .isTrue present := decEq staged.family.isSome true
              | throw (IO.userError "exchange lost its all-budget machine family")
            have _all := staged.exactRuns present staged.installed world src.admitted
          if twice then
            let .fuel := Machine.drainJobs 256 1 src.evaluated
              | throw (IO.userError "a single job should not finish both awaits")
            let cells ← IO.ofExcept (EntryExports.resolve graph.entry staged.target.linked.linked)
            let some finished := cells.lookup "finished" | throw (IO.userError "missing async result")
            let .ok (.obj promise) _ := readCell finished src.evaluated
              | throw (IO.userError "missing result promise before the first resumption")
            unless SuspendExchange.waiting src.evaluated finished promise false do
              throw (IO.userError "first await did not save the activation of the exported promise")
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
                  MachineStartup.stage (n := 248) initialized alternate printed otherSrc
                | throw (IO.userError "expected refusal of the stale physical readback")
              pure (.ok ())
          else
            if callPrefix then
              let .error "unsupported source prefix" :=
                  SuspendExchange.checkPrefix probe.ready 7
                    ((OrderedMachine.active src.linked).take 3)
                    ((OrderedMachine.active staged.target.linked).take 3)
                | throw (IO.userError "expected refusal below the direct call budget")
            match h : graph.before.modules.find? (·.name == graph.entry) with
            | none => throw (IO.userError "missing entry module")
            | some m =>
              let run ← checkRun src m.name reject
              if liveAlias then
                -- A successful var write supplies the alias source at every reached cut.
                let .behavioral _ _ (.machine _) := next.layout.proof
                  | throw (IO.userError "missing all-budget proof after the seed write")
              else if alias then
                -- The async call precedes the swap. The saved script needs the state
                -- reached with this activation pending, even at the full startup budget.
                let .behavioral _ _ (.script work saved) := next.layout.proof
                  | throw (IO.userError "expected a saved exchange script")
                if staged.family.isSome then
                  throw (IO.userError "suspended alias script supplied more than the bounded checkpoint")
                have _bounded := staged.beforeDrain
                let some plan := saved.materialize | throw (IO.userError "missing saved positions")
                unless work.count == 4 && work.suffix.get.isOk do
                  throw (IO.userError "expected the checked suffix after the displaced alias")
                let us := OrderedMachine.active src.linked
                let vs := OrderedMachine.active staged.target.linked
                let .error "unsupported source prefix" :=
                    SuspendExchange.checkPrefix probe.ready 248 (us.take 4) (vs.take 4) (some plan)
                  | throw (IO.userError "expected the static prefix to refuse the suspended call")
              if alias then
                let us := OrderedMachine.active src.linked
                let vs := OrderedMachine.active staged.target.linked
                let [start, seed, spare, late] := us.take 4
                  | throw (IO.userError "missing alias prefix")
                unless vs.map (·.id) == ([start, seed, late, spare] ++ us.drop 4).map (·.id) do
                  throw (IO.userError "missing alias exchange after suspension")
                let .ok () reached := Machine.runUnits 256 [start, seed] src.linked.ready
                  | throw (IO.userError "failed to reach the alias exchange")
                unless SuspendExchange.waiting reached run.result run.promise reject do
                  throw (IO.userError "expected the exported activation before the alias exchange")
              have transfer := SuspendExchange.staged initialized log staged.strength decoded
                src.linked staged.target.linked staged.beforeDrain
                (List.mem_of_find?_eq_some h) run.resolved src.units run.saved (by rw [src.drained]; exact run.done)
              match installed : reinstall actual next.templates with
              | .error why => throw (IO.userError why)
              | .ok candidate =>
                have same := Except.ok.inj (installed.symm.trans transfer.1)
                have _resumed : ∃ final,
                    Machine.runProgram world next.startupDisplay 256 candidate = .ok () final := by
                  obtain ⟨_, final, _, _, _, _, resumed, _⟩ := transfer.2.2.2
                  rw [same]
                  exact ⟨final, resumed⟩
                unless exchange do
                  unless (candidate.find templateProviderName).isSome do
                    throw (IO.userError "missing template provider")
                  let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
                    | throw (IO.userError "missing ordered links")
                  let startEnv := fun (us : List LinkedUnit) =>
                    (us.find? fun u => u.stmt matches .decl .const "result" (.call ..)).map (·.env)
                  let some before := startEnv (OrderedMachine.active src.linked)
                    | throw (IO.userError "missing the source activation")
                  let some after := startEnv (OrderedMachine.active staged.target.linked)
                    | throw (IO.userError "missing the target activation")
                  if before == after then throw (IO.userError "unchanged activation scope")
                  have _scopes := OrderedMachine.stagedEvidence initialized log ordered decoded
                    src.linked staged.target.linked (staged.ordered ordered).1
                  have _exports := (staged.exactLayout (staged.ordered ordered).2 installed).sameExports
                  have _sameRuns (n : Nat) :
                      Machine.runProgram world next.startupDisplay n graph.installed =
                      Machine.runProgram world next.startupDisplay n candidate :=
                    staged.exactRuns (staged.ordered ordered).2 installed world src.admitted next.startupDisplay n
                  -- Run the reinstalled program independently of the transferred state.
                  let output ← IO.ofExcept (MachineStartup.produce [.ecmascript] candidate next.startupDisplay 256 observed)
                  discard <| checkRun output "entry.mjs" reject
                pure (.ok ())
        IO.ofExcept result

public def main (args : List String) : IO Unit := do
  let [entry, output, path, layout] := args
    | throw (IO.userError "expected entry, output, await path, layout")
  check (← IO.FS.readFile entry) output (path == "reject") (path == "twice") layout
