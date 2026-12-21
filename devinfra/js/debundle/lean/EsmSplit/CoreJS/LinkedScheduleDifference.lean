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
  untested : Thunk (Option (Array (Nat × Nat)))

/-- A certified footprint overlap on the refused pair, in source order.
A guard (for example checking a var destination) also counts as a read. -/
inductive Dependency where
  | writeRead | readWrite | writeWrite
  deriving BEq, Repr

structure BindingConflict where
  earlier : Nat
  later : Nat
  dependency : Dependency
  deriving BEq, Repr

def BindingConflict.reason (h : BindingConflict) : String :=
  match h.dependency with
  | .writeRead => s!"unit {h.later} reads a binding written by unit {h.earlier}"
  | .readWrite => s!"unit {h.later} writes a binding read by unit {h.earlier}"
  | .writeWrite => s!"units {h.earlier} and {h.later} write the same binding"

/-- Why a schedule was refused, and the units it names. -/
structure ExchangeRefusal where
  reason : String
  units : List Nat := []
  scheduleDifference : Option LinkedScheduleDifference := none
  exchange : Option RefusedExchange := none
  bindingConflict : Option BindingConflict := none

instance : Coe String ExchangeRefusal := ⟨fun reason => { reason }⟩

end ExactProjectedSwap

end CoreJS
