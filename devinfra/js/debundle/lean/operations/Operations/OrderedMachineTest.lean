module

import Operations.OrderedMachine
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

private def checkRun {p : Program} {w : World} {d : Display}
    (l : CheckedLink p w d) (reject : Bool) : IO Unit := do
  let cells ← IO.ofExcept (EntryExports.resolve "entry.mjs" l.linked)
  let cell (name : String) : IO Addr := do
    let some a := cells.lookup name | throw (IO.userError s!"missing export {name}")
    return a
  let live ← cell "live"
  let result ← cell "result"
  let late ← cell "late"
  let .ok () paused := Machine.runUnits true 256 (unitsOf l.linked) l.ready
    | throw (IO.userError "machine stopped before draining jobs")
  let .ok (.obj promise) _ := readCell result paused | throw (IO.userError "missing async promise")
  let .ok (.num 1) _ := readCell live paused | throw (IO.userError "missing pre-await write")
  let .ok (.num 40) _ := readCell late paused | throw (IO.userError "late initializer did not run")
  let [.reaction kind none (some handler) (.num 2)] := paused.jobs.toList
    | throw (IO.userError "expected exactly one pending await job")
  let .ok (some (frames, target, rejected)) _ := Machine.continuation? handler paused
    | throw (IO.userError "missing saved machine frames")
  unless rejected == reject && kind == (if reject then .reject else .fulfill) && !frames.isEmpty &&
      target == promise && (paused.objAt promise).bind Obj.promise == some (.pending []) do
    throw (IO.userError "the pending job does not resume the exported promise")
  let expected : Float := if reject then 38 else 49
  let answer := Val.num (expected + 1)
  let observe := fun (a id : Addr) (out : Res w Unit) =>
    OrderedMachine.observed cells a result id (.num expected) answer out
  let full := Machine.runProgram true w d 256 p
  let .isTrue success := (inferInstance : Decidable (observe live promise full = true))
    | throw (IO.userError "the machine did not complete the named delivery")
  have _reads := OrderedMachine.observed_success success
  let .ok () final := full | throw (IO.userError "missing final state")
  let twin ← cell "twin"
  let decoy ← cell "decoy"
  let .ok (.obj other) _ := readCell decoy final | throw (IO.userError "missing decoy promise")
  unless final.jobs.isEmpty && twin != live && other != promise &&
      (final.cellAt twin).bind Binding.value == some (.num expected) &&
      (final.objAt other).bind Obj.promise == some (.fulfilled answer) do
    throw (IO.userError "expected distinct cells and promises with identical results")
  if observe twin promise full || observe live other full then
    throw (IO.userError "matched a different cell or promise by value")

  let small := Machine.runProgram true w d 8 p
  let .fuel := small | throw (IO.userError "expected machine budget exhaustion")
  let noJobs := Machine.drainJobs 256 0 paused
  let .fuel := noJobs | throw (IO.userError "an exhausted job budget ran the continuation")
  let lost := Machine.drainJobs 256 256 { paused with jobs := #[] }
  let .ok () skipped := lost | throw (IO.userError "empty drain should return normally")
  unless (skipped.objAt promise).bind Obj.promise == some (.pending []) do
    throw (IO.userError "the missing continuation settled the async promise")
  if [small, noJobs, lost].any (observe live promise) then
    throw (IO.userError "a budget stop or missing continuation counted as completion")

private def check (source : String) (outputDir : System.FilePath) (reject : Bool) : IO Unit := do
  let parsed ← IO.ofExcept (NativeJs.resolveSource source)
  let file ← IO.ofExcept (GraphModule.fromAST "entry.mjs" parsed.program
    (some parsed.writtenImports.toList))
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let world := HostPremises.ecmascript.specialize ECMAScriptStartup.world
  match initialized : GraphState.init [HostPromise.ecmascript] "entry.mjs" input with
  | .error why => throw (IO.userError why)
  | .ok graph =>
    let move : MoveOperation := ⟨"entry.mjs", "tag.mjs", [0], .exact []⟩
    let rename : RenameOperation := ⟨"entry.mjs", "start", "renamedStart"⟩
    let step := leveled (fun s : GraphState => s.layout.strength) (·.apply · [])
    match log : applyKeepGoing step (graph, #[]) [.move move, .rename rename] with
    | ((next, _), refused) =>
      unless refused.isEmpty && next.startupDisplay.any (fun (_, v) => v == "renamedStart") do
        throw (IO.userError "missing ordered move or final rename")
      let .isTrue ordered := (inferInstance : Decidable ((next.layout.proof matches .ordered _) = true))
        | throw (IO.userError "missing ordered links")
      let left ← checkedLink graph.installed world next.startupDisplay
      let right ← checkedLink next.layout.installed world next.startupDisplay
      let .isTrue ok := (inferInstance : Decidable
          (OrderedMachine.compatible (OrderedMachine.active left) (OrderedMachine.active right) = true))
        | throw (IO.userError "unsupported change to a machine scope")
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
          let actual := GraphRealization.decode input next printed
          let ⟨decoded⟩ ← IO.ofExcept (ConstructedOutput.checkDecodedOutput actual checked.program)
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
            checkRun left reject
            checkRun output reject
            pure (.ok ())
        IO.ofExcept result

public def main (args : List String) : IO Unit := do
  let [entry, output, path] := args | throw (IO.userError "expected entry, output, await path")
  check (← IO.FS.readFile entry) output (path == "reject")
