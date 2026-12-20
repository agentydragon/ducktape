module

public import Operations.GraphRealization
public import Operations.GraphTrace
public import Operations.SelectorCoverage

public section

namespace EsmSplit.Approaches.Operations.SelectorRealization

open CoreJS ModuleFiles Resolved SelectorReadback SelectorCoverage

variable {initial : GraphState} {existing : List String} {input : GraphInput}

/-- Read each static request from the staged syntax, resolving it relative
to its physical importer. Do not use the graph planner's import table. -/
def fileRequests (tree : Readback) (file : String) : Except String (List String) := do
  let some ast := tree.files[file]? | throw s!"missing authored file {file}"
  (← GraphModule.fromAST file ast).dependencies

/-- Enumerate the original selector rows independently of the moves, including
the chunk itself and owners with no requests. -/
def authoredRequests (layout : CompleteLayout) : List (String × List String) :=
  layout.flatMap fun c => (c.file, c.requests) :: c.owners.map fun row =>
    (moduleTarget c.file c.chunk row.owner, row.requests)

def RequestsMatch (layout : CompleteLayout) (tree : Readback) : Prop :=
  ∀ pair ∈ authoredRequests layout, fileRequests tree pair.1 = .ok pair.2

private def checkRows (tree : Readback) : (rows : List (String × List String)) →
    Except String (PLift (∀ pair ∈ rows, fileRequests tree pair.1 = .ok pair.2))
  | [] => .ok ⟨by simp⟩
  | (file, expected) :: rest => do
    match read : fileRequests tree file with
    | .error why => throw s!"{file}: {why}"
    | .ok actual =>
      if same : actual = expected then
        let ⟨tail⟩ ← checkRows tree rest
        return ⟨by
          intro pair mem
          rcases List.mem_cons.mp mem with rfl | h
          · exact read.trans (congrArg Except.ok same)
          · exact tail pair h⟩
      else throw s!"{file}: expected ordered requests {expected}, read {actual}"

def checkRequests (layout : CompleteLayout) (tree : Readback) :
    Except String (PLift (RequestsMatch layout tree)) :=
  checkRows tree (authoredRequests layout)

/-- Keep the inputs from before selector resolution. Reconstruct graph paths
from parsed declarations without consulting placements or planned moves. -/
structure Declaration where
  file : String
  spec : SelectorCandidates.ChunkProgram
  hasRemaining : Bool

abbrev Declarations := List Declaration

def declaredRequests (inputs : Declarations) (bindings : List ChunkModule) :
    Except String (List (String × List String)) := do
  let mut rows := #[]
  for ⟨file, spec, hasRemaining⟩ in inputs do
    let path : AuthoredSpec.DeclaredImport → Except String String
      | .module owner => pure (moduleTarget file spec.chunk owner)
      | .chunk id => do
        let some target := ChunkModule.lookup bindings id | throw s!"missing chunk {id}"
        return target
      | .qualified id owner => do
        let some target := ChunkModule.lookup bindings id | throw s!"missing chunk {id}"
        return moduleTarget target id owner
    let some entry := spec.chunkImports | throw s!"missing chunk_imports.{spec.chunk}"
    rows := rows.push (file, ← entry.toList.mapM path)
    for m in spec.modules do
      let owner ← AuthoredSpec.canonicalModulePath m.path
      -- A declaration without claims produces no file. A catchall can
      -- still receive units even when it has no explicit selectors.
      if m.spec.members.isEmpty && m.spec.sourceMatches.isEmpty &&
          (!hasRemaining || spec.mode.catchall != some owner) && (m.spec.imports.getD #[]).isEmpty then
        continue
      let some imports := m.spec.imports | throw s!"{spec.chunk}::{owner}: missing imports"
      rows := rows.push (moduleTarget file spec.chunk owner, ← imports.toList.mapM path)
  return rows.toList

/-- Only the order of importers may change. Each request list stays intact. -/
def PreservesRequests (inputs : Declarations) (bindings : List ChunkModule) (layout : CompleteLayout) : Prop :=
  ∃ rows, declaredRequests inputs bindings = .ok rows ∧ rows.Perm (authoredRequests layout)

def checkDeclarations (inputs : Declarations) (bindings : List ChunkModule) (layout : CompleteLayout) :
    Except String (PLift (PreservesRequests inputs bindings layout)) := do
  match found : declaredRequests inputs bindings with
  | .error why => throw why
  | .ok rows =>
    let .isTrue same := (inferInstance : Decidable (rows.Perm (authoredRequests layout))) |
      throw "resolved imports differ from the declared request lists"
    return ⟨rows, found, same⟩

theorem PreservesRequests.emitted {inputs bindings layout tree}
    (resolved : PreservesRequests inputs bindings layout) (physical : RequestsMatch layout tree) :
    ∃ rows, declaredRequests inputs bindings = .ok rows ∧
      ∀ pair ∈ rows, fileRequests tree pair.1 = .ok pair.2 := by
  obtain ⟨rows, found, same⟩ := resolved
  exact ⟨rows, found, fun pair mem => physical pair (same.mem_iff.mp mem)⟩

/-- Keep all input modules, including untouched dependencies, and add one
destination for each requested owner. Do not consult the output plan. -/
def inventory (sources : List (SelectorResolution.Checked input)) : List String :=
  input.files.toList.map (·.1.name) ++
    sources.flatMap fun source =>
      (requestedOwners [source]).eraseDups.map fun (chunk, owner) =>
        moduleTarget source.chunk.file chunk owner

structure ExactFiles (sources : List (SelectorResolution.Checked input)) (tree : Readback) : Prop where
  unique : (inventory sources).Nodup
  exact : (inventory sources).Perm tree.files.keys

def checkFiles (sources : List (SelectorResolution.Checked input)) (tree : Readback) :
    Except String (PLift (ExactFiles sources tree)) := do
  let expected := inventory sources
  let .isTrue unique := (inferInstance : Decidable expected.Nodup) |
    throw "duplicate authored output path"
  let .isTrue same := (inferInstance : Decidable (expected.Perm tree.files.keys)) |
    throw "staged file inventory differs from input modules and requested owners"
  return ⟨⟨unique, same⟩⟩

/-- Require real source scans and collision claims from precisely the retained owners.
A keep-going move subset can have fewer aliases than the original attempt. -/
def facts (file : GraphModule) := RenameFacts.ofNodes file.nodes

abbrev Edits (run : Selection initial existing) :=
  Names run.state facts (renameClaims (renames run.moves))

def edit (run : Selection initial existing) : Except RenameRefusal (Edits run) :=
  (renames run.moves).foldlM Names.push (unchanged run.state facts _)

/-- Remove the duplicate-claim guard only *after* it succeeded. -/
private theorem unguard {facts : Facts} {claims : RenameClaims} {start final : GraphState} {requests : List Rename}
    (ok : requests.foldlM (rename facts claims) start = .ok final) :
    (requests.map (·.operation)).foldlM (fun s op => s.rename facts op) start = .ok final := by
  induction requests generalizing start with
  | nil => exact ok
  | cons request rest ih =>
    rw [List.foldlM_cons] at ok
    cases step : rename facts claims start request with
    | error why => rw [step] at ok; contradiction
    | ok mid =>
      rw [step] at ok
      have applied : start.rename facts request.operation = .ok mid := by
        simp only [rename, bind, Except.bind] at step
        split at step
        · contradiction
        · exact step
      rw [List.map_cons, List.foldlM_cons, applied]
      exact ih (start := mid) ok

private theorem registry {facts : Facts} {start final : GraphState} {requests : List RenameOperation}
    (ok : requests.foldlM (fun s op => s.rename facts op) start = .ok final) :
    final.templates = start.templates := by
  induction requests generalizing start with
  | nil => cases ok; rfl
  | cons request rest ih =>
    rw [List.foldlM_cons] at ok
    cases step : start.rename facts request with
    | error why => rw [step] at ok; contradiction
    | ok mid =>
      rw [step] at ok
      exact (ih (start := mid) ok).trans (GraphState.rename_templates step)

def Fresh (state : GraphState) : Prop :=
  ∀ (i : Nat) (part : GraphPart), state.parts[i]? = some part → part.renames = []

/-- Each unit requested in a source file has a graph ID at its actual target.
Check *every* member of the resolved row against the final source-scope table. -/
def RoutedAs (scan : Facts) (spelling : Move → String × String → String)
    (start final : GraphState) (m : Move) (unit : Nat) : Prop :=
  (∃ id, start.locateUnit (.ofNat id) = some (m.operation.source, .ofNat unit) ∧
    (id, m.operation.target) ∈ final.checked.program.fileUnitPlacements) ∧
  ∃ part, final.checked.parts.find? (·.file.name == m.operation.source) = some part ∧
    ∀ alias ∈ (m.members.lookup unit).getD [],
      (scan part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = spelling m alias

private def each {α : Type} {p : α → Prop} (f : ∀ a, Except String (PLift (p a))) :
    (xs : List α) → Except String (PLift (∀ a ∈ xs, p a))
  | [] => pure ⟨by simp⟩
  | a :: rest => do
    let ⟨head⟩ ← f a
    let ⟨tail⟩ ← each f rest
    return ⟨by
      intro b h
      rcases List.mem_cons.mp h with rfl | later
      · exact head
      · exact tail b later⟩

/-- Index once per tree, not once per requested ordinal. The index only
selects candidates: membership comes from the attached proof and we
recheck both the origin and target after lookup. -/
private abbrev Sites (final : GraphState) := Std.HashMap (String × FileUnitOrdinal)
  { p : UnitPlacement // p ∈ final.checked.program.fileUnitPlacements }

private def indexSites (start final : GraphState) : Sites final :=
  final.checked.program.fileUnitPlacements.attach.foldl (init := {}) fun sites item =>
    match start.locateUnit (.ofNat item.val.1) with
    | none => sites
    | some key => sites.insert key item

private def route (scan : Facts) (spelling : Move → String × String → String)
    (start final : GraphState) (sites : Sites final) (m : Move) (unit : Nat) :
    Except String (PLift (RoutedAs scan spelling start final m unit)) := do
  let key := (m.operation.source, FileUnitOrdinal.ofNat unit)
  match sites[key]? with
  | none => throw "missing selected unit at target"
  | some ⟨(id, target), placed⟩ =>
    let .isTrue hit := (inferInstance : Decidable (target = m.operation.target ∧
      start.locateUnit (.ofNat id) = some key)) | throw "wrong owner of selected unit"
    match scope : final.checked.parts.find? (·.file.name == m.operation.source) with
    | none => throw "missing original scope"
    | some part =>
      let ⟨members⟩ ← each (α := String × String) (p := fun alias =>
          (scan part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = spelling m alias)
        (fun alias => do
          if h : (scan part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = spelling m alias then
            return ⟨h⟩
          throw "accepted spelling differs from resolved alias") ((m.members.lookup unit).getD [])
      return ⟨⟨⟨id, hit.2, by rw [← hit.1]; exact placed⟩, part, scope, members⟩⟩

private def checkRoutes (scan : Facts) (display : Move → String × String → String)
    (start final : GraphState) (moves : List Move) :
    Except String (PLift (∀ m ∈ moves, ∀ u ∈ m.operation.units, RoutedAs scan display start final m u)) :=
  let sites := indexSites start final
  each (α := Move) (p := fun m => ∀ u ∈ m.operation.units, RoutedAs scan display start final m u)
    (fun m => each (route scan display start final sites m) m.operation.units) moves

private def checkFresh (state : GraphState) : Except String (PLift (Fresh state)) := do
  let ⟨clean⟩ ← each (α := GraphPart) (p := fun part => part.renames = [])
    (fun part => do
      if h : part.renames = [] then return ⟨h⟩
      throw "selection already renamed a binding") state.parts.toList
  return ⟨by
    intro i part h
    exact clean part (List.mem_iff_getElem?.mpr ⟨i, by simpa using h⟩)⟩

abbrev Routed := RoutedAs facts (fun _ alias => alias.2)

variable {sources : List (SelectorResolution.Checked input)}
  {run : Selection initial existing}
  {edits : Edits run} {tree : Readback}

structure Evidence (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing)
    {scan : Facts} {claims : RenameClaims} (edits : Names run.state scan claims) (tree : Readback) : Prop where
  covered : Covers sources run
  intent : SelectorResolution.Published sources run edits (GraphRealization.decode input edits.state tree)
  physical : GraphRealization.Realized input initial edits.state (operations run.steps.toList) tree
  safe : ∀ part ∈ edits.state.checked.parts,
    (∀ x, (scan part.file).resolved.contains x → part.renames.restore (part.renames.display x) = x) ∧
    ∀ x, (scan part.file).namedInBody.contains x → part.renames.display x = x
  baseline : LinkedInput.installTemplates initial.before initial.templates = .ok initial.installed
  exports : PreservesPublicExports initial.before.modules initial.installed edits.state.layout.installed

private theorem evidence {ps entry} {scan : Facts} {claims : RenameClaims}
    {edits : Names run.state scan claims} (initialized : GraphState.init ps entry input = .ok initial)
    (covered : Covers sources run)
    (agree : Agrees (sources.map (·.chunk)) run.moves (operations run.steps.toList) edits.state)
    (kept : SelectorResolution.retained sources run.moves = true)
    (physical : GraphRealization.Checked input initial edits.state tree)
    (fresh : Fresh run.state) :
    Evidence sources run edits tree := by
  have renamed := unguard edits.ran
  have installed := (GraphState.rename_sequence renamed).2
  have context := GraphState.applyAll_context run.ran
  refine ⟨covered, SelectorResolution.published initialized run edits agree kept physical.decoded,
    ⟨physical, ?_, ?_⟩, ?_, GraphState.init_installation initialized, ?_⟩
  · rw [edits.unchanged]
    exact GraphState.applyAll_placement initialized run.ran
  · rw [physical.decoded, installed, registry renamed]
    change LinkedInput.installTemplates edits.state.checked.program _ = _
    rw [edits.unchanged]
    exact GraphState.applyAll_installation initialized run.ran
  · intro part mem
    have h : part ∈ edits.state.parts.toList := by rwa [← GraphState.checked_parts]
    obtain ⟨i, atIndex⟩ := List.mem_iff_getElem?.mp h
    exact GraphState.rename_readback fresh renamed (i := i) (by simpa using atIndex)
  · rw [installed, ← context.1, ← context.2.1]
    exact run.state.preservesPublicExports

/-- Include provenance: an otherwise identical operation with another
owner's label is not the same accepted edit. -/
def label (r : Rename) := (r.chunk, r.owner, r.operation)

structure Sound (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing)
    (edits : Edits run) (tree : Readback) : Prop
    extends Evidence sources run edits tree where
  editsMatch : edits.kept.toList.map label = (renames run.moves).map label
  routed : ∀ m ∈ run.moves, ∀ u ∈ m.operation.units, Routed initial edits.state m u

theorem sound {ps entry} (initialized : GraphState.init ps entry input = .ok initial)
    (covered : Covers sources run)
    (agree : Agrees (sources.map (·.chunk)) run.moves (operations run.steps.toList) edits.state)
    (kept : SelectorResolution.retained sources run.moves = true)
    (physical : GraphRealization.Checked input initial edits.state tree)
    (fresh : Fresh run.state)
    (matched : edits.kept.toList.map label = (renames run.moves).map label)
    (routes : ∀ m ∈ run.moves, ∀ u ∈ m.operation.units, Routed initial edits.state m u) :
    Sound sources run edits tree :=
  ⟨evidence initialized covered agree kept physical fresh, matched, routes⟩

/-- The fully decoded boundary. No planner-supplied assignment or display
table is trusted, and neither a trace nor successful startup is required. -/
def check {ps entry} (initialized : GraphState.init ps entry input = .ok initial)
    (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing)
    (edits : Edits run) (tree : Readback) :
    Except String (PLift (Sound sources run edits tree)) := do
  let ⟨covered⟩ ← SelectorCoverage.check sources run
  let ⟨agree⟩ ← SelectorReadback.check (sources.map (·.chunk)) run.moves
    (operations run.steps.toList) edits.state
  let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained sources run.moves = true)) |
    throw "stale selector intent"
  let .isTrue matched := (inferInstance : Decidable
      (edits.kept.toList.map label = (renames run.moves).map label)) |
    throw "unexpected rename log"
  let ⟨fresh⟩ ← checkFresh run.state
  let ⟨routes⟩ ← checkRoutes facts (fun _ alias => alias.2) initial edits.state run.moves
  let ⟨physical⟩ ← GraphRealization.check input initial edits.state tree
  return ⟨sound initialized covered agree kept physical fresh matched routes⟩

/-- Claims are computed from all requests, including both sides of a
collision. -/
def requests (enabled : Bool) (moves : List Move) : List Rename :=
  if enabled then renames moves else []

abbrev Plan (run : Selection initial existing) (scan : Facts) (enabled : Bool) :=
  BatchEdits (unchanged run.state scan (renameClaims (requests enabled run.moves))) (requests enabled run.moves)

def planEdits (run : Selection initial existing) (scan : Facts) (enabled : Bool) :
    Except (Nat × RenameRefusal) (Plan run scan enabled) :=
  applyEdits (unchanged run.state scan (renameClaims (requests enabled run.moves)))
    (requests enabled run.moves)

def spelling (kept : List Rename) : Move → String × String → String :=
  let keys := Std.HashSet.ofList (kept.map fun r =>
    (r.chunk, r.owner, r.operation.module, r.operation.binding, r.operation.to))
  fun m (binding, readable) =>
    if keys.contains (m.chunk, m.owner, m.operation.target, binding, readable) then readable else binding

/-- Evidence attached to the very same staged tree and decoder result
used by the startup gate. An opaque preview earns only selector readback. -/
structure Staged (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing)
    {scan : Facts} {enabled : Bool} (plan : Plan run scan enabled)
    (tree : Readback) (actual : Except String Program) : Prop where
  covered : Covers sources run
  intent : SelectorResolution.Published sources run plan.names actual
  retained : plan.names.kept.toList = requests enabled run.moves
  decoded : input.standIns = [] →
    actual = GraphRealization.decode input plan.names.state tree ∧
    Evidence sources run plan.names tree ∧
    ∀ m ∈ run.moves, ∀ u ∈ m.operation.units,
      RoutedAs scan (spelling plan.names.kept.toList) initial plan.names.state m u

def stage {ps entry} (initialized : GraphState.init ps entry input = .ok initial)
    {scan : Facts} {enabled : Bool} (plan : Plan run scan enabled)
    (covered : Covers sources run)
    (agree : Agrees (sources.map (·.chunk)) run.moves (operations run.steps.toList) plan.names.state)
    (kept : SelectorResolution.retained sources run.moves = true)
    (tree : Readback) (actual : Except String Program) (read : actual = .ok plan.names.state.checked.program)
    (sites : input.standIns = [] → Except String (PLift (GraphRealization.Checked input initial plan.names.state tree))) :
    Except String (PLift (Staged sources run plan tree actual)) := do
  let intent := SelectorResolution.published initialized run plan.names agree kept read
  have retained : plan.names.kept.toList = requests enabled run.moves := by
    rw [plan.complete]
    rfl
  if full : input.standIns = [] then
    let ⟨physical⟩ ← sites full
    let ⟨fresh⟩ ← checkFresh run.state
    let ⟨routes⟩ ← checkRoutes scan (spelling plan.names.kept.toList) initial plan.names.state run.moves
    have checked := evidence initialized covered agree kept physical fresh
    return ⟨⟨covered, intent, retained,
      fun _ => ⟨read.trans physical.decoded.symm, checked, routes⟩⟩⟩
  else
    return ⟨⟨covered, intent, retained, fun h => False.elim (full h)⟩⟩

/-- Full selector publication reinstalls the actual CLI decoder result,
including in deployment mode, after the entire rename batch succeeds. -/
theorem Staged.installed {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled} {actual}
    (staged : Staged sources run plan tree actual)
    (full : input.standIns = []) :
    reinstall actual plan.names.state.templates =
      .ok plan.names.state.layout.installed := by
  obtain ⟨same, proof, _⟩ := staged.decoded full
  rw [same]
  exact proof.physical.installed

/-- Selector coverage and restoration for the concrete output. Unlike
a strict graph readback this certifies the files only: startup needs
separate execution evidence. A preview cannot supply the full input. -/
structure Installed (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing)
    {scan : Facts} {enabled : Bool} (plan : Plan run scan enabled)
    (tree : Readback) (actual : Except String Program) (output : Program) : Prop where
  staged : Staged sources run plan tree actual
  full : input.standIns = []
  read : reinstall actual plan.names.state.templates = .ok output

theorem Staged.files {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled} {actual}
    (staged : Staged sources run plan tree actual)
    (full : input.standIns = []) :
    Installed sources run plan tree actual plan.names.state.layout.installed :=
  ⟨staged, full, staged.installed full⟩

/-- Full placement supplies the installation equality, never the startup
witness. Only a strict report can discharge that obligation for certification. -/
theorem Installed.readback {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled}
    {actual placementOnly}
    (files : Installed sources run plan tree actual plan.names.state.layout.installed)
    (matched : placementOnly = false → MatchedStartup plan.names.state.promises plan.names.state.installed
      plan.names.state.layout.installed plan.names.state.startupDisplay) :
    plan.names.state.Readback placementOnly actual :=
  plan.names.state.readback files.staged.intent.graph.decoded files.read matched

theorem Installed.target {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled} {actual output}
    (files : Installed sources run plan tree actual output) :
    output = plan.names.state.layout.installed :=
  Except.ok.inj (files.read.symm.trans (files.staged.installed files.full))

/-- No two occurrences of a file unit, even under different owners, are possible. -/
theorem Sound.once (proof : Sound sources run edits tree) :
    (edits.state.checked.program.fileUnitPlacements.map Prod.fst).Nodup := by
  obtain ⟨_, _, unique, _, places⟩ := proof.physical.placement.owners
  exact (places.map Prod.fst).nodup_iff.mpr unique

/-- Link the reinstalled decoder result at the same world and display. A
public name still denotes the same live address, not just an equal value. -/
theorem Sound.liveCell (proof : Sound sources run edits tree)
    {output : Program}
    (read : reinstall (GraphRealization.decode input edits.state tree) edits.state.templates = .ok output)
    {w : World} {display : Display} (before : LinkedBehavior.CheckedLink initial.installed w display)
    (after : LinkedBehavior.CheckedLink output w display)
    {original : CoreJS.Module} (member : original ∈ initial.before.modules)
    {cells : EntryExports.Bindings} (resolved : EntryExports.resolve original.name before.linked = .ok cells)
    {name : Name} {cell : Addr} (exported : (name, cell) ∈ cells) :
    ∃ published, EntryExports.resolve original.name after.linked = .ok published ∧ (name, cell) ∈ published := by
  rw [proof.physical.installed] at read
  cases read
  obtain ⟨published, result, same⟩ := proof.exports before after original member cells resolved
  exact ⟨published, result, same.mem_iff.mp exported⟩

/-- Resolved names in one lexical scope cannot capture each other. -/
theorem Sound.injective (proof : Sound sources run edits tree)
    {part : GraphPart} (member : part ∈ edits.state.checked.parts)
    {x y : String} (hx : (facts part.file).resolved.contains x) (hy : (facts part.file).resolved.contains y)
    (same : part.renames.display x = part.renames.display y) : x = y := by
  have restore := (proof.safe part member).1
  exact (restore x hx).symm.trans ((congrArg part.renames.restore same).trans (restore y hy))

/-- From one accepted authored pin, recover its unique declaration, physical
file slot, requested spelling and restored identity. No caller-supplied
assignment, unit ID, module, statement or name map is needed. -/
theorem Staged.pin {scan : Facts} {enabled : Bool} {plan : Plan run scan enabled} {actual}
    (staged : Staged sources run plan tree actual) (full : input.standIns = [])
    {source : SelectorResolution.Checked input} (present : source ∈ sources)
    {pin : SelectorResolution.Pin} (direct : pin ∈ SelectorResolution.pins source.modules)
    {move : Move} (accepted : move ∈ run.moves)
    (chunk : move.chunk = source.chunk.chunk) (owner : move.owner = pin.owner) :
    let shown := spelling (requests enabled run.moves) move (pin.binding, pin.readable)
    ∃ ordinal id part rank raw physical logical site,
      (SelectorResolution.declarations input source.chunk.file).getD pin.binding [] = [ordinal] ∧
      initial.locateUnit (.ofNat id) = some (source.chunk.file, .ofNat ordinal) ∧
      ordinal ∈ move.operation.units ∧ (pin.binding, pin.readable) ∈ (move.members.lookup ordinal).getD [] ∧
      move.operation.target = moduleTarget source.chunk.file source.chunk.chunk pin.owner ∧
      plan.names.state.checked.parts.find? (·.file.name == source.chunk.file) = some part ∧
      part.renames.display pin.binding = shown ∧ part.renames.restore shown = pin.binding ∧
      tree.files.get? move.operation.target = some raw ∧ ESTreeUnits.nodes raw = .ok physical ∧
      ESTreeUnits.nodes (GraphRealization.restore plan.names.state move.operation.target raw) = .ok logical ∧
      GraphRealization.Located initial plan.names.state move.operation.target physical logical
        (LinkedInput.executableSlots physical) id rank site := by
  obtain ⟨_, proof, routes⟩ := staged.decoded full
  rw [staged.retained] at routes
  obtain ⟨ordinal, decl, _, _, src, target, member, alias, _⟩ :=
    proof.intent.selected present direct accepted chunk owner
  obtain ⟨⟨id, origin, placed⟩, part, scope, aliases⟩ := routes move accepted ordinal member
  obtain ⟨resolved, display⟩ := aliases _ alias
  have restore := (proof.safe part (List.mem_of_find?_eq_some scope)).1 _ resolved
  change part.renames.restore (part.renames.display pin.binding) = pin.binding at restore
  change part.renames.display pin.binding = spelling (requests enabled run.moves) move (pin.binding, pin.readable) at display
  rw [display] at restore
  rw [src] at origin scope
  obtain ⟨assignment, replayed, _, _, perm⟩ := proof.physical.placement.owners
  obtain ⟨m, inFiles, inBody⟩ := List.mem_flatMap.mp placed
  obtain ⟨⟨n, stmt⟩, body, equal⟩ := List.mem_map.mp inBody
  have eq : n = id := congrArg Prod.fst equal
  subst n
  have original := proof.physical.placement.units.mem_iff.mp
    (List.mem_flatMap.mpr ⟨m, (List.mem_filter.mp inFiles).1, body⟩)
  obtain ⟨_, _, _, rank, raw, physical, logical, site, _, read, shown, restored, located⟩ :=
    proof.physical.atOwner replayed (perm.mem_iff.mp placed) original
  exact ⟨ordinal, id, part, rank, raw, physical, logical, site, decl, origin, member, alias, target, scope, display,
    restore, read, shown, restored, located⟩

end EsmSplit.Approaches.Operations.SelectorRealization

end
