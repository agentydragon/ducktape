module

public import Operations.Graph
public import Operations.Graph.Realization
public import Operations.SpecComments
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.ESTreeEmit
public import EsmSplit.ModuleFiles

@[expose] public section

namespace EsmSplit.Approaches.Operations

open EsmSplit.ModuleFiles

/-- The program to print and the original source data required for readback. -/
structure OutputLayout where
  profile : CoreJS.HostProfile
  program : CoreJS.Program
  parts : List OutputPart
  nodes : CoreJS.LinkedInput.OriginalUnits
  /-- Restore binding identities on the same tree that supplied the import-write reports. -/
  restoredFiles : Readback → ESTree.Files
  /-- Original paths, where location-dependent units can stay. -/
  pinned : List String
  standIns : List CoreJS.Module := []
  literalWriter : Option LiteralWriterRoute.Request := none

abbrev OutputLayout.For (state : GraphState) :=
  { layout : OutputLayout // layout.program = state.checked.program }

/-- Prepare all source parts of the checked graph before staging any files. -/
def graphOutputParts (state : GraphState)
    (parsed : Option NativeJs.ResolvedProgram := none) (comments : SpecComments.Comments := {}) :
    Except String (List OutputPart) := do
  let graph := state.checked
  let mut parts := #[]
  let mut offset := 0
  for part in graph.parts do
    let file := part.file
    let verbatim := match part.modules with
      | [m] => part.renames.isEmpty && m.imports == part.original.imports
      | _ => false
    let (programs, placed) ←
      if verbatim then pure ((∅ : ESTree.Files).insert file.name file.ast, {})
      else
        ESTreeEmit.coreProgramsPlaced ⟨file.name, part.modules⟩ graph.nodes file.source
          (some file.name) part.renames.display
    -- A comment describes the unit at its ordinal in the source file; check that this
    -- graph unit is that node before printing the comment above it.
    if comments.units.any (·.1 == file.name) then
      for (_, units) in placed.toList do
        for (id, _) in units do
          unless id ≥ offset && graph.nodes[id]? == file.nodes[id - offset]? do
            throw s!"{file.name}: unit {id} is not ordinal {id - offset} of its source"
    let leading := placed.foldl (init := {}) fun acc name units =>
      let text := SpecComments.leading comments file.name name offset units
      if text.isEmpty then acc else acc.insert name text
    offset := offset + file.nodes.size
    let output : OutputPart :=
      { programs := programs
        source := file.source
        sourceNodes := file.nodes
        constructorOffsets := file.constructorOffsets
        verbatim := verbatim
        writtenImports := file.writtenImports
        standIn := part.standIn
        renames := part.renames
        parsed := parsed
        leading }
    parts := parts.push output
  return parts.toList

/-- The decoder reads the original lowering context. On fully lowered input
these are definitionally the same files and occurrence sites as the site scan. -/
def graphOutput (input : GraphInput) (state : GraphState) (parts : List OutputPart) : OutputLayout.For state :=
  ⟨{ profile := input.profile
     program := state.checked.program
     parts
     nodes := GraphRealization.originals input
     pinned := GraphRealization.pinned input
     restoredFiles := GraphRealization.restoredFiles state
     literalWriter := literalSplit? state.parts
     standIns := if input.standIns = [] then [] else
       state.checked.parts.filterMap fun part => if part.standIn then some part.original else none }, rfl⟩

end EsmSplit.Approaches.Operations

end
