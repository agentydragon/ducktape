module

public import Checker.Graph.Module
public import Checker.Graph.Identity
public import Checker.Graph.Layout
public import Checker.Compare.Certify
public import Checker.Graph.Move
public import Checker.Ownership.PlacementIntent
public import Checker.Graph.PublicExports
public import Checker.Graph.Rename
public import Checker.Graph.Plan
public import CoreJS.Modules.EntryExports
public import CoreJS.Modules.LinkedInput
public import CoreJS.Modules.ModuleInput
public import CoreJS.Modules.ModuleLocation
public import CoreJS.Opaque.StandIn
public import Checker.Graph.Input
public import ESTree.Units

public section

open Debundle.Request

/-! Each original module owns a disjoint interval of source IDs. Its output
modules share that interval's AST and the original module's lexical scope. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

private def checkInitialProgram (program : Program) (widths : List Nat) : Except String Unit := do
  unless program.modules.all (fun module => SplitPlan.graphModuleName module.name) do
    throw "placement: expected only file and host modules before template installation"
  unless program.modules.length == widths.length do
    throw "placement: missing source module widths"
  let mut seenUnits : Std.HashSet Nat := {}
  let mut base := 0
  for (module, width) in program.modules.zip widths do
    for (id, _) in module.body do
      unless base ≤ id && id < base + width && !seenUnits.contains id do
        throw s!"placement: invalid original unit {id} in {module.name}"
      seenUnits := seenUnits.insert id
    base := base + width
  return ()

/-- Require all modules to participate in the loader's evaluation schedule.
Import cycles are admitted: the linked model evaluates them in ECMA-262 order
("Programs" in `corejs/Modules/ProgramLink.lean`), and the checker compares the actual linked
schedules, so a read that a cycle would run before its binding's
initialization is refused there. -/
def checkGraph (program : Program) (sourceWidths : Option (List Nat) := none) : Except String Unit := do
  let names := program.modules.map (·.name)
  unless names.Nodup && decide (program.evalOrder.Perm names) do
    throw "static graph has missing or unreachable modules"
  for m in program.modules do
    for req in m.imports do
      unless names.contains req.source do throw s!"{m.name}: missing static provider {req.source}"
  if let some widths := sourceWidths then checkInitialProgram program widths

structure CheckedGraph where
  program : Program
  parts : List GraphPart
  nodes : Array ESTree.TopLevel

theorem linkedScopes_eq {p : Program} {w : World} {display : Display}
    (a b : CheckedLink p w display) : a.linked = b.linked := by
  have same := a.equation.symm.trans b.equation
  simp only [Res.ok.injEq] at same
  exact same.1

/-- A checked layout of the graph, with the proof that it starts up like
`baseline`. Both programs include the template objects' provider. -/
structure CheckedLayout (promises : List HostPromise) (baseline : Program)
    (originals : List CoreJS.Module) where
  installed : Program
  /-- Reused at startup. -/
  link : CheckedLink installed World.probe []
  /-- Whether the proof relies on `promises`. Without them it covers every world. -/
  promised : Bool
  same : Relational.Certified (Domain promises promised) baseline installed
  publicExports : PreservesPublicExports originals baseline installed
  /-- The accepted selections, in request order, independent of the planner's modules. -/
  moves : List MoveOperation := []

theorem CheckedLayout.certified {ps baseline originals} (layout : CheckedLayout ps baseline originals) :
    Relational.Certified (HostPromise.Worlds ps) baseline layout.installed :=
  layout.same.mono fun _ admitted _ => admitted

/-- Source context and the parts as seen before or after placement. -/
structure GraphView where
  /-- The host promises that the layout check assumes. -/
  promises : List HostPromise
  entry : String
  nodes : Array ESTree.TopLevel
  parts : Array GraphPart
  templates : List LinkedInput.TemplateSite
  usedBaseUrl : Bool
  before : Program
  widths : List Nat
  installed : Program
  /-- The link of `installed`, shared by every check: each links the same program. -/
  originalLink : CheckedLink installed World.probe []

/-- The reusable input of each proposal. Only this type can plan a layout. -/
structure LinkedGraph extends GraphView where
  uses : LocationUses
  /-- Source declarations shared by candidate links. Each link allocates its own cells. -/
  bindings : Thunk BindingCache

/-- A complete placement, with its proof against the original program.
Display edits preserve the comparison. -/
structure GraphState extends GraphView where
  layout : CheckedLayout promises installed before.modules

/-- Reinstall the model-only provider on the decoded files. A decoder
failure must propagate before we consult the template registry. -/
@[expose]
def reinstall (actual : Except String Program) (templates : List LinkedInput.TemplateSite) :
    Except String Program :=
  actual >>= (LinkedInput.installTemplates · templates)

/-- The source file, local ordinal, and node for a graph-wide unit. -/
structure GraphUnitSource where
  module : String
  ordinal : FileUnitOrdinal
  node : ESTree.TopLevel

private def GraphView.locatePartUnit (state : GraphView) (unit : GraphUnitId) :
    Option (GraphPart × FileUnitOrdinal) :=
  state.parts.findSome? fun part =>
    (unit.localOrdinal part.base part.file.nodes.size).map fun ordinal => (part, ordinal)

/-- The source file and its local ordinal for a graph-wide unit. -/
def GraphView.locateUnit (state : GraphView) (unit : GraphUnitId) : Option (String × FileUnitOrdinal) :=
  (state.locatePartUnit unit).map fun (part, ordinal) => (part.file.name, ordinal)

/-- Resolve the source node for a graph-wide unit, using the same bounded
module scan as `locateUnit`. -/
def GraphView.locateUnitSource (state : GraphView) (unit : GraphUnitId) : Except String GraphUnitSource := do
  let some (part, ordinal) := state.locatePartUnit unit
    | throw s!"no source for scheduled unit {unit.toNat}"
  let some node := part.file.nodes[ordinal.toNat]?
    | throw "invalid source ordinal"
  return { module := part.file.name, ordinal, node }

/-- A statement as a refusal names it: by its bindings and its place in the source. -/
def GraphView.describeUnit (state : GraphView) (id : Nat) : String :=
  match state.locateUnitSource (GraphUnitId.ofNat id) with
  | .error _ => s!"template object {id}"
  | .ok source =>
    let place := s!"statement {source.ordinal.toNat} of {source.module}"
    match ESTree.Scan.topDefs source.node.item with
    | [] => place
    | names => s!"{place} (`{", ".intercalate names}`)"

/-- Generated modules can export internal binding cells. Every original
module retains its public export names and the live cell of each name. -/
theorem GraphState.preservesPublicExports (state : GraphState) :
    PreservesPublicExports state.before.modules state.installed state.layout.installed :=
  state.layout.publicExports

@[expose] def GraphView.together (state : GraphView) (parts : Array GraphPart) : Program :=
  ⟨state.entry, parts.toList.flatMap (·.modules)⟩

@[expose] def GraphState.checked (state : GraphState) : CheckedGraph :=
  { program := state.together state.parts, parts := state.parts.toList, nodes := state.nodes }

theorem GraphState.checked_program (state : GraphState) :
    state.checked.program = ⟨state.entry, state.parts.toList.flatMap (·.modules)⟩ := by
  simp only [checked, GraphView.together]

theorem GraphState.checked_parts (state : GraphState) : state.checked.parts = state.parts.toList := by
  simp [GraphState.checked]

/-- The deployment guard scans the graph's array. Publication takes the
originals of precisely the flagged parts of the checked output. -/
theorem GraphState.noStandIns_iff (state : GraphState) :
    state.parts.any (·.standIn) = false ↔
      (state.checked.parts.filterMap fun part => if part.standIn then some part.original else none) = [] := by
  simp [checked, Array.any_eq_false, List.filterMap_eq_nil_iff]
  constructor
  · intro h part mem
    obtain ⟨i, hi, rfl⟩ := Array.mem_iff_getElem.mp mem
    exact h i hi
  · exact fun h i hi => h _ (Array.mem_iff_getElem.mpr ⟨i, hi, rfl⟩)

@[expose] def GraphState.Installed (state : GraphState) : Prop :=
  LinkedInput.installTemplates state.checked.program state.templates = .ok state.layout.installed ∧
    PlacementIntent.Realizes state.before state.widths state.layout.moves state.checked.program

def GraphInput.widths (input : GraphInput) : List Nat :=
  input.files.toList.map fun (file, _, _) => file.nodes.size

private abbrev InitialRows := Array ESTree.TopLevel × Array GraphPart × Array LinkedInput.TemplateSite

private def initialRow (input : GraphInput)
    (row : GraphModule × CoreJS.Module × List LinkedInput.TemplateSite) (acc : InitialRows) : InitialRows :=
  let (file, original, sites) := row
  let (nodes, parts, templates) := acc
  let (location, shared) := ModuleLocation.ofModule input.sharedMeta file.name input.staticResolve file.nodes
  let part : GraphPart :=
    { file, base := GraphUnitId.ofNat nodes.size, original, modules := [original]
      standIn := input.standIns.contains file.name
      shared
      staticResolve := location.staticResolve
      selectionRows := if input.repeatSelections then
        some (SelectionRows.prepare file.nodes ⟨file.name, location.staticResolve⟩ shared) else none }
  (nodes ++ file.nodes, parts.push part, templates ++ sites.toArray)

def LinkedGraph.init (promises : List HostPromise) (entry : String) (input : GraphInput) :
    Except String LinkedGraph := do
  -- The modules decoded with `input.sharedMeta`; the move checks assume exactly those promises.
  unless input.sharedMeta.filter (·.key?.isSome) == HostPromise.sharedMeta promises do
    throw "the graph was decoded under other import.meta promises than the checks assume"
  let scanned ← LocationUses.scan input.baseUrl (input.files.toList.filterMap fun (file, _, _) =>
    if input.standIns.contains file.name then none else some (file.name, file.nodes))
  let uses : LocationUses :=
    { dependent := scanned.dependent || input.standInUses.dependent
      targets := scanned.targets ++ input.standInUses.targets }
  let before : Program := ⟨entry, input.files.toList.map fun (_, original, _) => original⟩
  checkGraph before (some input.widths)
  let (nodes, parts, templates) ← forIn input.files
      ((#[] : Array ESTree.TopLevel), (#[] : Array GraphPart), (#[] : Array LinkedInput.TemplateSite))
      fun row acc => pure (.yield (initialRow input row acc))
  -- A site keeps its binding wherever its unit moves, so both layouts read the
  -- one template object the registry allocates for it.
  let installed ← LinkedInput.installTemplates before templates.toList
  let link ← (checkLink installed).mapError ("original linker: " ++ ·)
  match resolved : EntryExports.resolve installed.entry link.linked with
  | .error _ => throw "unresolved entry exports"
  | .ok exports =>
    have same : exportsMatchFrom link link = true := by
      unfold exportsMatchFrom
      simp only [resolved, Except.toOption, compareExports]
      exact decide_eq_true_eq.mpr (List.Perm.refl exports)
    let certified := Relational.Certified.unchanged (worlds := fun _ => True) link same
    have _selfCertified := certified
    return { promises, entry, nodes, parts, templates := templates.toList, uses, before, installed,
             widths := input.widths, usedBaseUrl := input.usedBaseUrl || uses.targets.any (·.usedBaseUrl),
             originalLink := link, bindings := Thunk.mk fun _ => BindingCache.ofProgram before }

theorem LinkedGraph.init_installed {ps entry input state}
    (initialized : LinkedGraph.init ps entry input = .ok state) :
    state.widths = input.widths ∧
      LinkedInput.installTemplates state.before state.templates = .ok state.installed := by
  simp only [LinkedGraph.init, bind, Except.bind, pure, Except.pure] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  exact ⟨rfl, by assumption⟩

/-- The original link uses the input graph with its registered templates installed. -/
theorem LinkedGraph.init_installation {ps entry input state}
    (initialized : LinkedGraph.init ps entry input = .ok state) :
    LinkedInput.installTemplates state.before state.templates = .ok state.installed :=
  (init_installed initialized).2

theorem of_mapError_ok {x : Except ε α} {f : ε → δ} {v : α}
    (h : x.mapError f = .ok v) : x = .ok v := by
  cases x <;> cases h <;> rfl

private theorem collectRows {α β γ : Type} {files : Array α} {initial final : β}
    {step : α → β → Except String (ForInStep β)} (rows : β → List γ) (row : α → γ)
    (one : ∀ x s, ∃ t, step x s = .ok (.yield t) ∧ rows t = rows s ++ [row x])
    (done : forIn files initial step = .ok final) :
    rows final = rows initial ++ files.toList.map row := by
  rw [← Array.forIn_toList] at done
  generalize files.toList = xs at *
  induction xs generalizing initial with
  | nil => cases done; simp
  | cons x xs ih =>
    obtain ⟨t, yieldStep, added⟩ := one x initial
    simp only [List.forIn_cons, yieldStep, bind, Except.bind] at done
    rw [ih done, added]
    simp

/-- Every file, including a selectively lowered helper, gets the flag
computed from its discovery name. Keep the exact original module too. -/
theorem LinkedGraph.init_sources {ps entry input state}
    (initialized : LinkedGraph.init ps entry input = .ok state) :
    state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) =
      input.files.toList.map (fun x => (x.1.name, x.2.1, input.standIns.contains x.1.name)) := by
  simp only [LinkedGraph.init, bind, Except.bind, pure, Except.pure] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  exact collectRows (files := input.files) (initial :=
      ((#[] : Array ESTree.TopLevel), (#[] : Array GraphPart), (#[] : Array LinkedInput.TemplateSite)))
    (done := by assumption)
    (fun s => s.2.1.toList.map (fun p => (p.file.name, p.original, p.standIn)))
    (fun x => (x.1.name, x.2.1, input.standIns.contains x.1.name))
    (fun x s => ⟨initialRow input x s, rfl, by simp [initialRow]⟩)

/-- Full decoding appends a file and keeps the set of summarized providers. -/
theorem GraphInput.push_sources {input next : GraphInput} {file}
    (pushed : input.push file = .ok next) :
    next.standIns = input.standIns ∧ ∃ original sites,
      next.files = input.files.push (file, original, sites) := by
  simp only [GraphInput.push, GraphInput.add, bind, Except.bind, pure, Except.pure] at pushed
  repeat' first | contradiction | split at pushed
  all_goals cases pushed
  all_goals exact ⟨rfl, _, _, rfl⟩

/-- The selective and whole-module paths both record the requested name. -/
theorem GraphInput.pushStandIn_sources {input next : GraphInput} {name summary deps}
    (pushed : input.pushStandIn name summary = .ok (next, deps)) :
    next.standIns = input.standIns ++ [name] ∧ ∃ file original,
      next.files = input.files.push (file, original, []) ∧ file.name = name := by
  unfold GraphInput.pushStandIn at pushed
  have result := of_mapError_ok pushed
  simp only [bind, Except.bind, pure, Except.pure] at result
  repeat' first | contradiction | split at result
  cases result
  refine ⟨rfl, _, _, rfl, ?_⟩
  simp only [Option.getD]
  split
  · rename_i found
    simp only [Option.bind_eq_some_iff, Option.some.injEq] at found
    obtain ⟨_, _, _, _, _, fromAST, _, _, rfl⟩ := found
    simp only [Except.toOption] at fromAST
    split at fromAST <;> try contradiction
    cases fromAST
    rename_i decoded
    simp only [GraphModule.fromAST, bind, Except.bind, pure, Except.pure] at decoded
    repeat' first | contradiction | split at decoded
    cases decoded
    rfl
  · rfl

private theorem GraphInput.pushMany_keeps {input next : GraphInput} {files : List GraphModule}
    (rest : files.foldlM GraphInput.push input = .ok next) :
    next.standIns = input.standIns ∧ ∀ row ∈ input.files, row ∈ next.files := by
  induction files generalizing input with
  | nil => cases rest; simp
  | cons file files ih =>
    rw [List.foldlM_cons] at rest
    cases step : input.push file with
    | error why => rw [step] at rest; contradiction
    | ok mid =>
      rw [step] at rest
      obtain ⟨flags, _, _, added⟩ := push_sources step
      obtain ⟨same, kept⟩ := ih (input := mid) rest
      refine ⟨same.trans flags, fun row mem => kept row ?_⟩
      rw [added]
      exact Array.mem_push.mpr (.inl mem)

private theorem LinkedGraph.init_provider {input discovered : GraphInput} {ps entry state}
    {files : List GraphModule} {file original sites}
    (present : (file, original, sites) ∈ input.files)
    (rest : files.foldlM GraphInput.push input = .ok discovered)
    (initialized : LinkedGraph.init ps entry discovered = .ok state) :
    (file.name, original, input.standIns.contains file.name) ∈
      state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  obtain ⟨same, kept⟩ := GraphInput.pushMany_keeps rest
  rw [init_sources initialized, same]
  exact List.mem_map.mpr ⟨(file, original, sites), by simpa using kept _ present, rfl⟩

/-- A summarized provider stays marked after later full decodes, even
when every selected declaration is concrete. -/
theorem LinkedGraph.init_standIn {input preview discovered : GraphInput} {name summary deps}
    {files : List GraphModule} {ps entry state}
    (added : input.pushStandIn name summary = .ok (preview, deps))
    (rest : files.foldlM GraphInput.push preview = .ok discovered)
    (initialized : LinkedGraph.init ps entry discovered = .ok state) :
    ∃ part ∈ state.parts, part.file.name = name ∧ part.standIn = true := by
  obtain ⟨flags, file, original, appended, named⟩ := GraphInput.pushStandIn_sources added
  have row := init_provider (file := file) (original := original) (sites := [])
    (by simp [appended]) rest initialized
  have marked : preview.standIns.contains file.name = true := by simp [named, flags]
  rw [marked, named] at row
  obtain ⟨part, inside, eq⟩ := List.mem_map.mp row
  exact ⟨part, by simpa using inside, (Prod.mk.inj eq).1, (Prod.mk.inj (Prod.mk.inj eq).2).2⟩

/-- A fully decoded file keeps its original module and unmarked status.
Discovery must not have already summarized the same name. -/
theorem LinkedGraph.init_decoded {input full discovered : GraphInput} {file : GraphModule}
    {files : List GraphModule} {ps entry state}
    (fresh : input.standIns.contains file.name = false)
    (added : input.push file = .ok full)
    (rest : files.foldlM GraphInput.push full = .ok discovered)
    (initialized : LinkedGraph.init ps entry discovered = .ok state) :
    ∃ original sites, full.files = input.files.push (file, original, sites) ∧
      (file.name, original, false) ∈ state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) := by
  obtain ⟨flags, original, sites, appended⟩ := GraphInput.push_sources added
  refine ⟨original, sites, appended, ?_⟩
  have row := init_provider (file := file) (original := original) (sites := sites)
    (by simp [appended]) rest initialized
  rwa [flags, fresh] at row

/-- Initialization records exactly the promise profile used to decode and
check the graph. -/
theorem LinkedGraph.init_promises {ps entry input state}
    (initialized : LinkedGraph.init ps entry input = .ok state) : state.promises = ps := by
  simp only [LinkedGraph.init, bind, Except.bind] at initialized
  repeat' first | contradiction | split at initialized
  cases initialized
  rfl

@[expose] def sourceRows (parts : Array GraphPart) :=
  parts.toList.map fun p => (p.file.name, p.original, p.standIn)

theorem sourceRows_set {parts : Array GraphPart} {old part : GraphPart} {i : Nat}
    (atIndex : parts[i]? = some old)
    (same : (part.file.name, part.original, part.standIn) = (old.file.name, old.original, old.standIn)) :
    sourceRows (parts.set! i part) = sourceRows parts := by
  apply List.ext_getElem?
  intro j
  by_cases h : i = j
  · subst j
    obtain ⟨bound, rfl⟩ := Array.getElem?_eq_some_iff.mp atIndex
    simp [sourceRows, Array.set!, bound, same]
  · simp [sourceRows, Array.set!, h]

/-- The context shared by placement and renaming. -/
structure GraphView.TransitionInvariant (state : GraphView) (next : GraphState) : Prop where
  installed : next.installed = state.installed
  baseline : next.before = state.before
  promises : next.promises = state.promises
  sources : next.parts.toList.map (fun p => (p.file.name, p.original, p.standIn)) =
    state.parts.toList.map (fun p => (p.file.name, p.original, p.standIn))

end Debundle.Checker

end
