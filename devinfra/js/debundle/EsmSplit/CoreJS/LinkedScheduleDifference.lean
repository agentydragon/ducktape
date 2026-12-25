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

end CoreJS
