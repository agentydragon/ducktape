module

public import Checker.Graph
public import Checker.Graph.Realization
public import Checker.SpecComments
public import EsmSplit.CoreJS.Modules.LinkedInput
public import EsmSplit.ESTreeEmit
public import EsmSplit.ModuleFiles

open EsmSplit

@[expose] public section

namespace Debundle.Checker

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

def OutputLayout.physical (layout : OutputLayout) (absentKeys : List String) (emptyMap staticResolve : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodePhysical files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap staticResolve

def OutputLayout.decode (layout : OutputLayout) (absentKeys : List String) (emptyMap staticResolve : Bool)
    (files : ESTree.Files) : Except String CoreJS.Program :=
  CoreJS.ConstructedOutput.decodeConstructedOutput files layout.program layout.profile
    (some layout.nodes) layout.pinned layout.standIns absentKeys emptyMap staticResolve

/-- Verify the staged tree once, including the raw writer reports. Run
the caller's checks on that same decode before publishing any files. -/
def OutputLayout.stage {α : Type} (layout : OutputLayout) (out work : System.FilePath)
    (absentKeys : List String) (emptyMap staticResolve : Bool)
    (check : (tree : Readback) → (actual : Except String CoreJS.Program) →
      GraphRealization.VerifiedDecode tree (layout.physical absentKeys emptyMap staticResolve (layout.restoredFiles tree))
        layout.standIns layout.program layout.literalWriter actual → Except String α)
    (collectOffsets := false) (onSuccess : Readback → ESTree.Files → IO Unit := fun _ _ => pure ()) :
    IO (Except String α) :=
  certifyOutput layout.parts out work (collectConstructorOffsets := collectOffsets) fun tree => do
    let files := layout.restoredFiles tree
    let verified := do
      let ⟨actual, read⟩ ← GraphRealization.verifyDecode tree (layout.physical absentKeys emptyMap staticResolve files)
        layout.standIns layout.program layout.literalWriter
      check tree actual read
    if verified.isOk then onSuccess tree files
    pure verified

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
          (some file.name) part.renames.display part.staticResolve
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

/-- Full physical consumers use exactly the verified program for both
site checks and reinstallation. A stand-in cannot supply these claims. -/
def stageFull {α : Type} (input : GraphInput) (initial final : GraphState)
    (out work : System.FilePath) (verify : (tree : Readback) → (actual : Except String CoreJS.Program) →
      actual = GraphRealization.decode input final tree →
      GraphRealization.Checked input initial final tree → Except String α) : IO (Except String α) := do
  let parts ← IO.ofExcept (graphOutputParts final)
  let layout := (graphOutput input final parts).val
  layout.stage out work input.absentKeys input.emptyMap input.staticResolve fun tree actual read => do
    let .isTrue full := (inferInstance : Decidable (input.standIns = []))
      | throw "physical placement requires fully decoded modules"
    let decoded : GraphRealization.FullDecode input final tree actual := by
      simpa only [layout, graphOutput, OutputLayout.physical, GraphRealization.FullDecode,
        GraphRealization.physical, full, ↓reduceIte] using read
    let ⟨physical⟩ ← GraphRealization.checkSites input initial final tree full decoded
    verify tree actual decoded.finished physical

end Debundle.Checker

end
