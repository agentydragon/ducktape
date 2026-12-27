module

public import SplitPlan.Bundle
public import ESTree.ModuleRequest

@[expose] public section

/-! One typed source export-list unit. The source producer supplies the exact
original ordinal and its own ordered `ExportBinding` values; an aggregate
module export table does not establish which source unit contained a pair. -/

namespace SplitPlan

structure LocalExportUnit where
  ordinal : Nat
  names : List ESTree.ExportBinding
  deriving DecidableEq

/-- Build a planner footprint from this source unit. `eager` records the
local names needed for linking; no CoreJS execution of the export list is
implied. The caller supplies the existing source text unchanged. -/
def LocalExportUnit.footprint (unit : LocalExportUnit) (src : String) : UnitSummary :=
  { src, eager := unit.names.map (·.localName),
    exports := unit.names.map fun binding => (binding.publicName, some binding.localName) }

/-- A supplied source footprint retains this unit's exact ordered public/local
pairs and mentions every local. Name uses may be deduplicated or include
additional conservative uses. Extra uses can induce additional imports, so
this relation alone does not establish the actual graph or module order. -/
structure LocalExportUnit.FootprintMatches (unit : LocalExportUnit) (statement : UnitSummary) : Prop where
  exports :
    statement.exports = unit.names.map fun binding => (binding.publicName, some binding.localName)
  locals : ∀ binding ∈ unit.names, binding.localName ∈ statement.eager ++ statement.lazy

instance (unit : LocalExportUnit) (statement : UnitSummary) :
    Decidable (unit.FootprintMatches statement) := by
  by_cases exports :
    statement.exports = unit.names.map fun binding => (binding.publicName, some binding.localName)
  · by_cases locals : ∀ binding ∈ unit.names, binding.localName ∈ statement.eager ++ statement.lazy
    · exact isTrue ⟨exports, locals⟩
    · exact isFalse (fun h => locals h.locals)
  · exact isFalse (fun h => exports h.exports)

/-- The unit's direct constructor is one way to satisfy the footprint
contract; callers may instead supply a deduplicated footprint. -/
theorem LocalExportUnit.footprint_matches (unit : LocalExportUnit) (src : String) :
    unit.FootprintMatches (unit.footprint src) := by
  refine ⟨rfl, ?_⟩
  intro pair member
  exact List.mem_append_left _ (List.mem_map.mpr ⟨pair, member, rfl⟩)

/-- A matched per-ordinal source unit supplies the local use and its exact
public/local pair, including when several public names share one local. -/
theorem LocalExportUnit.matched_local_use_and_public {unit : LocalExportUnit} {B : UnitSummaries}
    (sourceUnit : unit.FootprintMatches (B.stmt unit.ordinal)) {publicName localName : Name}
    (pair : { publicName, localName := localName } ∈ unit.names) :
    localName ∈ (B.stmt unit.ordinal).eager ++ (B.stmt unit.ordinal).lazy ∧
      (publicName, some localName) ∈ (B.stmt unit.ordinal).exports := by
  refine ⟨sourceUnit.locals { publicName, localName := localName } pair, ?_⟩
  rw [sourceUnit.exports]
  exact List.mem_map.mpr ⟨{ publicName, localName := localName }, pair, rfl⟩

/-- The footprint retains the ordered list, including repeated entries, and
the source text supplied for this particular ordinal. -/
theorem LocalExportUnit.exact_footprint {unit : LocalExportUnit} {B : UnitSummaries} {src : String}
    (sourceUnit : B.stmt unit.ordinal = unit.footprint src) :
    (B.stmt unit.ordinal).src = src ∧
      (B.stmt unit.ordinal).eager = unit.names.map (·.localName) ∧
      (B.stmt unit.ordinal).exports =
        unit.names.map fun binding => (binding.publicName, some binding.localName) := by
  rw [sourceUnit]
  exact ⟨rfl, rfl, rfl⟩

/-- Every pair contributes its local binding as a planner use and retains its
public name in the same source unit's export metadata. -/
theorem LocalExportUnit.local_use_and_public {unit : LocalExportUnit} {B : UnitSummaries} {src : String}
    (sourceUnit : B.stmt unit.ordinal = unit.footprint src) {publicName localName : Name}
    (pair : { publicName, localName := localName } ∈ unit.names) :
    localName ∈ (B.stmt unit.ordinal).eager ∧
      (publicName, some localName) ∈ (B.stmt unit.ordinal).exports := by
  rw [sourceUnit]
  exact
    ⟨List.mem_map.mpr ⟨{ publicName, localName := localName }, pair, rfl⟩,
      List.mem_map.mpr ⟨{ publicName, localName := localName }, pair, rfl⟩⟩

end SplitPlan

end
