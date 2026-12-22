module

public import EsmSplit.CoreJS.PrimitiveLiteral

@[expose] public section

namespace CoreJS

/-- Add one sequence for each proven own lookup to reproduce its evaluator depth. -/
def paddedValue : Nat → Expr → Expr
  | 0, e => e
  | n + 1, e => .seq .undef (paddedValue n e)

end CoreJS

end
