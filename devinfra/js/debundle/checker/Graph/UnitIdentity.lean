module

public section

namespace Debundle.Checker

/-- A source-unit ordinal within one graph module. -/
structure FileUnitOrdinal where
  value : Nat
  deriving Repr, DecidableEq, Hashable, Inhabited

instance : BEq FileUnitOrdinal := ⟨fun left right => left.value == right.value⟩

instance : LawfulBEq FileUnitOrdinal where
  rfl := by
    intro value
    cases value
    simp [BEq.beq]
  eq_of_beq := by
    intro left right same
    cases left with
    | mk leftValue =>
      cases right with
      | mk rightValue =>
        change (leftValue == rightValue) = true at same
        simp only [beq_iff_eq] at same
        cases same
        rfl

def FileUnitOrdinal.ofNat (value : Nat) : FileUnitOrdinal := ⟨value⟩

def FileUnitOrdinal.toNat (ordinal : FileUnitOrdinal) : Nat := ordinal.value

@[simp] theorem FileUnitOrdinal.toNat_ofNat (value : Nat) :
    (FileUnitOrdinal.ofNat value).toNat = value := by
  simp [FileUnitOrdinal.ofNat, FileUnitOrdinal.toNat]

instance (value : Nat) : OfNat FileUnitOrdinal value where
  ofNat := ⟨value⟩

/-- A source-unit identity in the flattened graph passed to CoreJS. -/
structure GraphUnitId where
  value : Nat
  deriving Repr, BEq, DecidableEq, Hashable, Inhabited

def GraphUnitId.ofNat (value : Nat) : GraphUnitId := ⟨value⟩

def GraphUnitId.toNat (unit : GraphUnitId) : Nat := unit.value

/-- The graph-wide identity of a module-local source-unit ordinal. -/
def GraphUnitId.forOrdinal (base : GraphUnitId) (ordinal : FileUnitOrdinal) : GraphUnitId :=
  ⟨base.value + ordinal.value⟩

/-- The ordinal of `unit` within the bounded interval beginning at `base`. -/
def GraphUnitId.localOrdinal (unit base : GraphUnitId) (unitCount : Nat) : Option FileUnitOrdinal :=
  if base.value ≤ unit.value then
    let offset := unit.value - base.value
    if offset < unitCount then some ⟨offset⟩ else none
  else none

def GraphUnitId.advance (unit : GraphUnitId) (count : Nat) : GraphUnitId :=
  ⟨unit.value + count⟩

theorem GraphUnitId.localOrdinal_forOrdinal (base : GraphUnitId) (ordinal : FileUnitOrdinal)
    (count : Nat) (h : ordinal.value < count) :
    (base.forOrdinal ordinal).localOrdinal base count = some ordinal := by
  simp [localOrdinal, forOrdinal, h]

theorem GraphUnitId.next_interval_disjoint (base : GraphUnitId) (count : Nat)
    (ordinal : FileUnitOrdinal) :
    ((base.advance count).forOrdinal ordinal).localOrdinal base count = none := by
  unfold localOrdinal forOrdinal advance
  simp only
  split
  · split
    · omega
    · rfl
  · rfl

end Debundle.Checker

end
