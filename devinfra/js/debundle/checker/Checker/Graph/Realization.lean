module

public import Checker.Graph
public import EsmSplit.CoreJS.Modules.ConstructedOutput
public import EsmSplit.ESTreeEmit
public import EsmSplit.ModuleFiles

public section

open Debundle.Request EsmSplit

namespace Debundle.Checker.GraphRealization

open CoreJS ModuleFiles

/-- Restore the display table of the final owner, including imports from
other generated modules in its source scope. The caller cannot supply a name map. -/
def restore (final : GraphState) (owner : String) (physical : ESTree.Program) : ESTree.Program :=
  match final.checked.parts.find? (·.modules.any (·.name == owner)) with
  | none => physical
  | some part =>
    restoreProgram part.renames.restore
      (fun name => name != part.file.name && part.modules.any (·.name == name)) owner physical

def restoredFiles (final : GraphState) (tree : Readback) : ESTree.Files :=
  tree.files.foldl (init := {}) fun files name program =>
    files.insert name (restore final name program)

/-- Restoration is not injective: both the old name and its replacement
can restore to the original. Check the requested spelling independently,
using the original source scope even after multiple moves. -/
def displayed (final : GraphState) (original : GraphUnitSource) : ESTree.ModuleItem :=
  match final.checked.parts.find? (·.file.name == original.module) with
  | none => original.node.item
  | some part => ESTreeEmit.displayItem part.renames.display original.node.item

/-- Use the original paths, nodes and deployment switches, including
non-executable gaps. This checker requires actual files for all modules. -/
def originals (input : GraphInput) : LinkedInput.OriginalUnits :=
  { nodes := input.files.flatMap fun (file, _, _) => file.nodes
    paths := input.files.flatMap fun (file, _, _) => file.nodes.map fun _ => file.name }

def pinned (input : GraphInput) : List String := input.files.toList.map fun (file, _, _) => file.name

@[expose]
def physical (input : GraphInput) (final : GraphState) (tree : Readback) : Except String Program :=
  ConstructedOutput.decodePhysical (restoredFiles final tree) final.checked.program
    input.profile (some (originals input)) (pinned input) []
    input.absentKeys input.emptyMap input.staticResolve

@[expose]
def decode (input : GraphInput) (final : GraphState) (tree : Readback) : Except String Program :=
  ConstructedOutput.decodeConstructedOutput (restoredFiles final tree) final.checked.program
    input.profile (some (originals input)) (pinned input) []
    input.absentKeys input.emptyMap input.staticResolve

/-- A body rank counts only executable statements. The slot indexes the
physical declaration units, including import and export metadata. -/
structure Site where
  source : String
  ordinal : FileUnitOrdinal
  slot : Nat
  deriving Repr

/-- A recovered coordinate has witnesses on both sides of name restoration. -/
def Located (initial final : GraphState) (owner : String) (physical logical : Array ESTree.TopLevel)
    (slots : Array Nat) (id rank : Nat) (site : Site) : Prop :=
  initial.locateUnit (.ofNat id) = some (site.source, site.ordinal) ∧
  final.locateUnit (.ofNat id) = some (site.source, site.ordinal) ∧
  slots[rank]? = some site.slot ∧
  ∃ original shown restored,
    initial.locateUnitSource (.ofNat id) = .ok original ∧
    original.module = site.source ∧ original.ordinal = site.ordinal ∧
    physical[site.slot]? = some shown ∧ logical[site.slot]? = some restored ∧
    LinkedInput.sameSiteSyntax (displayed final original) shown.item site.source owner (initial.parts.any (·.staticResolve)) = true ∧
    LinkedInput.sameSiteSyntax original.node.item restored.item site.source owner (initial.parts.any (·.staticResolve)) = true

def locate (initial final : GraphState) (owner : String) (physical logical : Array ESTree.TopLevel)
    (slots : Array Nat) (id rank : Nat) :
    Except String { site : Site // Located initial final owner physical logical slots id rank site } := do
  match origin : initial.locateUnitSource (.ofNat id) with
  | .error why => throw why
  | .ok original =>
    let coordinate := some (original.module, original.ordinal)
    let .isTrue start := (inferInstance : Decidable (initial.locateUnit (.ofNat id) = coordinate)) |
      throw s!"unit {id}: inconsistent source coordinate"
    let .isTrue kept := (inferInstance : Decidable (final.locateUnit (.ofNat id) = coordinate)) |
      throw s!"unit {id}: changed source coordinate"
    match position : slots[rank]? with
    | none => throw s!"{owner}: missing executable rank {rank}"
    | some slot =>
      match unwrapped : physical[slot]?, recovered : logical[slot]? with
      | some shown, some restored =>
        let .isTrue printed := (inferInstance : Decidable
            (LinkedInput.sameSiteSyntax (displayed final original) shown.item original.module owner (initial.parts.any (·.staticResolve)) = true)) |
          throw s!"{owner}: slot {slot} differs from the requested display of {original.module} unit {original.ordinal.toNat}"
        if same : LinkedInput.sameSiteSyntax original.node.item restored.item original.module owner (initial.parts.any (·.staticResolve)) = true then
          return ⟨⟨original.module, original.ordinal, slot⟩, start, kept, position,
            original, shown, restored, origin, rfl, rfl, unwrapped, recovered, printed, same⟩
        else throw s!"{owner}: slot {slot} differs from {original.module} unit {original.ordinal.toNat}"
      | _, _ => throw s!"{owner}: missing slot {slot}"

private def checkEach {α : Type} {p : α → Prop} (f : ∀ a, Except String (PLift (p a))) :
    (xs : List α) → Except String (PLift (∀ a ∈ xs, p a))
  | [] => pure ⟨by simp⟩
  | a :: rest => do
    let ⟨head⟩ ← f a
    let ⟨tail⟩ ← checkEach f rest
    return ⟨by
      intro b member
      rcases List.mem_cons.mp member with rfl | later
      · exact head
      · exact tail b later⟩

/-- Slot recovery uses the executable indices of the actual, still renamed
file. Restoration must leave those indices intact. -/
def Scanned (initial final : GraphState) (tree : Readback) (m : CoreJS.Module) : Prop :=
  ∃ raw physical logical, tree.files.get? m.name = some raw ∧
    ESTreeUnits.nodes raw = .ok physical ∧
    ESTreeUnits.nodes (restore final m.name raw) = .ok logical ∧
    LinkedInput.executableSlots physical = LinkedInput.executableSlots logical ∧
    (LinkedInput.executableSlots physical).size = m.body.length ∧
    ∀ pair ∈ m.body.zipIdx, ∃ site,
      Located initial final m.name physical logical (LinkedInput.executableSlots physical) pair.1.1 pair.2 site

private def scan (initial final : GraphState) (tree : Readback) (m : CoreJS.Module) :
    Except String (PLift (Scanned initial final tree m)) := do
  match present : tree.files.get? m.name with
  | none => throw s!"missing physical file {m.name}"
  | some raw =>
    match read : ESTreeUnits.nodes raw, restored : ESTreeUnits.nodes (restore final m.name raw) with
    | .error why, _ | _, .error why => throw why
    | .ok physical, .ok logical =>
      let slots := LinkedInput.executableSlots physical
      let .isTrue same := (inferInstance : Decidable (slots = LinkedInput.executableSlots logical)) |
        throw s!"{m.name}: restoration changed executable slots"
      let .isTrue count := (inferInstance : Decidable (slots.size = m.body.length)) |
        throw s!"{m.name}: wrong executable slot count"
      let ⟨sites⟩ ← checkEach (α := (Nat × CoreJS.Stmt) × Nat)
          (p := fun pair => ∃ s, Located initial final m.name physical logical slots pair.1.1 pair.2 s)
          (fun pair => do
            let ⟨site, evidence⟩ ← locate initial final m.name physical logical slots pair.1.1 pair.2
            return ⟨⟨site, evidence⟩⟩) m.body.zipIdx
      return ⟨⟨raw, physical, logical, present, read, restored, same, count, sites⟩⟩

structure Checked (input : GraphInput) (initial final : GraphState) (tree : Readback) : Prop where
  decoded : decode input final tree = .ok final.checked.program
  writes : LiteralWriterRoute.Accounted tree.writtenImports (physical input final tree) final.checked.program (literalSplit? final.parts)
  sites : ∀ m ∈ final.checked.program.modules, Scanned initial final tree m

/-- Keep the artifact equality stated in terms of the independent decoder.
Changing a wrapper before comparison must not silently change this theorem. -/
theorem Checked.rawDecoded {input initial final tree} (h : Checked input initial final tree) :
    ConstructedOutput.decodeConstructedOutput (restoredFiles final tree) final.checked.program
      input.profile (some (originals input)) (pinned input) [] input.absentKeys input.emptyMap input.staticResolve =
      .ok final.checked.program := h.decoded

/-- Physical writer evidence is indexed by the same readback for the full
parser report, raw program equality and locations. Scope and initialization
are separate obligations before any such write can be allowed. -/
structure LiteralWriterSite (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (owner : String) (ordinal : Nat) (target : CoreJS.Name) : Prop extends Checked input initial final tree where
  written : ∃ actual, decode input final tree = .ok actual ∧
    ConstructedOutput.LiteralImportWrite tree.writtenImports actual owner ordinal target

def Checked.literalWriterSite {input initial final tree} (h : Checked input initial final tree)
    (owner : String) (ordinal : Nat) (target : CoreJS.Name) :
    Except String (PLift (LiteralWriterSite input initial final tree owner ordinal target)) := do
  let ⟨found⟩ ← ConstructedOutput.checkLiteralImportWrite tree.writtenImports final.checked.program owner ordinal target
  return ⟨⟨h, final.checked.program, h.rawDecoded, found⟩⟩

/-- Equality to the decoded graph and write accounting are about the same raw
program and parser report. Retain the finished value for installation. -/
structure VerifiedDecode (tree : Readback) (raw : Except String Program) (standIns : List CoreJS.Module)
    (target : Program) (writer : Option LiteralWriterRoute.Request) (actual : Except String Program) : Prop where
  finished : actual = ConstructedOutput.finish standIns raw
  decoded : actual = .ok target
  writes : LiteralWriterRoute.Accounted tree.writtenImports raw target writer

def verifyDecode (tree : Readback) (raw : Except String Program) (standIns : List CoreJS.Module)
    (target : Program) (writer : Option LiteralWriterRoute.Request) :
    Except String { actual // VerifiedDecode tree raw standIns target writer actual } := do
  let actual := ConstructedOutput.finish standIns raw
  let ⟨decoded⟩ ← ConstructedOutput.checkDecodedOutput actual target
  let ⟨writes⟩ ← LiteralWriterRoute.account writer tree.writtenImports raw target
  return ⟨actual, rfl, decoded, writes⟩

abbrev FullDecode (input : GraphInput) (final : GraphState) (tree : Readback) (actual : Except String Program) :=
  VerifiedDecode tree (physical input final tree) [] final.checked.program (literalSplit? final.parts) actual

/-- Only physical sites and printed spelling remain after the staged decoder.
The decoded program and write certificate must belong to this exact tree. -/
def checkSites (input : GraphInput) (initial final : GraphState) (tree : Readback)
    (_full : input.standIns = []) {actual} (read : FullDecode input final tree actual) :
    Except String (PLift (Checked input initial final tree)) := do
  let ⟨sites⟩ ← checkEach (p := Scanned initial final tree) (scan initial final tree) final.checked.program.modules
  return ⟨⟨read.finished.symm.trans read.decoded, read.writes, sites⟩⟩

def check (input : GraphInput) (initial final : GraphState) (tree : Readback) :
    Except String (PLift (Checked input initial final tree)) := do
  if full : input.standIns = [] then
    let ⟨_, read⟩ ← verifyDecode tree (physical input final tree) [] final.checked.program (literalSplit? final.parts)
    checkSites input initial final tree full read
  else throw "physical placement requires fully decoded modules"

/-- Placement, physical locations and reinstallation all concern one
decoder result and the exact moves retained from this run. -/
structure Realized (input : GraphInput) (initial final : GraphState) (accepted : List Operation)
    (tree : Readback) : Prop extends Checked input initial final tree where
  placement : PlacementIntent.Realizes initial.before input.widths
    (accepted.flatMap Operation.moveOps) final.checked.program
  installed : reinstall (decode input final tree) final.templates =
    .ok final.layout.installed

/-- Run the decoder and reinstallation used by the realization proof.
Replay the resulting program, with its equality to the checked layout
available for transporting observations back to that layout. -/
def Realized.outputFrom {input initial final ops tree}
    (proof : Realized input initial final ops tree) (actual : Except String Program)
    (same : actual = decode input final tree) :
    Except String { candidate // reinstall (decode input final tree) final.templates = .ok candidate ∧
      candidate = final.layout.installed } :=
  match read : reinstall actual final.templates with
  | .error why => .error why
  | .ok candidate => .ok ⟨candidate, by rwa [same] at read,
      Except.ok.inj (by rw [same] at read; exact read.symm.trans proof.installed)⟩

def Realized.output {input initial final ops tree}
    (proof : Realized input initial final ops tree) :
    Except String { candidate // reinstall (decode input final tree) final.templates = .ok candidate ∧
      candidate = final.layout.installed } :=
  proof.outputFrom (decode input final tree) rfl

theorem Checked.strict {ps entry input initial final ops existing tree}
    (physical : Checked input initial final tree)
    (initialized : GraphState.init ps entry input = .ok initial)
    (accepted : applyAll (·.apply · existing) initial ops = .ok final) :
    Realized input initial final ops tree := by
  refine ⟨physical, GraphState.applyAll_placement initialized accepted, ?_⟩
  rw [physical.decoded]
  exact GraphState.applyAll_installation initialized accepted

theorem Checked.keepGoing {ps entry input initial final ops existing tree levels refused}
    (physical : Checked input initial final tree)
    (initialized : GraphState.init ps entry input = .ok initial)
    (run : applyKeepGoing (leveled (·.layout.strength) (·.apply · existing)) (initial, #[]) ops =
      ((final, levels), refused)) :
    Realized input initial final (acceptedOperations ops refused) tree :=
  physical.strict initialized (GraphState.applyKeepGoing_accepted run)

/-- Follow a replayed assignment through its decoded statement to a
specific slot in a specific reread file. -/
theorem Realized.atOwner {input initial final accepted tree assignment id owner stmt}
    (proof : Realized input initial final accepted tree)
    (replayed : PlacementIntent.replay initial.before input.widths
      (accepted.flatMap Operation.moveOps) = .ok assignment)
    (assigned : (id, owner) ∈ assignment)
    (original : (id, stmt) ∈ initial.before.modules.flatMap (·.body)) :
    ∃ m ∈ final.checked.program.modules, m.name = owner ∧
      ∃ rank raw physical logical site,
        m.body[rank]? = some (id, stmt) ∧ tree.files.get? owner = some raw ∧
        ESTreeUnits.nodes raw = .ok physical ∧
        ESTreeUnits.nodes (restore final owner raw) = .ok logical ∧
        Located initial final owner physical logical (LinkedInput.executableSlots physical) id rank site := by
  obtain ⟨m, member, rfl, body⟩ := proof.placement.atOwner replayed assigned original
  obtain ⟨raw, physical, logical, file, read, restored, _, _, sites⟩ := proof.sites m member
  obtain ⟨rank, atRank⟩ := List.mem_iff_getElem?.mp body
  obtain ⟨site, found⟩ := sites ((id, stmt), rank) (List.mem_zipIdx_iff_getElem?.mpr (by simp [atRank]))
  exact ⟨m, member, rfl, rank, raw, physical, logical, site, atRank, file, read, restored, found⟩

end Debundle.Checker.GraphRealization

end
