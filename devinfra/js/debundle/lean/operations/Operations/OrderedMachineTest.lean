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
  match Machine.runProgram true w d 256 p with
  | .ok () final =>
    let .ok (.num value) _ := readCell live final | throw (IO.userError "missing live cell")
    let .ok (.obj addr) _ := readCell result final | throw (IO.userError "missing result")
    unless value == expected && addr == promise && final.jobs.isEmpty &&
        (final.objAt promise).bind Obj.promise == some (.fulfilled (.num (expected + 1))) do
      throw (IO.userError s!"wrong resumed result at live={value}")
  | .unknown why _ => throw (IO.userError s!"machine stopped: {why}")
  | _ => throw (IO.userError "incomplete machine run")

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
