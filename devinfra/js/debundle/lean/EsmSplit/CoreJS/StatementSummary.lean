module

public import EsmSplit.Bundle
public import EsmSplit.CoreJS.Modules.ProgramLink

@[expose] public section

namespace CoreJS

/-- Planner reads and definitions for one executable row, with the public
names attached to its declaration. -/
def OrderPreservingSplit.summarizeStmt (exports : List (Name × Name)) (stmt : Stmt) : EsmSplit.UnitSummary :=
  let defs := stmt.bindings.map Prod.fst
  { src := "", defs, eager := stmt.free.filter fun name => !defs.contains name,
    exports := (exports.filter fun (_, binding) => defs.contains binding).map fun (name, binding) =>
      (name, some binding),
    effect := true }

end CoreJS

end
