module

public import Operations.SelectorResolution

public section

namespace EsmSplit.Approaches.Operations.SelectorCoverage

open SelectorReadback Resolved

variable {initial : GraphState} {existing : List String} {mode : Bool} {input : GraphInput}

/-- Only a singleton refusal on a prefix of this execution discharges an
owner. Failed whole batches and cycle steps are provisional. -/
def Failed (run : Selection initial existing mode) (move : Move) : Prop :=
  ∃ prior : Selection initial existing true, prior.steps.toList <+: run.steps.toList ∧
    ∃ step why, step.moves = [move] ∧ prior.push step = .error why

structure Refusals (run : Selection initial existing mode) where
  moves : List Move
  failed : ∀ m ∈ moves, Failed run m

def noneRefused (run : Selection initial existing mode) : Refusals run :=
  ⟨[], by simp⟩

variable {run next : Selection initial existing true} {step : Step}

def Refusals.advance (old : Refusals run) (ok : run.push step = .ok next) : Refusals next :=
  ⟨old.moves, by
    have steps := Selection.push_steps ok
    intro m mem
    obtain ⟨prior, pre, refused⟩ := old.failed m mem
    exact ⟨prior, pre.trans ⟨[step], steps.symm⟩, refused⟩⟩

def Refusals.record (old : Refusals run) {why} (bad : run.push step = .error why) :
    Refusals run :=
  match single : step.moves with
  | [m] => ⟨m :: old.moves, by
      intro move mem
      rcases List.mem_cons.mp mem with rfl | prior
      · exact ⟨run, List.prefix_refl _, step, why, single, bad⟩
      · exact old.failed move prior⟩
  | _ => old

abbrev Owner := String × String

def key (move : Move) : Owner := (move.chunk, move.owner)

/-- Import priority alone is not a request. Include the catchall only when
it has unclaimed executable units, before exclusions or retry. -/
def requestedOwners (sources : List (SelectorResolution.Checked input)) : List Owner :=
  sources.flatMap fun source =>
    let direct := (SelectorResolution.pins source.modules).map (·.owner)
    let structural := (SelectorResolution.targets source.modules).map (·.owner)
    let residual := if source.remaining.isEmpty then [] else source.receipt.mode.catchall.toList
    (direct ++ structural ++ residual).map (source.chunk.chunk, ·)

def excludedKeys (excluded : List ChunkOwner) : List Owner :=
  excluded.map fun e => (e.chunk, e.owner)

/-- Every intended key is either explicitly skipped or attempted once.
Every attempt has exactly one terminal disposition. -/
structure Partition (wanted excluded attempted refused published : List Owner) : Prop where
  skips : ∀ k ∈ excluded, k ∈ wanted
  needed : ∀ k ∈ wanted, k ∈ excluded ∨ k ∈ attempted
  attempts : ∀ k ∈ attempted, k ∈ wanted ∧ k ∉ excluded
  once : attempted.Nodup
  decided : ∀ k ∈ attempted, k ∈ refused ++ published
  only : ∀ k ∈ refused ++ published, k ∈ attempted
  unique : (refused ++ published).Nodup

def partition (wanted excluded attempted refused published : List Owner) :
    Except String (PLift (Partition wanted excluded attempted refused published)) := do
  let outcomes := refused ++ published
  let .isTrue skips := (inferInstance : Decidable (∀ k ∈ excluded, k ∈ wanted)) |
    throw "unknown selector owner exclusion"
  let .isTrue needed := (inferInstance : Decidable (∀ k ∈ wanted, k ∈ excluded ∨ k ∈ attempted)) |
    throw "required selector owner not attempted"
  let .isTrue attempts := (inferInstance : Decidable (∀ k ∈ attempted, k ∈ wanted ∧ k ∉ excluded)) |
    throw "unexpected or excluded selector owner attempted"
  let .isTrue once := (inferInstance : Decidable attempted.Nodup) |
    throw "duplicate selector owner attempt"
  let .isTrue decided := (inferInstance : Decidable (∀ k ∈ attempted, k ∈ outcomes)) |
    throw "missing selector owner outcome"
  let .isTrue only := (inferInstance : Decidable (∀ k ∈ outcomes, k ∈ attempted)) |
    throw "unexpected selector owner outcome"
  let .isTrue unique := (inferInstance : Decidable outcomes.Nodup) |
    throw "duplicate selector owner outcome"
  return ⟨⟨skips, needed, attempts, once, decided, only, unique⟩⟩

variable {sources : List (SelectorResolution.Checked input)} {excluded : List ChunkOwner}
  {attempts : List Move} {selection : Selection initial existing mode}
  {failed : Refusals selection}

def membersAgree (chunks : List ChunkPlacement) (move : Move) : Bool :=
  match chunks.find? (·.chunk == move.chunk) with
  | none => false
  | some chunk =>
    move.members == move.operation.units.filterMap fun i =>
      let names := chunk.placement.members[i]?.getD []
      if names.isEmpty then none else some (i, names)

/-- Retry may change imports, but neither the first attempt nor a refused
singleton can use a different route, unit list or readable name. -/
structure Covers (sources : List (SelectorResolution.Checked input)) (excluded : List ChunkOwner)
    (attempts : List Move) (selection : Selection initial existing mode) (failed : Refusals selection) : Prop where
  owners : Partition (requestedOwners sources) (excludedKeys excluded) (attempts.map key)
    (failed.moves.map key) (selection.moves.map key)
  rows : requested (sources.map (·.chunk)) (attempts ++ failed.moves) =
    .ok (((attempts ++ failed.moves).map (·.operation)).map PlacementIntent.selection)
  members : (attempts ++ failed.moves ++ selection.moves).all (membersAgree (sources.map (·.chunk))) = true

def check (sources : List (SelectorResolution.Checked input)) (excluded : List ChunkOwner)
    (attempts : List Move) (selection : Selection initial existing mode) (failed : Refusals selection) :
    Except String (PLift (Covers sources excluded attempts selection failed)) := do
  let ⟨owners⟩ ← partition (requestedOwners sources) (excludedKeys excluded) (attempts.map key)
    (failed.moves.map key) (selection.moves.map key)
  let chunks := sources.map (·.chunk)
  let moves := attempts ++ failed.moves
  match rows : requested chunks moves with
  | .error reason => throw reason
  | .ok expected =>
    if exactRows : expected = ((moves.map (·.operation)).map PlacementIntent.selection) then
      if members : (moves ++ selection.moves).all (membersAgree chunks) = true then
        return ⟨⟨owners, rows.trans (congrArg Except.ok exactRows), members⟩⟩
      throw "selector member names differ from resolved ownership"
    throw "attempted or refused selection differs from resolved ownership"

theorem Covers.required (proof : Covers sources excluded attempts selection failed)
    {k : Owner} (wanted : k ∈ requestedOwners sources) (required : k ∉ excludedKeys excluded) :
    k ∈ attempts.map key ∧
    ((∃ m ∈ failed.moves, key m = k ∧ Failed selection m) ∨ ∃ m ∈ selection.moves, key m = k) := by
  have tried := (proof.owners.needed k wanted).resolve_left required
  refine ⟨tried, ?_⟩
  rcases List.mem_append.mp (proof.owners.decided k tried) with rejected | accepted
  · obtain ⟨m, mem, eq⟩ := List.mem_map.mp rejected
    exact .inl ⟨m, mem, eq, failed.failed m mem⟩
  · exact .inr (List.mem_map.mp accepted)

/-- In strict mode the caller need not assume an accepted move exists. -/
theorem Covers.strict (proof : Covers sources excluded attempts selection (noneRefused selection))
    {k : Owner} (wanted : k ∈ requestedOwners sources) (required : k ∉ excludedKeys excluded) :
    ∃ m ∈ selection.moves, key m = k := by
  rcases (proof.required wanted required).2 with ⟨m, mem, _⟩ | accepted
  · simp [noneRefused] at mem
  · exact accepted

theorem Covers.skipped (proof : Covers sources excluded attempts selection failed)
    {k : Owner} (skip : k ∈ excludedKeys excluded) :
    k ∉ attempts.map key ∧ k ∉ failed.moves.map key ++ selection.moves.map key := by
  have absent : k ∉ attempts.map key := fun h => (proof.owners.attempts k h).2 skip
  exact ⟨absent, fun h => absent (proof.owners.only k h)⟩

end EsmSplit.Approaches.Operations.SelectorCoverage

end
