module

public import EsmSplit.CoreJS.Syntax

@[expose] public section

namespace CoreJS

/-- The first observable difference between two linked schedules after the
schedule checker has produced an order. Positions are zero based in their
respective lists. -/
inductive LinkedScheduleDifference where
  | unitOrder (position sourceUnit candidateUnit : Nat)
  | unitCount (sourceCount candidateCount : Nat)
  | statement (position unit : Nat)
  | receiver (position unit : Nat)
  | homeObject (position unit : Nat)
  | scopeBinding (position unit : Nat) (name : Name)
  deriving DecidableEq, BEq, Repr, Inhabited

def LinkedScheduleDifference.reason : LinkedScheduleDifference → String
  | .unitOrder position sourceUnit candidateUnit =>
    s!"the linked schedules differ in unit order at position {position} (source unit {sourceUnit}, candidate unit {candidateUnit})"
  | .unitCount sourceCount candidateCount =>
    s!"the linked schedules differ in unit count (source has {sourceCount}, candidate has {candidateCount})"
  | .statement position unit =>
    s!"linked unit {unit} has different statements at position {position}"
  | .receiver position unit =>
    s!"linked unit {unit} has a different receiver environment at position {position}"
  | .homeObject position unit =>
    s!"linked unit {unit} has a different home object at position {position}"
  | .scopeBinding position unit name =>
    s!"linked unit {unit} resolves free binding {name} differently at position {position}"

namespace ExactProjectedSwap

/-- The pair the checker actually refused. The remaining requested pairs
are diagnostic data, computed only when the caller requests the inventory. -/
structure RefusedExchange where
  pair : Nat × Nat
  remaining : Nat
  untested : Thunk (Option (Array (Nat × Nat)))

/-- Why a schedule was refused, and the units it names. -/
structure ExchangeRefusal where
  reason : String
  units : List Nat := []
  scheduleDifference : Option LinkedScheduleDifference := none
  exchange : Option RefusedExchange := none

instance : Coe String ExchangeRefusal := ⟨fun reason => { reason }⟩

end ExactProjectedSwap

end CoreJS
