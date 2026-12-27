module

public import Checker.Graph.RenameState
public import Checker.Refusal.Basic
public import Checker.Refusal.Evidence
import CoreJS.Split.Program

public section

open Debundle.Request

/-! Plan and certify one complete declared layout. -/

namespace Debundle.Checker

open CoreJS CoreJS.LinkedBehavior

/-- A layout refusal. `units` are graph-wide (`exportUnits`). -/
private structure Refused where
  reason : String
  units : List GraphUnitId := []
  exportMismatch : Bool := false
  backEdges : List BackEdge := []
  scheduleFailure : Option ScheduleFailure := none

private def Refused.toRefusal (refused : Refused) (kind : RefusalKind) : Refusal :=
  { reason := refused.reason, kind := if refused.exportMismatch then .publicExports else kind
    backEdges := refused.backEdges, scheduleFailure := refused.scheduleFailure }

/-- The units an export mismatch of `original` implicates: those declaring a
public binding whose cell differs, and, for a public name only `after` has
(a binding left behind for a new module to import), the units elsewhere that read it. -/
private def exportUnits (original : CoreJS.Module) (after : Program) (a b : EntryExports.Bindings) : List GraphUnitId :=
  let differs := (a.filter fun (name, cell) => b.lookup name != some cell).map (·.1)
  let extra := (b.filter fun (name, _) => (a.lookup name).isNone).map (·.1)
  let locals := original.exports.filterMap fun binding =>
    if differs.contains binding.publicName then some binding.localName else none
  let exported := ((after.find original.name).map (·.exports)).getD []
  let glue := exported.filterMap fun binding =>
    if extra.contains binding.publicName then some binding.localName else none
  let readers := after.modules.flatMap fun m =>
    if m.name == original.name then [] else
      m.body.filterMap fun (id, stmt) => if stmt.free.any glue.contains then some id else none
  (readers ++ original.body.filterMap fun (id, stmt) =>
    if stmt.bindings.any (locals.contains ·.1) then some id else none).map GraphUnitId.ofNat

/-- The back edges behind the public names only `b` has. -/
private def backEdges (parts : Array GraphPart) (original : CoreJS.Module) (after : Program)
    (a b : EntryExports.Bindings) : List BackEdge :=
  let localUnit (module : String) (id : Nat) : Option FileUnitOrdinal := do
    let part ← parts.find? (·.modules.any (·.name == module))
    (GraphUnitId.ofNat id).localOrdinal part.base part.file.nodes.size
  let kept := after.find original.name
  let exported := (kept.map (·.exports)).getD []
  (b.filter fun (name, _) => (a.lookup name).isNone).filterMap fun (publicName, _) => do
    let binding ← (exported.find? (·.publicName == publicName)).map (·.localName)
    let declaring := ((kept.map (·.body)).getD []).filterMap fun (id, stmt) => do
      if stmt.bindings.any (·.1 == binding) then do
        let ordinal ← localUnit original.name id
        some ordinal
      else none
    if declaring.isEmpty then none else do
      -- Only modules that import the new public name read it: other modules'
      -- free names are their own bindings, whatever their spelling.
      let readers := after.modules.filterMap fun m => do
        let locals := (m.imports.filter (·.source == original.name)).flatMap fun req =>
          (req.names.filter (·.imported == publicName)).map (·.localName)
        if locals.isEmpty then none else
          match m.body.filterMap fun (id, stmt) => do
              if stmt.free.any locals.contains then do
                let ordinal ← localUnit m.name id
                some ordinal
              else none with
          | [] => none
          | units => some (m.name, units)
      return { module := original.name, publicName, binding, declaring, readers }

private def named (result : Except String α) : Except Refused α :=
  result.mapError fun reason => { reason }

private def checkedExportCells (resolution : Except String EntryExports.Bindings) :
    Except Refused { cells // resolution = .ok cells } :=
  match resolution with
  | .ok cells => .ok ⟨cells, rfl⟩
  | .error reason => .error { reason }

/-- Recover the entry cells from the schedule proof on this exact link. -/
private theorem resolvedEntry {p : Program} {cells : EntryExports.Bindings}
    (link : CheckedLink p World.probe []) (found : exports World.probe p = some cells) :
    EntryExports.resolve p.entry link.linked = .ok cells := by
  rw [exports, link.equation, readExports] at found
  cases h : EntryExports.resolve p.entry link.linked <;> simp [h, Except.toOption] at found
  rw [found]

/-- Check the remaining original namespaces in order and retain both resolutions
and their permutation. Generated modules are outside this comparison. -/
private def checkPublicExports (parts : Array GraphPart) (candidate : Program)
    (before after : List (CoreJS.Module × Env)) : (originals : List CoreJS.Module) →
    Except Refused (PLift (∀ original ∈ originals, ∃ a b,
      EntryExports.resolve original.name before = .ok a ∧
      EntryExports.resolve original.name after = .ok b ∧ a.Perm b))
  | [] => .ok ⟨by simp⟩
  | original :: rest => do
    let ⟨a, ha⟩ ← checkedExportCells (EntryExports.resolve original.name before)
    let ⟨b, hb⟩ ← checkedExportCells (EntryExports.resolve original.name after)
    if same : a.Perm b then
      let ⟨tail⟩ ← checkPublicExports parts candidate before after rest
      return ⟨by
        intro m hm
        rcases List.mem_cons.mp hm with rfl | hm
        · exact ⟨a, b, ha, hb, same⟩
        · exact tail m hm⟩
    else
      throw { reason := s!"{original.name}: {EntryExports.mismatch a b}"
              exportMismatch := true
              units := exportUnits original candidate a b
              backEdges := backEdges parts original candidate a b }

/-- IDs index the original graph's flattened nodes, independently of evaluation
order. A comma-separated declaration shares one statement span across units;
use the individual declarator. Synthetic units have no source range. -/
def unitRange (nodes : Array ESTree.TopLevel) (id : Nat) : Option (Nat × Nat) := do
  let node ← nodes[id]?
  let span := match ESTree.Units.declarators node with
    | #[d] => d.span <|> node.span
    | _ => node.span
  span.map fun s => (s.start, s.stop)

/-- One settled attempt. Its link says nothing yet about the order of its statements. -/
private structure PreparedLayout (state : LinkedGraph) where
  parts : Array GraphPart
  program : Program
  moves : List MoveOperation
  candidate : Program
  pair : CheckedProbePair state.installed candidate

private def LinkedGraph.beforeMotion (state : LinkedGraph) (parts : Array GraphPart) (moves : List MoveOperation) :
    Except Refused (PreparedLayout state) := do
  let after := state.together parts
  named (checkGraph after)
  let ⟨_⟩ ← named (PlacementIntent.check state.before state.widths moves after)
  let candidate ← named (LinkedInput.installTemplates after state.templates)
  -- `checkProbePair state.installed candidate`, with the original side shared.
  let pair : CheckedProbePair state.installed candidate :=
    ⟨state.originalLink, ← named ((checkLinkCached candidate state.bindings.get).mapError ("candidate linker: " ++ ·))⟩
  return ⟨parts, after, moves, candidate, pair⟩

private def PreparedLayout.checkExports {state : LinkedGraph} (prep : PreparedLayout state)
    (entryExports : SameExports state.installed prep.candidate) :
    Except Refused (PLift (PreservesPublicExports state.before.modules state.installed prep.candidate)) := do
  let candidate := prep.candidate
  let pair := prep.pair
  -- The comparison of the two orders already covers the entry.
  -- Reuse it only when both installations name this original module as entry.
  let others := state.before.modules.filter fun m =>
    decide (¬ (m.name = state.installed.entry ∧ m.name = candidate.entry))
  let ⟨matched⟩ ← checkPublicExports prep.parts prep.program pair.before.linked pair.after.linked others
  return ⟨by
    intro w display sourceLink candidateLink m hm cells resolved
    have beforeScopes : sourceLink.linked = pair.before.linked :=
      linkedScopes_eq sourceLink (pair.before.forWorld w display)
    have afterScopes : candidateLink.linked = pair.after.linked :=
      linkedScopes_eq candidateLink (pair.after.forWorld w display)
    rw [beforeScopes] at resolved
    rw [afterScopes]
    by_cases entry : m.name = state.installed.entry ∧ m.name = candidate.entry
    · obtain ⟨a, b, ha, hb, same⟩ := entryExports World.probe
      rw [entry.1, resolvedEntry pair.before ha] at resolved
      cases resolved
      exact ⟨b, by rw [entry.2]; exact resolvedEntry pair.after hb, same⟩
    have other : m ∈ others := List.mem_filter.mpr ⟨hm, by simpa only [decide_eq_true_eq] using entry⟩
    obtain ⟨a, b, ha, hb, same⟩ := matched m other
    rw [ha] at resolved
    cases resolved
    exact ⟨b, hb, same⟩⟩

private def PreparedLayout.finish {state : LinkedGraph} (prep : PreparedLayout state) :
    Except Refused (CheckedLayout state.promises state.installed state.before.modules) := do
  let pair := prep.pair
  let ⟨promised, ⟨same⟩⟩ ← (Relational.certify state.promises pair).mapError fun refusal =>
    let failure := ScheduleFailure.locate refusal state.installed prep.candidate
      (unitsOf pair.before.linked) (unitsOf pair.after.linked) (unitRange state.nodes)
    let stops := (refusal.left.toList ++ refusal.right.toList).map (·.id)
    let missing := Relational.missingLines? state.promises pair.before.ready
      ((unitsOf pair.before.linked).filter (!·.stmt.inert)) (if stops.isEmpty then refusal.units else stops)
    let hint := (missing.map fun lines => s!" The checker could follow it if the spec's `host` section had {lines.text}. \
      Add that only if it is true of every host that runs the program.").getD ""
    -- The public names may differ as well, which the caller can act on first.
    let changes := state.before.modules.filterMap fun original =>
      let resolve := (EntryExports.resolve original.name ·)
      match resolve pair.before.linked, resolve pair.after.linked with
      | .ok a, .ok b =>
        if a.Perm b then none else some (backEdges prep.parts original prep.program a b)
      | _, _ => none
    ({ reason := refusal.explain state.describeUnit ++ hint, units := refusal.units.map GraphUnitId.ofNat
       exportMismatch := !changes.isEmpty, backEdges := changes.flatten
       scheduleFailure := some { failure with missing } } : Refused)
  let ⟨publicExports⟩ ← prep.checkExports same.exported
  return { installed := prep.candidate, link := pair.after, moves := prep.moves, promised, same, publicExports }

/-- Check the layout `parts` against the original graph: how both start up
and every original module's public live cells. A refusal names graph-wide units. -/
private def LinkedGraph.check (state : LinkedGraph) (parts : Array GraphPart) (moves : List MoveOperation) :
    Except Refused (CheckedLayout state.promises state.installed state.before.modules) := do
  let prep ← state.beforeMotion parts moves
  prep.finish

private theorem LinkedGraph.beforeMotion_checked {state : LinkedGraph} {parts moves prep}
    (prepared : state.beforeMotion parts moves = .ok prep) :
    LinkedInput.installTemplates (state.together parts) state.templates = .ok prep.candidate ∧
    PlacementIntent.Realizes state.before state.widths prep.moves (state.together parts) ∧
    prep.moves = moves ∧ prep.parts = parts ∧ prep.program = state.together parts := by
  simp only [LinkedGraph.beforeMotion, named, bind, Except.bind, pure, Except.pure] at prepared
  repeat' first | contradiction | split at prepared
  cases prepared
  refine ⟨?_, ‹PLift (PlacementIntent.Realizes ..)›.down, rfl, rfl, rfl⟩
  apply of_mapError_ok
  assumption

private theorem LinkedGraph.check_installed {state : LinkedGraph} {parts moves layout}
    (accepted : state.check parts moves = .ok layout) :
    ({ toGraphView := { state.toGraphView with parts }, layout } : GraphState).Installed ∧ layout.moves = moves := by
  cases h : state.beforeMotion parts moves with
  | error => simp [LinkedGraph.check, h, bind, Except.bind] at accepted
  | ok prep =>
    obtain ⟨installed, placed, requested, _⟩ := beforeMotion_checked h
    simp only [LinkedGraph.check, h, PreparedLayout.finish, bind, Except.bind, pure, Except.pure] at accepted
    repeat' first | contradiction | split at accepted
    cases accepted
    exact ⟨⟨installed, placed⟩, requested⟩

/-- Name the original file a refusal comes from unless the request names it as its source. -/
private def inFile (part : GraphPart) (request : MoveOperation) (why : String) : String :=
  if part.file.name == request.source then why else s!"{part.file.name}: {why}"

private def LinkedGraph.validateTarget (state : LinkedGraph) (existing : List String)
    (taken : String → Bool) (request : MoveOperation) : Except String Unit := do
  SplitPlan.validateModulePaths [request.target]
  unless request.target.endsWith ".mjs" do throw "expected an .mjs graph output module"
  if taken request.target then
    throw s!"the operation target `{request.target}` must be a new module"
  state.uses.checkTarget existing request.target

/-- Declare the final import lists of the original modules. -/
private def declare (parts : Array GraphPart) (imports : List (String × List String)) :
    Except String (Array GraphPart) :=
  imports.foldlM (init := parts) fun parts (module, order) => do
    let some index := parts.findIdx? (·.file.name == module)
      | throw s!"imports: `{module}` does not name a module that exists before the batch"
    return parts.modify index fun part => { part with declared := part.declared.insert module order }

/-- Build each declared module's imports from its list, in order, a bare import for each entry
it does not read. Refuse, never repair, a list that does not fit the layout: one that omits a
dependency, repeats an entry, lists the module itself, or names no current module. Runs on
the planned layout before `LinkedGraph.check`; inside a batch, a list may name a later target. -/
private def LinkedGraph.settle (state : LinkedGraph) (parts : Array GraphPart) :
    Except Refused (Array GraphPart) := do
  let names := Std.HashSet.ofList ((state.together parts).modules.map (·.name))
  parts.mapM fun part => do
    if part.declared.isEmpty then return part
    let modules ← part.modules.mapM fun m => do
      let some order := part.declared[m.name]? | return m
      -- Scan backwards to preserve the earliest repeated entry (a,b,b,a → a).
      let mut listed : Std.HashSet String := {}
      let mut duplicate := none
      for source in order.reverse do
        if listed.contains source then duplicate := some source
        listed := listed.insert source
      if let some entry := duplicate then
        throw { reason := s!"{m.name}: imports: {entry} is listed more than once" }
      if listed.contains m.name then
        throw { reason := s!"{m.name}: imports: lists the module itself" }
      -- Named imports, and an original module's own side-effect imports, are dependencies.
      -- Other bare imports only order the module, so a list may drop them.
      let required := m.imports.filter fun req =>
        !req.names.isEmpty || (m.name == part.file.name && part.original.imports.any (·.source == req.source))
      let mut missing := []
      for source in (required.map (·.source)).eraseDups do
        unless listed.contains source do
          let locals := (required.filter (·.source == source)).flatMap fun req => req.names.map (·.localName)
          let readers := m.body.filterMap fun (id, stmt) => if stmt.free.any locals.contains then some id else none
          let readerOrdinals ← readers.mapM fun id => do
            let some ordinal := (GraphUnitId.ofNat id).localOrdinal part.base part.file.nodes.size
              | throw { reason := s!"{m.name}: graph unit {id} is outside module base {part.base.toNat} and its {part.file.nodes.size} source units",
                        units := [GraphUnitId.ofNat id] }
            return ordinal.toNat
          let why := if locals.isEmpty then "a side-effect import of the original module"
            else s!"read by units {readerOrdinals}"
          missing := missing ++ [(source, why, readers)]
      if !missing.isEmpty then
        let details := missing.map fun (source, why, _) => s!"imports: missing {source} ({why})"
        let units := (missing.flatMap fun (_, _, readers) => readers.map GraphUnitId.ofNat).eraseDups
        throw { reason := s!"{m.name}: {String.intercalate "; " details}", units }
      for entry in order do
        unless names.contains entry do
          throw { reason := s!"{m.name}: imports: {entry} is not moved" }
      let imports := order.flatMap fun source =>
        match m.imports.filter fun req => req.source == source && !req.names.isEmpty with
        | [] => [⟨source, []⟩]
        | named => named
      if part.standIn && imports != part.original.imports then
        throw { reason := s!"{m.name}: cannot rewrite the imports of an opaque stand-in" }
      return { m with imports }
    return { part with modules }

private abbrev BatchPlan := Array GraphPart × List (List GraphUnitId)

private def planningError (k : Nat) (why : String) : Refusal :=
  { reason := s!"move {k}: {why}", implicated := some [k], planned := true }

/-- Validate in authored creation order, then construct each touched file in
source order. An import can refer to a later target in this layout. -/
private def LinkedGraph.planDeclared (state : LinkedGraph) (parts : Array GraphPart)
    (existing : List String) (moves : List MoveOperation) : Except Refusal BatchPlan := do
  let owners := Std.HashMap.ofList (parts.toList.map fun part => (part.file.name, part))
  let mut taken := Std.HashSet.ofList owners.keys
  let mut drafts : Std.HashMap String DeclaredPart := {}
  let mut selected := #[]
  for (r, i) in moves.zipIdx do
    let err := planningError (i + 1)
    (state.validateTarget existing taken.contains r).mapError err
    let some part := owners[r.source]? | throw (err s!"the operation source `{r.source}` does not name a current module")
    if part.standIn then throw (err s!"the operation source `{r.source}` was read as an opaque stand-in")
    unless part.declared.contains r.source do throw (err s!"{r.source}: missing declared imports")
    let draft := drafts.getD r.source {}
    let next ← (draft.select part (i + 1) r).mapError fun why => err (inFile part r why)
    drafts := drafts.insert part.file.name next
    taken := taken.insert r.target
    selected := selected.push (r.units.map fun id => GraphUnitId.forOrdinal part.base (FileUnitOrdinal.ofNat id))
  let result ← parts.mapM fun part => do
    let some draft := drafts[part.file.name]? | return part
    (part.finishDeclared draft).mapError fun why =>
      match draft.requests.toList with
      | [(k, request)] => planningError k (inFile part request why)
      | requests => { reason := s!"{part.file.name}: {why}", implicated := some (requests.map Prod.fst) : Refusal }
  return (result, selected.toList)

private def batchRefusal (selected : List (List GraphUnitId)) (kind : RefusalKind)
    (refused : Refused) : Refusal :=
  let implicated := (selected.zipIdx.filter fun (units, _) => units.any refused.units.contains).map (·.2 + 1)
  { refused.toRefusal kind with implicated := if implicated.isEmpty then none else some implicated }

private def checkRows (imports : List (String × List String)) : Except Refusal Unit := do
  let mut seen : Std.HashSet String := {}
  for (name, _) in imports do
    if seen.contains name then throw (Refusal.ofReason s!"{name}: duplicate imports row")
    seen := seen.insert name

/-- Select original ordinals from each input, then build each
affected file once and check its final request lists. -/
private def LinkedGraph.planBatch (state : LinkedGraph) (parts : Array GraphPart) (existing : List String)
    (moves : List MoveOperation) (imports : List (String × List String)) :
    Except Refusal BatchPlan := do
  checkRows imports
  let declared ← (declare parts imports).mapError Refusal.ofReason
  let (planned, selected) ← state.planDeclared declared existing moves
  let settled ← (state.settle planned).mapError (batchRefusal selected .importList)
  return (settled, selected)

/-- Check the single layout after all imports have been settled. -/
def LinkedGraph.applyLayout (state : LinkedGraph) (layout : Layout) (existing : List String) :
    Except Refusal GraphState := do
  let (parts, selected) ← state.planBatch state.parts existing layout.moves layout.imports
  let checked ← (state.check parts layout.moves).mapError (batchRefusal selected .other)
  return { toGraphView := { state.toGraphView with parts }, layout := checked }

private theorem mapM_sources {ε : Type} {f : GraphPart → Except ε GraphPart} {parts output : Array GraphPart}
    (done : parts.mapM f = .ok output)
    (same : ∀ p q, f p = .ok q →
      (q.file.name, q.original, q.standIn) = (p.file.name, p.original, p.standIn)) :
    sourceRows output = sourceRows parts := by
  have result : parts.toList.mapM f = .ok output.toList := by rw [← Array.toList_mapM, done]; rfl
  unfold sourceRows
  generalize parts.toList = xs, output.toList = ys at *
  induction xs generalizing ys with
  | nil => cases result; rfl
  | cons x xs ih =>
    cases h : f x with
    | error => simp [List.mapM_cons, h, bind, Except.bind] at result
    | ok y =>
      cases rest : xs.mapM f <;> simp only [List.mapM_cons, h, rest, bind, Except.bind, pure, Except.pure] at result
      · contradiction
      · cases result
        simp only [List.map_cons, same x y h, ih _ rest]

private theorem LinkedGraph.settle_sources {state : LinkedGraph} {parts output}
    (settled : state.settle parts = .ok output) : sourceRows output = sourceRows parts := by
  unfold LinkedGraph.settle at settled
  refine mapM_sources settled ?_
  intro p q h
  simp only [bind, Except.bind, pure, Except.pure] at h
  repeat' first | contradiction | split at h
  all_goals cases h; rfl

private theorem declare_sources {parts result imports} (done : declare parts imports = .ok result) :
    sourceRows result = sourceRows parts := by
  unfold declare at done
  induction imports generalizing parts with
  | nil => cases done; rfl
  | cons item rest ih =>
    obtain ⟨moduleName, order⟩ := item
    simp only [List.foldlM_cons, bind, Except.bind, pure, Except.pure] at done
    split at done <;> try contradiction
    rename_i result
    split at result <;> try contradiction
    cases result
    rw [ih done]
    rename_i index _
    by_cases bound : index < parts.size
    · have atIndex : parts[index]? = some parts[index] := by simp [bound]
      have same := sourceRows_set (part := { parts[index] with
        declared := parts[index].declared.insert moduleName order }) atIndex rfl
      simpa [Array.modify, Array.modifyM, Array.set!, Array.setIfInBounds, bound] using same
    · simp [Array.modify, Array.modifyM, bound]

private theorem LinkedGraph.planDeclared_sources {state : LinkedGraph} {parts existing moves planned}
    (done : state.planDeclared parts existing moves = .ok planned) :
    sourceRows planned.1 = sourceRows parts := by
  simp only [LinkedGraph.planDeclared, bind, Except.bind, pure, Except.pure] at done
  repeat' first | contradiction | split at done
  cases done
  apply mapM_sources (by assumption)
  intro p q h
  split at h
  · exact GraphPart.finishDeclared_source (of_mapError_ok h)
  · cases h; rfl


private theorem LinkedGraph.planBatch_sources {state : LinkedGraph} {parts existing moves imports plan}
    (done : state.planBatch parts existing moves imports = .ok plan) :
    sourceRows plan.1 = sourceRows parts := by
  simp only [LinkedGraph.planBatch, bind, Except.bind, pure, Except.pure] at done
  repeat' first | contradiction | split at done
  cases done
  exact (settle_sources (of_mapError_ok (by assumption))).trans
    ((planDeclared_sources (by assumption)).trans (declare_sources (of_mapError_ok (by assumption))))

variable {state : LinkedGraph} {next : GraphState} {layout : Layout} {existing : List String}

private theorem LinkedGraph.applied (accepted : state.applyLayout layout existing = .ok next) :
    state.TransitionInvariant next ∧ next.Installed ∧ next.layout.moves = layout.moves ∧
      next.widths = state.widths := by
  cases h : state.planBatch state.parts existing layout.moves layout.imports with
  | error => simp [applyLayout, h, bind, Except.bind] at accepted
  | ok plan =>
    obtain ⟨parts, selected⟩ := plan
    have same := planBatch_sources h
    simp only [applyLayout, h, bind, Except.bind, pure, Except.pure] at accepted
    split at accepted <;> try contradiction
    cases accepted
    refine ⟨⟨rfl, rfl, rfl, same⟩, ?_, ?_, rfl⟩
    · exact (check_installed (of_mapError_ok (by assumption))).1
    · exact (check_installed (state := state) (parts := parts) (of_mapError_ok (by assumption))).2

theorem LinkedGraph.applyLayout_invariant (accepted : state.applyLayout layout existing = .ok next) :
    state.TransitionInvariant next :=
  (applied accepted).1

theorem LinkedGraph.applyLayout_context (accepted : state.applyLayout layout existing = .ok next) :
    next.installed = state.installed ∧ next.before = state.before ∧ next.promises = state.promises :=
  let frame := applyLayout_invariant accepted
  ⟨frame.installed, frame.baseline, frame.promises⟩

theorem LinkedGraph.applyLayout_moves (accepted : state.applyLayout layout existing = .ok next) :
    next.layout.moves = layout.moves :=
  (applied accepted).2.2.1

theorem LinkedGraph.applyLayout_preservesPublicExports (accepted : state.applyLayout layout existing = .ok next) :
    PreservesPublicExports state.before.modules state.installed next.layout.installed := by
  obtain ⟨baseline, original, _⟩ := applyLayout_context accepted
  rw [← baseline, ← original]
  exact next.preservesPublicExports

theorem LinkedGraph.applyLayout_installation (accepted : state.applyLayout layout existing = .ok next) :
    LinkedInput.installTemplates next.checked.program next.templates = .ok next.layout.installed :=
  (applied accepted).2.1.1

theorem LinkedGraph.applyLayout_placement {ps entry input}
    (initialized : LinkedGraph.init ps entry input = .ok state)
    (accepted : state.applyLayout layout existing = .ok next) :
    PlacementIntent.Realizes state.before input.widths layout.moves next.checked.program := by
  obtain ⟨frame, installed, moves, widths⟩ := applied accepted
  have placed := installed.2
  rwa [moves, widths, (LinkedGraph.init_installed initialized).1, frame.baseline] at placed

end Debundle.Checker

end
