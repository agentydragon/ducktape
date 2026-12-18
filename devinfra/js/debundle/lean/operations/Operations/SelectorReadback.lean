module

public import Operations.PlacementIntent
public import Operations.Resolved

public section

namespace EsmSplit.Approaches.Operations.SelectorReadback

open Resolved

/-- Keep resolved owner and member IDs, including the actual import lists
chosen by conversion after earlier refusals. -/
def operations (sequential : Bool) (steps : List Step) : List Operation :=
  if sequential then steps.map Step.operation
  else if steps.isEmpty then [] else [Step.batch steps]

structure Selection (initial : GraphState) (existing : List String) (sequential : Bool) where
  steps : Array Step
  state : GraphState
  ran : applyAll (·.apply · existing) initial (operations sequential steps.toList) = .ok state

variable {initial : GraphState} {existing : List String} {sequential : Bool}

def Selection.moves (run : Selection initial existing sequential) : List Move :=
  run.steps.toList.flatMap (·.moves)

def execute (initial : GraphState) (existing : List String) (sequential : Bool) (steps : List Step) :
    Except LogRefusal (Selection initial existing sequential × Array (Option Level)) :=
  match ran : applyAll (leveled (·.layout.strength) (·.apply · existing))
      (initial, #[]) (operations sequential steps) with
  | .error why => .error why
  | .ok (state, levels) =>
    .ok (⟨steps.toArray, state, by
      rw [List.toList_toArray]
      exact GraphState.applyAll_accepted ran⟩, levels)

/-- A physical module executes in one run. Report the first return to a module
after leaving it in the required startup order, only on failed interval plans. -/
def interleavedOwners? (initial : GraphState) (parts : Array GraphPart) : Option String := do
  let owners : Std.HashMap Nat String := (parts.toList.flatMap (·.modules)).foldl (fun index m =>
    m.body.foldl (fun acc (id, _) => acc.insert id m.name) index) {}
  let describe (id : Nat) (owner : String) := match initial.locateUnit (GraphUnitId.ofNat id) with
    | some (file, ordinal) => s!"{file} unit {ordinal.toNat} (linked {id}) in {owner}"
    | none => s!"linked unit {id} in {owner}"
  let mut previous : Option (String × Nat) := none
  let mut left : Std.HashMap String (Nat × Nat × String) := {}
  for id in initial.startupUnits do
    let owner ← owners[id]?
    if let some (a, b, other) := left[owner]? then
      return s!"{describe a owner} → {describe b other} → {describe id owner}"
    if let some (prior, last) := previous then
      if prior != owner then left := left.insert prior (last, id, owner)
    previous := some (owner, id)
  none

/-- Keep an already ordered batch. Otherwise prefer a checked source-order
proposal without changing authored request lists. Explicit sequential steps keep their
own boundaries and the original refusal remains available for recovery. -/
def executePreferred (initial : GraphState) (existing : List String) (sequential : Bool)
    (chunks : List ChunkPlacement) (steps : List Step) :
    Except LogRefusal (Selection initial existing sequential × Array (Option Level)) := do
  let ordinary := execute initial existing sequential steps
  if sequential then return ← ordinary
  if let .ok (run, _) := ordinary then
    if run.state.startupUnits == initial.startupUnits then return ← ordinary
  if let some (proposal, parts?) := sourceOrder? initial existing chunks steps then
    if let .ok (run, levels) := execute initial existing sequential [proposal] then
      if run.state.startupUnits == initial.startupUnits then return (run, levels)
    -- Only inferred plans have physical owners. Preserve the original refusal
    -- and use the already planned bodies only to explain an exact-order conflict.
    if let (.error r, some parts) := (ordinary, parts?) then
      if chunks.any (·.intervalCatchall.isSome) then
        if let some detail := interleavedOwners? initial parts then
          let why := { r.refusal with reason := r.refusal.reason ++ ": interleaved modules: " ++ detail }
          throw { r with refusal := why }
  ordinary

def empty (initial : GraphState) (existing : List String) : Selection initial existing true :=
  ⟨#[], initial, applyAll_nil _ _⟩

/-- Only successful requests extend this prefix. A refused cycle that
conversion subsequently splits never appears as an accepted batch. -/
def Selection.push (run : Selection initial existing true) (step : Step) :
    Except Refusal (Selection initial existing true) :=
  match accepted : run.state.apply step.operation existing with
  | .error why => .error why
  | .ok state =>
    .ok ⟨run.steps.push step, state, by
      have prior := run.ran
      simp only [operations, Array.toList_push, List.map_append, List.map_cons, List.map_nil, ite_true] at prior ⊢
      exact applyAll_snoc prior accepted⟩

theorem Selection.push_steps {run next : Selection initial existing true} {step : Step}
    (ok : run.push step = .ok next) : next.steps.toList = run.steps.toList ++ [step] := by
  unfold Selection.push at ok
  split at ok
  · contradiction
  · cases ok
    simp

abbrev Facts := GraphModule → RenameFacts

@[expose] def rename (facts : Facts) (claims : RenameClaims) (state : GraphState) (request : Rename) :
    Except RenameRefusal GraphState := do
  distinct claims request
  state.rename facts request.operation

/-- The retained rename log uses the same per-chunk cache and collision
claims as the attempt, even when one of the other claimants was refused. -/
structure Names (start : GraphState) (facts : Facts) (claims : RenameClaims) where
  kept : Array Rename
  state : GraphState
  ran : kept.toList.foldlM (rename facts claims) start = .ok state
  unchanged : state.checked.program = start.checked.program

@[expose] def unchanged (start : GraphState) (facts : Facts) (claims : RenameClaims) : Names start facts claims :=
  ⟨#[], start, rfl, rfl⟩

variable {start : GraphState} {facts : Facts} {claims : RenameClaims}

def Names.push (names : Names start facts claims) (request : Rename) :
    Except RenameRefusal (Names start facts claims) :=
  match accepted : rename facts claims names.state request with
  | .error why => .error why
  | .ok state =>
    .ok ⟨names.kept.push request, state, by
      rw [Array.toList_push, List.foldlM_append, names.ran]
      simp [accepted, bind, Except.bind, pure, Except.pure], by
      simp only [rename, bind, Except.bind] at accepted
      split at accepted
      · contradiction
      · exact (GraphState.rename_checked accepted).trans names.unchanged⟩

/-- A decision concerns the entire authored request, including its owner.
A refused edit must fail at the current prefix and cannot advance it. -/
abbrev Decision := Rename × Option RenameRefusal

inductive Decided : Names start facts claims → List Rename → List Decision → Names start facts claims → Prop
  | done (n) : Decided n [] [] n
  | accepted {n next final r rs ds} :
      n.push r = .ok next → Decided next rs ds final → Decided n (r :: rs) ((r, none) :: ds) final
  | refused {n final r rs ds why} :
      n.push r = .error why → Decided n rs ds final → Decided n (r :: rs) ((r, some why) :: ds) final

structure Decisions (beginning : Names start facts claims) (requests : List Rename) where
  names : Names start facts claims
  rows : List Decision
  evidence : Decided beginning requests rows names

/-- Run the rename checker once, retaining both the proof and the CLI rows.
The claims parameter is fixed throughout, even after a refusal. -/
def decideEdits (keepGoing : Bool) (n : Names start facts claims) :
    (rs : List Rename) → Except (Nat × RenameRefusal) (Decisions n rs)
  | [] => .ok ⟨n, [], .done n⟩
  | r :: rs =>
    match step : n.push r with
    | .ok next => do
      let tail ← (decideEdits keepGoing next rs).mapError fun (i, why) => (i + 1, why)
      return ⟨tail.names, (r, none) :: tail.rows, .accepted step tail.evidence⟩
    | .error why => do
      unless keepGoing do throw (1, why)
      let tail ← (decideEdits keepGoing n rs).mapError fun (i, why) => (i + 1, why)
      return ⟨tail.names, (r, some why) :: tail.rows, .refused step tail.evidence⟩

def retainedEdits (rows : List Decision) : List Rename :=
  rows.filterMap fun (r, why) => if why.isNone then some r else none

theorem Decided.exact {n final : Names start facts claims} {rs ds} (proof : Decided n rs ds final) :
    ds.map Prod.fst = rs ∧ final.kept.toList = n.kept.toList ++ retainedEdits ds := by
  induction proof with
  | done => simp [retainedEdits]
  | @accepted n next final r rs ds ok _ ih =>
    have pushed : next.kept = n.kept.push r := by
      unfold Names.push at ok
      split at ok
      · contradiction
      · cases ok; rfl
    simp [ih.1, ih.2, pushed, retainedEdits]
  | refused _ _ ih => simp [ih.1, ih.2, retainedEdits]

/-- Read the physical routes from a source-ordered list of residual ordinals.
A gap starts a new file; named selections never pass through this function. -/
def residualRuns (owner : String) (ordinals : List Nat) : Array (String × Array Nat) := Id.run do
  let mut runs := #[]
  let mut next := none
  for i in ordinals do
    if next == some i then
      runs := runs.modify (runs.size - 1) fun (path, rows) => (path, rows.push i)
    else
      let path := if runs.isEmpty then owner else s!"{owner}-part-{i}"
      runs := runs.push (path, #[i])
    next := some (i + 1)
  return runs

/-- Project the resolver's original rows in accepted owner order. Conversion
can regroup or refuse owners, but cannot choose the source, route or ordinals
for a retained owner. In particular, do not read these from the move log. -/
def requested (chunks : List ChunkPlacement) (moves : List Move) :
    Except String (List PlacementIntent.Selection) := do
  let mut index : Std.HashMap String (String × Std.HashMap String (Array Nat)) := {}
  for chunk in chunks do
    let rows := chunk.placement.ownership
    if rows.chunk != chunk.chunk || index.contains chunk.chunk then
      throw s!"ambiguous resolved chunk {chunk.chunk}"
    let mut units : Std.HashMap String (Array Nat) := {}
    for (row, i) in rows.units.zipIdx do
      unless row.ordinal == i do throw s!"stale ordinal in resolved chunk {chunk.chunk}"
      if let some owner := row.owner then
        units := units.insert owner ((units.getD owner #[]).push i)
    if let some catchall := chunk.intervalCatchall then
      for (path, part) in residualRuns catchall (units.getD catchall #[]).toList do
        if path != catchall && units.contains path then
          throw s!"{chunk.chunk}::{path}: catchall interval collides with a resolved owner"
        units := units.insert path part
    index := index.insert chunk.chunk (chunk.file, units)
  moves.mapM fun move => do
    let some (file, units) := index[move.chunk]? | throw s!"unknown resolved chunk {move.chunk}"
    let some selected := units[move.owner]? | throw s!"unknown resolved owner {move.owner}"
    return ⟨file, moduleTarget file move.chunk move.owner, selected.toList⟩

/-- Batch assembly can change a declared import order. It must not redirect
any selection, even between owners of the same size. -/
structure Agrees (chunks : List ChunkPlacement) (moves : List Move) (ops : List Operation)
    (final : GraphState) : Prop where
  rows : requested chunks moves = .ok ((moves.map (·.operation)).map PlacementIntent.selection)
  selections : (moves.map (·.operation)).map PlacementIntent.selection =
    (ops.flatMap Operation.moveOps).map PlacementIntent.selection
  layout : final.layout.moves = ops.flatMap Operation.moveOps

def check (chunks : List ChunkPlacement) (moves : List Move) (ops : List Operation) (final : GraphState) :
    Except String (PLift (Agrees chunks moves ops final)) := do
  match rows : requested chunks moves with
  | .error why => throw why
  | .ok expected =>
    let selected := (moves.map (·.operation)).map PlacementIntent.selection
    if source : expected = selected then
      if h : selected = (ops.flatMap Operation.moveOps).map PlacementIntent.selection then
        if layout : final.layout.moves = ops.flatMap Operation.moveOps then
          return ⟨⟨rows.trans (congrArg Except.ok source), h, layout⟩⟩
        else throw "accepted selector operations differ from the final graph"
      else throw "accepted selector moves differ from the executed owner selections"
    else throw "accepted selector moves differ from resolved ownership"

/-- The same decoded program witnesses both the accepted graph execution
and placement for the original, pre-batch selections after display renames. -/
structure Published (input : GraphInput) (chunks : List ChunkPlacement)
    (run : Selection initial existing sequential) (names : Names run.state facts claims)
    (actual : Except String CoreJS.Program) : Prop where
  exactSelections : Agrees chunks run.moves (operations sequential run.steps.toList) names.state
  decoded : actual = .ok names.state.checked.program
  selected : PlacementIntent.Verified initial.before input.widths (run.moves.map (·.operation)) actual

theorem published {ps entry input chunks actual} (initialized : GraphState.init ps entry input = .ok initial)
    (run : Selection initial existing sequential) (names : Names run.state facts claims)
    (agree : Agrees chunks run.moves (operations sequential run.steps.toList) names.state)
    (read : actual = .ok names.state.checked.program) :
    Published input chunks run names actual := by
  have placed := GraphState.applyAll_placement initialized run.ran
  rw [← names.unchanged] at placed
  exact ⟨agree, read, (placed.of_selections agree.selections).readback read⟩

end EsmSplit.Approaches.Operations.SelectorReadback

end
