module

public import EsmSplit.CoreJS.ObjectModel

@[expose] public section

namespace CoreJS

/-- The value of a primitive literal. Evaluating one reads and writes nothing. -/
def Expr.literalValue? : Expr → Option Val
  | .undef => some .undef
  | .null => some .null
  | .bool b => some (.bool b)
  | .num x => some (.num x)
  | .str s => some (.str s)
  | _ => none

end CoreJS

end
