module

public import Operations.Graph.Realization
public import Operations.Graph.Trace
import EsmSplit.ESTreeEmit
public import EsmSplit.ModuleFiles

public section

namespace EsmSplit.Approaches.Operations

open CoreJS

/-- Exercise the printer even for unchanged modules which the CLI can copy verbatim. -/
def reprintParts (state : GraphState) : IO (List ModuleFiles.OutputPart) := do
  let graph := state.checked
  let mut parts := #[]
  for part in graph.parts do
    let file := part.file
    let programs ← IO.ofExcept (ESTreeEmit.corePrograms ⟨file.name, part.modules⟩
      graph.nodes file.source (some file.name) part.renames.display)
    let output : ModuleFiles.OutputPart := {
      programs
      source := file.source
      sourceNodes := file.nodes
      constructorOffsets := file.constructorOffsets
      writtenImports := file.writtenImports
      standIn := part.standIn
      renames := part.renames
    }
    parts := parts.push output
  return parts.toList

structure StagedGraphReadback (state : GraphState) where
  actual : Except String Program
  decoded : actual = .ok state.checked.program
  installed : reinstall actual state.templates = .ok state.layout.installed

/-- These fixtures require fully lowered files and no writes through imports. -/
def stagedReadback (input : GraphInput) (state : GraphState) (tree : ModuleFiles.Readback) :
    IO (StagedGraphReadback state) := do
  let ⟨actual, read⟩ ← IO.ofExcept (GraphRealization.verifyDecode tree
    (GraphRealization.physical input state tree) [] state.checked.program none)
  let ⟨installed⟩ ← IO.ofExcept (state.checkInstallation actual)
  return ⟨actual, read.decoded, installed⟩

end EsmSplit.Approaches.Operations

end
