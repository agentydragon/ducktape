module

import Checker.Graph.Realization
import Checker.NormalExport
import Checker.PlacementIntent
import Checker.Reference
import EsmSplit.CoreJS.Modules.ConstructedOutput
import EsmSplit.CoreJS.Machine.Machine
import EsmSplit.ESTreeEmit
import EsmSplit.ModuleFiles

open Debundle.Request Debundle.Checker EsmSplit

namespace Debundle.Cli.ConstWriter

open CoreJS

private def entry := "entry.mjs"
private def writer := "main/writer.mjs"
private def move : MoveOperation := ⟨entry, writer, [1], .exact [entry]⟩

/-- Read the code of the exported function through the same cell in both runs. -/
private def savedTarget {w : World} (cell : Addr) (s : State w) : Option String := do
  let .obj address ← NormalExport.value s cell | none
  let obj ← s.objAt address
  let some (.closure (.mk _ _ _ _ [.expr (.assign lhs _)] _) _ _) := obj.code | none
  match lhs with
  | .var x => some ("var:" ++ x)
  | .frozen x => some ("frozen:" ++ x)
  | _ => none

private def refute {w : World} {ps : List HostPromise} {a b : Program}
    (hw : HostPromise.Worlds ps w) (runs : NormalExport.Completed w [] a b) :
    Except String (PLift (∀ level, ¬ Machine.Suspending.Equivalent level (HostPromise.Worlds ps) a b)) := do
  let some ⟨cell, _, _⟩ := NormalExport.sharedAddress? w a b "write" | throw "writer export moved cells"
  unless savedTarget cell runs.left == some "var:initial" && savedTarget cell runs.right == some "frozen:initial" do
    throw "expected a local assignment in the source and an import assignment in the raw closure"
  if ne : savedTarget cell runs.left ≠ savedTarget cell runs.right then
    return ⟨by
      intro level same
      have other := (same.endings.1 w hw [] runs.left).mp runs.leftEnd
      have states : runs.left = runs.right := (Res.ok.inj (other.unique runs.rightEnd)).2
      exact ne (congrArg (savedTarget cell) states)⟩
  throw "expected different stored closure targets"

private def audit (input : GraphInput) (initial : GraphState) (proposed : Program)
    (tree : ModuleFiles.Readback) : Except String Unit := do
  unless tree.writtenImports.get? writer == some ["initial"] do throw "missing imported write"
  if (ConstructedOutput.checkNoWrittenImports tree.writtenImports).isOk then throw "write gate accepted"
  let decoded := ConstructedOutput.decodeConstructedOutput tree.files proposed input.profile
    (some (GraphRealization.originals input)) (GraphRealization.pinned input) [] input.absentKeys input.emptyMap input.staticResolve
  let actual ← decoded
  if (ConstructedOutput.checkDecodedOutput decoded proposed).isOk then throw "raw readback matched"
  let assignment ← PlacementIntent.replay initial.before input.widths [move]
  let _ ← checkPlaces assignment initial.before actual
  if (PlacementIntent.check initial.before input.widths [move] actual).isOk then throw "statements matched"
  let reread ← LinkedInput.installTemplates actual initial.templates
  let original ← initial.originalLink
  let ⟨w, result⟩ := ReferenceRun.select original.link initial.promises (referenceWorld initial.promises)
  let ⟨admitted⟩ ← result
  let some runs := NormalExport.observe? w [] initial.installed reread referenceFuel |
    throw "expected normal completion in the admitted ECMAScript world"
  let ⟨_refuted⟩ ← refute admitted runs
  return ()

/-- Reconstruct the historical proposal independently of today's planner. -/
private def reproduce (path : System.FilePath) : IO Unit := do
  let parsed ← ModuleFiles.loadModule path
  let file ← IO.ofExcept (GraphModule.fromAST entry parsed.program parsed.writtenImports)
  let source := file.source
  let input ← IO.ofExcept (({} : GraphInput).push file)
  let initial ← IO.ofExcept (GraphState.init [.ecmascript] entry input)
  let [original] := initial.before.modules | throw (IO.userError "expected one input module")
  let [binding, fn] := original.body | throw (IO.userError "expected a const and its writer")
  let proposed : Program := ⟨entry, [
    ⟨entry, [⟨writer, [("write", "write")]⟩], [binding], original.exports⟩,
    ⟨writer, [⟨entry, [("initial", "initial")]⟩], [fn], [("write", "write")]⟩]⟩
  let _ ← IO.ofExcept (PlacementIntent.check initial.before input.widths [move] proposed)
  let programs ← IO.ofExcept (ESTreeEmit.corePrograms proposed initial.nodes source (some entry))
  let part : ModuleFiles.OutputPart := { programs, source, sourceNodes := initial.nodes }
  IO.FS.withTempDir fun root => do
    IO.ofExcept (← ModuleFiles.certifyOutput [part] (root / "out") (root / "work") fun tree =>
      pure (audit input initial proposed tree))
  IO.println s!"{path.fileName.getD ""} — var:initial vs frozen:initial refutes every machine strength"

end Debundle.Cli.ConstWriter

public def main (args : List String) : IO Unit := do
  let [literal, effect] := args | throw (IO.userError "expected literal.mjs and effect.mjs")
  for path in [literal, effect] do
    Debundle.Cli.ConstWriter.reproduce path
