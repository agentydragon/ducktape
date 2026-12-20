module

public import EsmSplit.CoreJS.Syntax

public section

namespace EsmSplit.Approaches.Operations

/-- A source-unit ordinal within one graph module. Move requests and CoreJS
still use `Nat` at their public boundaries; the graph planner keeps file-local
ordinals distinct from graph-wide identities while translating between them. -/
structure FileUnitOrdinal where
  value : Nat
  deriving Repr, BEq, DecidableEq, Hashable, Inhabited

def FileUnitOrdinal.ofNat (value : Nat) : FileUnitOrdinal := ⟨value⟩

def FileUnitOrdinal.toNat (ordinal : FileUnitOrdinal) : Nat := ordinal.value

instance (value : Nat) : OfNat FileUnitOrdinal value where
  ofNat := ⟨value⟩

/-- A source-unit identity in the flattened graph passed to CoreJS. -/
structure GraphUnitId where
  value : Nat
  deriving Repr, BEq, Hashable, Inhabited

def GraphUnitId.ofNat (value : Nat) : GraphUnitId := ⟨value⟩

def GraphUnitId.toNat (unit : GraphUnitId) : Nat := unit.value

/-- The graph-wide identity of a module-local source-unit ordinal. -/
def GraphUnitId.forOrdinal (base : GraphUnitId) (ordinal : FileUnitOrdinal) : GraphUnitId :=
  ⟨base.value + ordinal.value⟩

/-- The ordinal of `unit` within the `unitCount` identities beginning at
`base`, if it belongs to that bounded interval. -/
def GraphUnitId.localOrdinal (unit base : GraphUnitId) (unitCount : Nat) : Option FileUnitOrdinal :=
  if base.value ≤ unit.value then
    let offset := unit.value - base.value
    if offset < unitCount then some ⟨offset⟩ else none
  else none

def GraphUnitId.advance (unit : GraphUnitId) (count : Nat) : GraphUnitId :=
  ⟨unit.value + count⟩

/-- Convert CoreJS's flattened IDs into file-local source-unit ordinals,
checking the graph offset and the file's upper bound in one place. -/
def graphUnitsToFileOrdinals (base : GraphUnitId) (unitCount : Nat)
    (body : List (Nat × CoreJS.Stmt)) : Except String (List (FileUnitOrdinal × CoreJS.Stmt)) := do
  body.mapM fun (id, stmt) => do
    let some ordinal := GraphUnitId.localOrdinal (GraphUnitId.ofNat id) base unitCount
      | throw s!"graph unit {id} is outside module base {base.toNat} and its {unitCount} source units"
    return (ordinal, stmt)

end EsmSplit.Approaches.Operations

end
