module

public import Checker.Ownership.Claims

public section

namespace Debundle.Checker.SelectorCoverage

open SelectorReadback Resolved

variable {initial : LinkedGraph} {existing : List String} {input : GraphInput}

structure Owner where
  chunk : String
  owner : String
  deriving Repr, DecidableEq, Hashable

instance : BEq Owner := ⟨fun left right => left.chunk == right.chunk && left.owner == right.owner⟩

instance : LawfulBEq Owner where
  rfl := by
    intro value
    cases value
    simp [BEq.beq]
  eq_of_beq := by
    intro left right same
    cases left with
    | mk leftChunk leftOwner =>
      cases right with
      | mk rightChunk rightOwner =>
        change (leftChunk == rightChunk && leftOwner == rightOwner) = true at same
        simp only [Bool.and_eq_true, beq_iff_eq] at same
        cases same.1
        cases same.2
        rfl

def key (move : Move) : Owner := ⟨move.chunk, move.owner⟩

/-- Import priority alone is not a request. Include the catchall only when
it has unclaimed executable units, before publication. -/
def requestedOwners (sources : List (SelectorResolution.Checked input)) : List Owner :=
  sources.flatMap fun source =>
    let direct := (SelectorResolution.pins source.modules).map (·.owner)
    let structural := (SelectorResolution.targets source.modules).map (·.owner)
    let residual := if source.remaining.isEmpty then [] else source.receipt.mode.catchall.toList
    (direct ++ structural ++ residual).map fun owner => ⟨source.chunk.chunk, owner⟩

def membersAgree (chunks : List ChunkPlacement) (move : Move) : Bool :=
  match chunks.find? (·.chunk == move.chunk) with
  | none => false
  | some chunk =>
    move.members == move.operation.units.filterMap fun i =>
      let ordinal := i.toNat
      let names := chunk.placement.members[ordinal]?.getD []
      if names.isEmpty then none else some {
        ordinal
        claims := names.map fun (source, readable) => { source, readable }
      }

/-- The published moves contain exactly the requested owners, once each.
The same move list must carry their resolved ordinals and readable names. -/
structure Covers (sources : List (SelectorResolution.Checked input))
    (run : Selection initial existing) : Prop where
  owners : (requestedOwners sources).eraseDups.Perm (run.moves.map key)
  unique : (run.moves.map key).Nodup
  rows : requested (sources.map (·.chunk)) run.moves =
    .ok ((run.moves.map (·.operation)).map PlacementIntent.selection)
  members : run.moves.all (membersAgree (sources.map (·.chunk))) = true

def check (sources : List (SelectorResolution.Checked input)) (run : Selection initial existing) :
    Except String (PLift (Covers sources run)) := do
  let .isTrue owners := (inferInstance : Decidable
    ((requestedOwners sources).eraseDups.Perm (run.moves.map key))) |
    throw "published selector owners differ from requested owners"
  let .isTrue unique := (inferInstance : Decidable (run.moves.map key).Nodup) |
    throw "duplicate published selector owner"
  let chunks := sources.map (·.chunk)
  match rows : requested chunks run.moves with
  | .error reason => throw reason
  | .ok expected =>
    if exactRows : expected = ((run.moves.map (·.operation)).map PlacementIntent.selection) then
      if members : run.moves.all (membersAgree chunks) = true then
        return ⟨⟨owners, unique, rows.trans (congrArg Except.ok exactRows), members⟩⟩
      throw "selector member names differ from resolved ownership"
    throw "published selection differs from resolved ownership"

variable {sources : List (SelectorResolution.Checked input)} {run : Selection initial existing}

theorem Covers.required (proof : Covers sources run) {k : Owner} (wanted : k ∈ requestedOwners sources) :
    ∃ m ∈ run.moves, key m = k :=
  List.mem_map.mp (proof.owners.mem_iff.mp (List.mem_eraseDups.mpr wanted))

theorem Covers.once (proof : Covers sources run) : (run.moves.map key).Nodup :=
  proof.unique

end Debundle.Checker.SelectorCoverage

end
