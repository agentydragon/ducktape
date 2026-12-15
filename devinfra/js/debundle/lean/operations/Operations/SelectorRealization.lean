module

public import Operations.GraphRealization
public import Operations.SelectorCoverage

public section

namespace EsmSplit.Approaches.Operations.SelectorRealization

open CoreJS ModuleFiles Resolved SelectorReadback SelectorCoverage

variable {initial : GraphState} {existing : List String} {mode : Bool} {input : GraphInput}

/-- Require real source scans and collision claims from precisely the retained owners.
A keep-going move subset can have fewer aliases than the original attempt. -/
def facts (file : GraphModule) := RenameFacts.ofNodes file.nodes

abbrev Edits (run : Selection initial existing mode) :=
  Names run.state facts (renameClaims (renames run.moves))

def edit (run : Selection initial existing mode) : Except RenameRefusal (Edits run) :=
  (renames run.moves).foldlM Names.push (unchanged run.state facts _)

/-- Remove the duplicate-claim guard only *after* it succeeded. -/
private theorem unguard {claims : RenameClaims} {start final : GraphState} {requests : List Rename}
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

private theorem registry {start final : GraphState} {requests : List RenameOperation}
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
def Routed (start final : GraphState) (m : Move) (unit : Nat) : Prop :=
  (∃ id, start.locateUnit (.ofNat id) = some (m.operation.source, .ofNat unit) ∧
    (id, m.operation.target) ∈ final.checked.program.fileUnitPlacements) ∧
  ∃ part, final.checked.parts.find? (·.file.name == m.operation.source) = some part ∧
    ∀ alias ∈ (m.members.lookup unit).getD [],
      (facts part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = alias.2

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

private def route (start final : GraphState) (m : Move) (unit : Nat) :
    Except String (PLift (Routed start final m unit)) := do
  let entries := final.checked.program.fileUnitPlacements
  let atTarget (p : UnitPlacement) := p.2 = m.operation.target ∧
    start.locateUnit (.ofNat p.1) = some (m.operation.source, FileUnitOrdinal.ofNat unit)
  match found : entries.find? (fun p => decide (atTarget p)) with
  | none => throw "missing selected unit at target"
  | some (id, target) =>
    have took := List.find?_some found
    have hit : atTarget (id, target) := of_decide_eq_true took
    have same : target = m.operation.target := hit.1
    match scope : final.checked.parts.find? (·.file.name == m.operation.source) with
    | none => throw "missing original scope"
    | some part =>
      let ⟨members⟩ ← each (α := String × String) (p := fun alias =>
          (facts part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = alias.2)
        (fun alias => do
          if h : (facts part.file).resolved.contains alias.1 ∧ part.renames.display alias.1 = alias.2 then
            return ⟨h⟩
          throw "accepted spelling differs from resolved alias") ((m.members.lookup unit).getD [])
      return ⟨⟨⟨id, hit.2, by rw [← same]; exact List.mem_of_find?_eq_some found⟩, part, scope, members⟩⟩

variable {sources : List (SelectorResolution.Checked input)} {excluded : List ChunkOwner}
  {attempts : List Move} {run : Selection initial existing mode} {failed : Refusals run}
  {edits : Edits run} {tree : Readback}

structure Sound (sources : List (SelectorResolution.Checked input)) (excluded : List ChunkOwner)
    (attempts : List Move) (run : Selection initial existing mode) (failed : Refusals run)
    (edits : Edits run) (tree : Readback) : Prop where
  covered : Covers sources excluded attempts run failed
  intent : SelectorResolution.Published sources run edits (GraphRealization.decode input edits.state tree)
  physical : GraphRealization.Realized input initial edits.state (operations mode run.steps.toList) tree
  editsMatch : edits.kept.toList.map (·.operation) = (renames run.moves).map (·.operation)
  routed : ∀ m ∈ run.moves, ∀ u ∈ m.operation.units, Routed initial edits.state m u
  safe : ∀ part ∈ edits.state.checked.parts,
    (∀ x, (facts part.file).resolved.contains x → part.renames.restore (part.renames.display x) = x) ∧
    ∀ x, (facts part.file).namedInBody.contains x → part.renames.display x = x
  baseline : LinkedInput.installTemplates initial.before initial.templates = .ok initial.installed
  exports : PreservesPublicExports initial.before.modules initial.installed edits.state.layout.installed

theorem sound {ps entry} (initialized : GraphState.init ps entry input = .ok initial)
    (covered : Covers sources excluded attempts run failed)
    (agree : Agrees (sources.map (·.chunk)) run.moves (operations mode run.steps.toList) edits.state)
    (kept : SelectorResolution.retained sources run.moves = true)
    (physical : GraphRealization.Checked input initial edits.state tree)
    (fresh : Fresh run.state)
    (matched : edits.kept.toList.map (·.operation) = (renames run.moves).map (·.operation))
    (routes : ∀ m ∈ run.moves, ∀ u ∈ m.operation.units, Routed initial edits.state m u) :
    Sound sources excluded attempts run failed edits tree := by
  have renamed := unguard edits.ran
  have installed := (GraphState.rename_sequence renamed).2
  have context := GraphState.applyAll_context run.ran
  refine ⟨covered, SelectorResolution.published initialized run edits agree kept physical.decoded,
    ⟨physical, ?_, ?_⟩, matched, routes, ?_, GraphState.init_installation initialized, ?_⟩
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

/-- The fully decoded boundary. No planner-supplied assignment or display
table is trusted, and neither a trace nor successful startup is required. -/
def check {ps entry} (initialized : GraphState.init ps entry input = .ok initial)
    (sources : List (SelectorResolution.Checked input)) (excluded : List ChunkOwner)
    (attempts : List Move) (run : Selection initial existing mode) (failed : Refusals run)
    (edits : Edits run) (tree : Readback) :
    Except String (PLift (Sound sources excluded attempts run failed edits tree)) := do
  let ⟨covered⟩ ← SelectorCoverage.check sources excluded attempts run failed
  let ⟨agree⟩ ← SelectorReadback.check (sources.map (·.chunk)) run.moves
    (operations mode run.steps.toList) edits.state
  let .isTrue kept := (inferInstance : Decidable (SelectorResolution.retained sources run.moves = true)) |
    throw "stale selector intent"
  let .isTrue matched := (inferInstance : Decidable
      (edits.kept.toList.map (·.operation) = (renames run.moves).map (·.operation))) |
    throw "unexpected rename log"
  let ⟨clean⟩ ← each (α := GraphPart) (p := fun part => part.renames = [])
    (fun part => do
      if h : part.renames = [] then return ⟨h⟩
      throw "selection already renamed a binding") run.state.parts.toList
  let ⟨routes⟩ ← each (α := Move) (p := fun m =>
    ∀ u ∈ m.operation.units, Routed initial edits.state m u)
    (fun m => each (route initial edits.state m) m.operation.units) run.moves
  let ⟨physical⟩ ← GraphRealization.check input initial edits.state tree
  return ⟨sound initialized covered agree kept physical (by
    intro i part h
    exact clean part (List.mem_iff_getElem?.mpr ⟨i, by simpa using h⟩)) matched routes⟩


/-- No two occurrences of a file unit, even under different owners, are possible. -/
theorem Sound.once (proof : Sound sources excluded attempts run failed edits tree) :
    (edits.state.checked.program.fileUnitPlacements.map Prod.fst).Nodup := by
  obtain ⟨_, _, unique, _, places⟩ := proof.physical.placement.owners
  exact (places.map Prod.fst).nodup_iff.mpr unique

/-- Link the reinstalled decoder result at the same world and display. A
public name still denotes the same live address, not just an equal value. -/
theorem Sound.liveCell (proof : Sound sources excluded attempts run failed edits tree)
    {output : Program}
    (read : (GraphRealization.decode input edits.state tree >>=
      (LinkedInput.installTemplates · edits.state.templates)) = .ok output)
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
theorem Sound.injective (proof : Sound sources excluded attempts run failed edits tree)
    {part : GraphPart} (member : part ∈ edits.state.checked.parts)
    {x y : String} (hx : (facts part.file).resolved.contains x) (hy : (facts part.file).resolved.contains y)
    (same : part.renames.display x = part.renames.display y) : x = y := by
  have restore := (proof.safe part member).1
  exact (restore x hx).symm.trans ((congrArg part.renames.restore same).trans (restore y hy))

theorem Sound.noLeak (proof : Sound sources excluded attempts run failed edits tree)
    {m : Move} (refused : m ∈ failed.moves) : key m ∉ run.moves.map key := by
  intro published
  exact (List.nodup_append.mp proof.covered.owners.unique).2.2 _ (List.mem_map_of_mem refused) _ published rfl

/-- From one accepted authored pin, recover its unique declaration, physical
file slot, requested spelling and restored identity. No caller-supplied
assignment, unit ID, module, statement or name map is needed. -/
theorem Sound.pin (proof : Sound sources excluded attempts run failed edits tree)
    {source : SelectorResolution.Checked input} (present : source ∈ sources)
    {pin : SelectorResolution.Pin} (direct : pin ∈ SelectorResolution.pins source.modules)
    {move : Move} (accepted : move ∈ run.moves)
    (chunk : move.chunk = source.chunk.chunk) (owner : move.owner = pin.owner) :
    ∃ ordinal id part rank raw physical logical site,
      (SelectorResolution.declarations input source.chunk.file).getD pin.binding [] = [ordinal] ∧
      initial.locateUnit (.ofNat id) = some (source.chunk.file, .ofNat ordinal) ∧
      move.operation.target = moduleTarget source.chunk.file source.chunk.chunk pin.owner ∧
      edits.state.checked.parts.find? (·.file.name == source.chunk.file) = some part ∧
      part.renames.display pin.binding = pin.readable ∧ part.renames.restore pin.readable = pin.binding ∧
      tree.files.get? move.operation.target = some raw ∧ ESTreeUnits.nodes raw = .ok physical ∧
      ESTreeUnits.nodes (GraphRealization.restore edits.state move.operation.target raw) = .ok logical ∧
      GraphRealization.Located initial edits.state move.operation.target physical logical
        (LinkedInput.executableSlots physical) id rank site := by
  obtain ⟨ordinal, decl, _, _, src, target, member, alias, _⟩ :=
    proof.intent.selected present direct accepted chunk owner
  obtain ⟨⟨id, origin, placed⟩, part, scope, aliases⟩ := proof.routed move accepted ordinal member
  obtain ⟨resolved, display⟩ := aliases _ alias
  have restore := (proof.safe part (List.mem_of_find?_eq_some scope)).1 _ resolved
  change part.renames.restore (part.renames.display pin.binding) = pin.binding at restore
  change part.renames.display pin.binding = pin.readable at display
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
  exact ⟨ordinal, id, part, rank, raw, physical, logical, site, decl, origin, target, scope, display,
    restore, read, shown, restored, located⟩

end EsmSplit.Approaches.Operations.SelectorRealization

end
